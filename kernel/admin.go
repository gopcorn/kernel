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
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Ops     int    `json:"ops"`
}

// GET /admin/features
func (k *Kernel) listFeatures(w http.ResponseWriter, r *http.Request) {
	out := make([]featureInfo, 0, len(k.features))
	for name, e := range k.features {
		out = append(out, featureInfo{Name: name, Enabled: k.enabled(name), Ops: len(e.ops)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// PUT /admin/features/{name}   body: {"enabled": true}
func (k *Kernel) setFeature(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if k.features[name] == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown feature"})
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil || body.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `body must be {"enabled": true|false}`})
		return
	}
	// Save first: if it fails, the in-memory flag has not changed either.
	who, _ := adminFrom(r.Context())
	if !who.holds("flags:write") && !who.holds("flags:write:"+name) {
		k.audit(r.Context(), r, AuditEvent{Action: "admin.denied", Feature: name, Outcome: "forbidden", Detail: map[string]string{"need": "flags:write:" + name}})
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	was := k.enabled(name)
	detail := map[string]string{"from": strconv.FormatBool(was), "to": strconv.FormatBool(*body.Enabled)}
	if err := k.flags.Save(r.Context(), name, *body.Enabled); err != nil {
		k.log.Error("could not save flag", "feature", name, "err", err)
		k.audit(r.Context(), r, AuditEvent{Action: "flag.set", Feature: name, Outcome: "error", Detail: detail})
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save"})
		return
	}
	k.setEnabled(name, *body.Enabled)
	k.audit(r.Context(), r, AuditEvent{Action: "flag.set", Feature: name, Outcome: "ok", Detail: detail})
	writeJSON(w, http.StatusOK, featureInfo{Name: name, Enabled: *body.Enabled, Ops: len(k.features[name].ops)})
}
