// kernel/policy.go

package kernel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gopcorn/kernel/sdk"
)

// PolicyFile is the format of the file named by WithPolicyFile. It lets an
// operator make an operation stricter without a feature release. A rule can
// only tighten: raise the access level and add required scopes. It can never
// lower an access level or remove a scope the feature declared.
//
//	operations:
//	  wallet.credit:
//	    access: admin               # was user
//	    requires: [wallet:credit]   # added to the op's own Requires
type PolicyFile struct {
	Operations map[string]PolicyRule `yaml:"operations" json:"operations"`
}

// PolicyRule is the policy for one operation, "feature.op".
type PolicyRule struct {
	Access   string   `yaml:"access" json:"access,omitempty"`     // "user" or "admin"; never lower than the op's
	Requires []string `yaml:"requires" json:"requires,omitempty"` // scopes the caller must also hold
}

// policyRule is a rule ready for dispatch.
type policyRule struct {
	access   sdk.Access // 0 when the rule does not change the access level
	requires []string   // sorted, without repeats
}

// policyState is one loaded version of the policy. It is swapped as a whole.
type policyState struct {
	file     PolicyFile
	rules    map[string]map[string]policyRule // feature -> op -> rule; two lookups, no allocation
	loadedAt time.Time
	sum      string // the first 12 hex characters of the file's SHA-256, for the audit log
}

// WithPolicyFile loads a policy file at Start. A mistake in it, such as an
// unknown operation or a rule that would loosen access, stops Start. POST
// /admin/policy/reload reads it again.
func WithPolicyFile(path string) Option { return func(k *Kernel) { k.policyPath = path } }

// loadPolicy reads, checks and installs the policy file. On any error the
// current policy stays in place.
func (k *Kernel) loadPolicy() (*policyState, error) {
	data, err := os.ReadFile(k.policyPath)
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	st, err := k.compilePolicy(data)
	if err != nil {
		return nil, fmt.Errorf("policy %s: %w", k.policyPath, err)
	}
	k.policy.Store(st)
	return st, nil
}

// compilePolicy decodes a policy strictly and checks every rule against the
// loaded operations.
func (k *Kernel) compilePolicy(data []byte) (*policyState, error) {
	var f PolicyFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) { // an empty file means no rules
		return nil, fmt.Errorf("decode: %w", err)
	}
	st := &policyState{file: f, rules: map[string]map[string]policyRule{}, loadedAt: k.now()}
	sum := sha256.Sum256(data)
	st.sum = hex.EncodeToString(sum[:])[:12]
	for key, r := range f.Operations {
		feature, opName, ok := strings.Cut(key, ".")
		e := k.features[feature]
		if !ok || e == nil {
			return nil, fmt.Errorf("%s: no such operation (write feature.op)", key)
		}
		op, ok := e.ops[opName]
		if !ok {
			return nil, fmt.Errorf("%s: no such operation", key)
		}
		rule, err := compileRule(op, r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if st.rules[feature] == nil {
			st.rules[feature] = map[string]policyRule{}
		}
		st.rules[feature][opName] = rule
	}
	return st, nil
}

func compileRule(op sdk.Op, r PolicyRule) (policyRule, error) {
	if op.Access == sdk.Internal {
		return policyRule{}, errors.New("an Internal operation is only called by features; a policy cannot apply to it")
	}
	if r.Access == "" && len(r.Requires) == 0 {
		return policyRule{}, errors.New("the rule is empty: set access, requires or both")
	}
	var out policyRule
	switch r.Access {
	case "":
	case "user":
		out.access = sdk.User
	case "admin":
		out.access = sdk.Admin
	default:
		return policyRule{}, fmt.Errorf("access %q: use user or admin", r.Access)
	}
	if out.access != 0 && out.access < op.Access {
		return policyRule{}, fmt.Errorf("access %s would loosen the operation's own %s: a policy can only tighten", r.Access, op.Access)
	}
	effective := max(op.Access, out.access)
	if len(r.Requires) > 0 && effective != sdk.User && effective != sdk.Admin {
		return policyRule{}, errors.New("requires needs access user or admin: anonymous callers hold no scopes")
	}
	for _, s := range r.Requires {
		if !sdk.ValidScope(s) {
			return policyRule{}, fmt.Errorf("%q is not a valid scope", s)
		}
	}
	if len(r.Requires) > 0 {
		out.requires = slices.Clone(r.Requires)
		slices.Sort(out.requires)
		out.requires = slices.Compact(out.requires)
	}
	return out, nil
}

// ruleFor returns the policy rule for an op, if any. It does not allocate.
func (k *Kernel) ruleFor(feature, op string) (policyRule, bool) {
	st := k.policy.Load()
	if st == nil {
		return policyRule{}, false
	}
	r, ok := st.rules[feature][op]
	return r, ok
}

// GET /admin/policy: the policy in force.
func (k *Kernel) showPolicy(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"file": k.policyPath, "operations": map[string]PolicyRule{}}
	if st := k.policy.Load(); st != nil {
		out["loaded_at"] = st.loadedAt.UTC().Format(time.RFC3339)
		out["sha256"] = st.sum
		if st.file.Operations != nil {
			out["operations"] = st.file.Operations
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /admin/policy/reload: read the policy file again. A file with a
// mistake is refused and the old policy stays. Both outcomes are audited.
func (k *Kernel) reloadPolicy(w http.ResponseWriter, r *http.Request) {
	if k.policyPath == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no policy file is configured (KERNEL_POLICY_FILE)"})
		return
	}
	// One reload at a time, so the audit's "from" and "to" match the policy left in force.
	k.policyMu.Lock()
	defer k.policyMu.Unlock()
	old := "none"
	if st := k.policy.Load(); st != nil {
		old = st.sum
	}
	st, err := k.loadPolicy()
	if err != nil {
		k.audit(r.Context(), r, AuditEvent{Action: "policy.reload", Outcome: "error",
			Detail: map[string]string{"from": old, "error": err.Error()}})
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error() + "; the previous policy is still in force"})
		return
	}
	k.audit(r.Context(), r, AuditEvent{Action: "policy.reload", Outcome: "ok",
		Detail: map[string]string{"from": old, "to": st.sum, "operations": fmt.Sprint(len(st.file.Operations))}})
	keys := make([]string, 0, len(st.file.Operations))
	for key := range st.file.Operations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	writeJSON(w, http.StatusOK, map[string]any{"sha256": st.sum, "operations": keys})
}
