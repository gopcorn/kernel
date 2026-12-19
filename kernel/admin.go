// kernel/admin.go

package kernel

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
)

// adminOnly wraps a handler so it needs "Authorization: Bearer <token>".
// tokensEqual compares in constant time. Hashing first makes both sides the
// same length, because ConstantTimeCompare returns early on different lengths.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type featureInfo struct {
	Name    string          `json:"name"`
	Enabled bool            `json:"enabled"`
	Ops     int             `json:"ops"`
	Version string          `json:"version,omitempty"`
	Percent *int            `json:"percent,omitempty"` // a rollout: the share of callers who get the feature
	Tenants map[string]bool `json:"tenants,omitempty"` // per-tenant switches that override the global one
	Circuit string          `json:"circuit,omitempty"` // "closed", "open" or "half-open", when breakers are on

	Generation int    `json:"generation,omitempty"` // 1 when loaded, plus one for each Replace
	Process    string `json:"process,omitempty"`    // the features process that runs it, when the feature says
}

func (k *Kernel) infoOf(name string) featureInfo {
	e := k.feature(name)
	fi := featureInfo{Name: name, Enabled: k.enabled(name), Ops: len(e.ops), Version: e.version, Tenants: k.tenantsOf(name), Generation: e.generation, Process: e.meta["process"]}
	if p, ok := k.rolloutOf(name); ok {
		fi.Percent = &p
	}
	if k.breakers != nil {
		fi.Circuit = k.breakers.states()[name].String()
	}
	return fi
}

// GET /admin/features
func (k *Kernel) listFeatures(w http.ResponseWriter, r *http.Request) {
	names := k.featureNames()
	out := make([]featureInfo, 0, len(names))
	for _, name := range names {
		out = append(out, k.infoOf(name))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// canWriteFlag checks the caller may change this feature, and audits a refusal.
func (k *Kernel) canWriteFlag(w http.ResponseWriter, r *http.Request, feature string) bool {
	who, _ := adminFrom(r.Context())
	if who.holds("flags:write") || who.holds("flags:write:"+feature) {
		return true
	}
	k.audit(r.Context(), r, AuditEvent{Action: "admin.denied", Feature: feature, Outcome: "forbidden", Detail: map[string]string{"need": "flags:write:" + feature}})
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
	return false
}

// PUT /admin/features/{name}   body: {"enabled": true} and/or {"percent": 10}
//
// "enabled" switches the feature on or off for everyone (a tenant's own switch
// still wins). "percent" (0-99) limits an enabled feature to that share of
// callers, the same callers every time; 100 removes the limit.
func (k *Kernel) setFeature(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if k.feature(name) == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown feature"})
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
		Percent *int  `json:"percent"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil ||
		(body.Enabled == nil && body.Percent == nil) || (body.Percent != nil && (*body.Percent < 0 || *body.Percent > 100)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `body must be {"enabled": true|false} and/or {"percent": 0-100}`})
		return
	}
	if !k.canWriteFlag(w, r, name) {
		return
	}
	if body.Enabled != nil {
		was := k.enabled(name)
		detail := map[string]string{"from": strconv.FormatBool(was), "to": strconv.FormatBool(*body.Enabled)}
		// Save first: if it fails, the in-memory flag has not changed either.
		if err := k.flags.Save(r.Context(), name, *body.Enabled); err != nil {
			k.log.Error("could not save flag", "feature", name, "err", err)
			k.audit(r.Context(), r, AuditEvent{Action: "flag.set", Feature: name, Outcome: "error", Detail: detail})
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save"})
			return
		}
		k.setEnabled(name, *body.Enabled)
		k.audit(r.Context(), r, AuditEvent{Action: "flag.set", Feature: name, Outcome: "ok", Detail: detail})
	}
	if body.Percent != nil {
		old, _ := k.rolloutOf(name)
		detail := map[string]string{"from": strconv.Itoa(old), "to": strconv.Itoa(*body.Percent)}
		if err := k.setRollout(r.Context(), name, *body.Percent); err != nil {
			status := http.StatusInternalServerError
			if err == errNoSettings {
				status = http.StatusNotImplemented
			}
			k.audit(r.Context(), r, AuditEvent{Action: "rollout.set", Feature: name, Outcome: "error", Detail: detail})
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		k.audit(r.Context(), r, AuditEvent{Action: "rollout.set", Feature: name, Outcome: "ok", Detail: detail})
	}
	writeJSON(w, http.StatusOK, k.infoOf(name))
}

// PUT /admin/features/{name}/tenants/{tenant}   body: {"enabled": true|false|null}
//
// A tenant's own switch overrides the global one in both directions: it can
// turn a feature off for one customer, or turn a globally-off (beta) feature
// on for one. null removes the override.
func (k *Kernel) setTenantFlag(w http.ResponseWriter, r *http.Request) {
	name, tenant := r.PathValue("name"), r.PathValue("tenant")
	if k.feature(name) == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown feature"})
		return
	}
	if !ValidTenant(tenant) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tenant must be 1-64 letters, digits, _ . or -"})
		return
	}
	var body map[string]*bool
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `body must be {"enabled": true|false|null}`})
		return
	}
	on, present := body["enabled"]
	if !present {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `body must be {"enabled": true|false|null}`})
		return
	}
	if !k.canWriteFlag(w, r, name) {
		return
	}
	detail := map[string]string{"tenant": tenant, "to": "inherit"}
	if on != nil {
		detail["to"] = strconv.FormatBool(*on)
	}
	if err := k.setTenant(r.Context(), name, tenant, on); err != nil {
		status := http.StatusInternalServerError
		if err == errNoSettings {
			status = http.StatusNotImplemented
		}
		k.audit(r.Context(), r, AuditEvent{Action: "tenant_flag.set", Feature: name, Outcome: "error", Detail: detail})
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	k.audit(r.Context(), r, AuditEvent{Action: "tenant_flag.set", Feature: name, Outcome: "ok", Detail: detail})
	writeJSON(w, http.StatusOK, k.infoOf(name))
}

// PUT /admin/operations/{feature}/{op}   body: {"enabled": true|false}
//
// Switches one operation off or on, for everyone, without touching the rest of
// the feature. While it is off every call to it answers 503 "operation_off".
// It needs the scope flags:write, or flags:write:<feature>.
func (k *Kernel) setOperation(w http.ResponseWriter, r *http.Request) {
	feature, op := r.PathValue("feature"), r.PathValue("op")
	e := k.feature(feature)
	if e == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown feature"})
		return
	}
	if _, ok := e.ops[op]; !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown operation"})
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil || body.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `body must be {"enabled": true|false}`})
		return
	}
	if !k.canWriteFlag(w, r, feature) {
		return
	}
	detail := map[string]string{"op": op, "from": strconv.FormatBool(k.opEnabled(feature, op)), "to": strconv.FormatBool(*body.Enabled)}
	if err := k.setOp(r.Context(), feature, op, *body.Enabled); err != nil {
		status := http.StatusInternalServerError
		if err == errNoSettings {
			status = http.StatusNotImplemented
		}
		k.audit(r.Context(), r, AuditEvent{Action: "op.set", Feature: feature, Outcome: "error", Detail: detail})
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	k.audit(r.Context(), r, AuditEvent{Action: "op.set", Feature: feature, Outcome: "ok", Detail: detail})
	writeJSON(w, http.StatusOK, map[string]any{"feature": feature, "op": op, "enabled": *body.Enabled})
}
