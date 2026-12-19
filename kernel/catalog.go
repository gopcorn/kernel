// kernel/catalog.go

package kernel

import (
	"net/http"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type fieldInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type opInfo struct {
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"` // false when an admin switched this operation off
	Access   string   `json:"access"`
	Requires []string `json:"requires,omitempty"` // scopes the caller must hold, sorted
	Headers  []string `json:"headers,omitempty"`  // request headers the handler may read
	Guards   []string `json:"guards,omitempty"`   // guard kinds, in order
	// PolicyAccess and PolicyRequires are what the policy file adds.
	PolicyAccess   string      `json:"policy_access,omitempty"`
	PolicyRequires []string    `json:"policy_requires,omitempty"`
	Request        []fieldInfo `json:"request,omitempty"`
	Response       []fieldInfo `json:"response,omitempty"`
}

type spaceInfo struct {
	Name       string `json:"name"`
	TTLSeconds int64  `json:"ttl_seconds"`
	Persistent bool   `json:"persistent"`
}

type featureCatalog struct {
	Name      string      `json:"name"`
	Version   string      `json:"version,omitempty"`
	Enabled   bool        `json:"enabled"`
	Ops       []opInfo    `json:"ops"`
	KeySpaces []spaceInfo `json:"key_spaces,omitempty"`
	// Config is the effective value of every key in the feature's config section
	// (features.<name>), with secrets shown as ***.
	Config map[string]string `json:"config,omitempty"`
}

// GET /admin/catalog: every feature and operation, with the fields each accepts.
func (k *Kernel) catalog(w http.ResponseWriter, r *http.Request) {
	all := k.entries()
	out := make([]featureCatalog, 0, len(all))
	for name, e := range all {
		fc := featureCatalog{Name: name, Version: e.version, Enabled: k.enabled(name), Ops: []opInfo{}}
		for _, op := range e.ops {
			info := opInfo{
				Name:     op.Name,
				Enabled:  k.opEnabled(name, op.Name),
				Access:   op.Access.String(),
				Requires: op.Requires,
				Headers:  op.Headers,
				Guards:   guardKinds(op.Guards),
				Request:  describe(op.Request),
				Response: describe(op.Response),
			}
			if rule, ok := k.ruleFor(name, op.Name); ok {
				if rule.access != 0 {
					info.PolicyAccess = rule.access.String()
				}
				info.PolicyRequires = rule.requires
			}
			fc.Ops = append(fc.Ops, info)
		}
		for _, sp := range e.spaces {
			fc.KeySpaces = append(fc.KeySpaces, spaceInfo{Name: sp.Name, TTLSeconds: int64(sp.TTL.Seconds()), Persistent: sp.Persistent})
		}
		fc.Config = k.featureConfigValues(name)
		sort.Slice(fc.KeySpaces, func(i, j int) bool { return fc.KeySpaces[i].Name < fc.KeySpaces[j].Name })
		sort.Slice(fc.Ops, func(i, j int) bool { return fc.Ops[i].Name < fc.Ops[j].Name })
		out = append(out, fc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// describe lists the exported fields of an example value, using the names
// the JSON encoder would use. It returns nil for anything that is not a struct.
func describe(example any) []fieldInfo {
	if example == nil {
		return nil
	}
	t := reflect.TypeOf(example)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	var out []fieldInfo
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := f.Name
		if tag, ok := f.Tag.Lookup("json"); ok {
			tagName, _, _ := strings.Cut(tag, ",")
			if tagName == "-" {
				continue
			}
			if tagName != "" {
				name = tagName
			}
		}
		out = append(out, fieldInfo{Name: name, Type: f.Type.String()})
	}
	return out
}

// guardKinds names an op's guards for the catalog, never their secrets.
func guardKinds(gs []sdk.Guard) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.Spec().Kind)
	}
	return out
}

// featureConfigValues lists the effective values of features.<name>, secrets hidden.
func (k *Kernel) featureConfigValues(name string) map[string]string {
	if k.cfg == nil {
		return nil
	}
	prefix := "features." + name + "."
	var out map[string]string
	for _, l := range k.cfg.Leaves() {
		if rest, ok := strings.CutPrefix(l.Path, prefix); ok {
			if out == nil {
				out = map[string]string{}
			}
			out[rest] = l.Value
		}
	}
	return out
}

// GET /admin/info: which build and which config this kernel runs.
func (k *Kernel) info(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"version": k.build.version, "config_hash": k.build.config, "go_version": runtime.Version()}
	if k.cfg != nil {
		out["config_sources"] = k.cfg.Sources()
	}
	now := k.now()
	out["instance_id"] = k.instanceID
	out["hostname"] = k.hostname
	out["started_at"] = k.startedAt.UTC().Format(time.RFC3339)
	out["uptime_seconds"] = int64(now.Sub(k.startedAt).Seconds())
	if k.secFacts != nil {
		out["tls"] = k.secFacts().TLS
	}
	writeJSON(w, http.StatusOK, out)
}
