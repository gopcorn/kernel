// kernel/admin.go

package kernel

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// adminOnly wraps a handler so it needs "Authorization: Bearer <token>".
func (k *Kernel) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found || k.adminToken == "" || !tokensEqual(got, k.adminToken) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

// tokensEqual compares in constant time. Hashing first makes both sides the
// same length, because ConstantTimeCompare returns early on different lengths.
func tokensEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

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
	if err := k.flags.Save(r.Context(), name, *body.Enabled); err != nil {
		k.log.Error("could not save flag", "feature", name, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save"})
		return
	}
	k.setEnabled(name, *body.Enabled)
	writeJSON(w, http.StatusOK, featureInfo{Name: name, Enabled: *body.Enabled, Ops: len(k.features[name].ops)})
}
