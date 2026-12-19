// kernel/admin_more.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- audit events kept in memory ----------

const auditRingSize = 1000

// auditRing keeps the last auditRingSize events, for the admin page. The sink
// (the log or a file) still gets every event.
type auditRing struct {
	mu   sync.Mutex
	buf  []AuditEvent
	next int
	full bool
}

func (r *auditRing) add(e AuditEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf == nil {
		r.buf = make([]AuditEvent, auditRingSize)
	}
	r.buf[r.next] = e
	r.next = (r.next + 1) % auditRingSize
	if r.next == 0 {
		r.full = true
	}
}

// newestFirst returns the events, the newest first.
func (r *auditRing) newestFirst() []AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.next
	if r.full {
		n = auditRingSize
	}
	out := make([]AuditEvent, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, r.buf[(r.next-i+auditRingSize)%auditRingSize])
	}
	return out
}

type auditJSON struct {
	Time      time.Time         `json:"time"`
	Actor     string            `json:"actor"`
	OnBehalf  string            `json:"on_behalf_of,omitempty"`
	Action    string            `json:"action"`
	Feature   string            `json:"feature,omitempty"`
	Outcome   string            `json:"outcome"`
	Remote    string            `json:"remote,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
	Detail    map[string]string `json:"detail,omitempty"`
}

func auditToJSON(e AuditEvent) auditJSON {
	return auditJSON{Time: e.Time, Actor: e.Actor, OnBehalf: e.OnBehalfOf, Action: e.Action, Feature: e.Feature, Outcome: e.Outcome, Remote: e.Remote, RequestID: e.RequestID, Detail: e.Detail}
}

// GET /admin/audit?actor=&action=&outcome=&q=&limit=&format=jsonl
func (k *Kernel) showAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 200
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= auditRingSize {
		limit = n
	}
	text := strings.ToLower(q.Get("q"))
	var out []auditJSON
	for _, e := range k.recent.newestFirst() {
		if (q.Get("actor") != "" && e.Actor != q.Get("actor")) || (q.Get("action") != "" && !strings.HasPrefix(e.Action, q.Get("action"))) ||
			(q.Get("outcome") != "" && e.Outcome != q.Get("outcome")) {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(e.Actor+" "+e.Action+" "+e.Feature+" "+e.Outcome), text) {
			continue
		}
		out = append(out, auditToJSON(e))
		if len(out) == limit {
			break
		}
	}
	if q.Get("format") == "jsonl" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="kernel-audit.jsonl"`)
		enc := json.NewEncoder(w)
		for _, e := range out {
			_ = enc.Encode(e)
		}
		return
	}
	if out == nil {
		out = []auditJSON{}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- admin tokens: use, revoke ----------

type adminUse struct {
	mu      sync.Mutex
	last    map[string]time.Time
	from    map[string]string
	revoked map[string]time.Time
	failed  []time.Time // failed admin sign-ins, newest last
}

func (k *Kernel) noteTokenUse(name, remote string) {
	u := &k.adminUse
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last == nil {
		u.last, u.from = map[string]time.Time{}, map[string]string{}
	}
	u.last[name], u.from[name] = k.now(), remote
}

func (k *Kernel) tokenRevoked(name string) bool {
	u := &k.adminUse
	u.mu.Lock()
	defer u.mu.Unlock()
	_, gone := u.revoked[name]
	return gone
}

func (k *Kernel) noteFailedAdmin(t time.Time) {
	u := &k.adminUse
	u.mu.Lock()
	defer u.mu.Unlock()
	u.failed = append(u.failed, t)
	if len(u.failed) > 10000 {
		u.failed = u.failed[len(u.failed)-10000:]
	}
}

// failedAdminSince counts failed admin sign-ins after t.
func (k *Kernel) failedAdminSince(t time.Time) int {
	u := &k.adminUse
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for i := len(u.failed) - 1; i >= 0 && u.failed[i].After(t); i-- {
		n++
	}
	return n
}

type tokenInfo struct {
	Name     string     `json:"name"`
	Scopes   []string   `json:"scopes"`
	LastUsed *time.Time `json:"last_used,omitempty"`
	LastFrom string     `json:"last_from,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
	Revoked  bool       `json:"revoked,omitempty"`
}

// GET /admin/tokens lists the admin tokens by name. A token itself is never shown.
func (k *Kernel) listTokens(w http.ResponseWriter, r *http.Request) {
	u := &k.adminUse
	u.mu.Lock()
	defer u.mu.Unlock()
	out := []tokenInfo{}
	for _, t := range k.allAdminTokens() {
		ti := tokenInfo{Name: t.Name, Scopes: slices.Sorted(slices.Values(t.Scopes))}
		if at, ok := u.last[t.Name]; ok {
			at := at
			ti.LastUsed, ti.LastFrom = &at, u.from[t.Name]
		}
		if !t.Expires.IsZero() {
			e := t.Expires
			ti.Expires = &e
		}
		_, ti.Revoked = u.revoked[t.Name]
		out = append(out, ti)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// POST /admin/tokens/{name}/revoke stops a token at once. It lasts until the
// kernel restarts: to remove a token for good, remove it from the tokens file.
func (k *Kernel) revokeToken(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	known := false
	for _, t := range k.allAdminTokens() {
		known = known || t.Name == name
	}
	if !known {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown token"})
		return
	}
	if who, ok := adminFrom(r.Context()); ok && who.Name == name {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "you cannot revoke the token that you are using"})
		return
	}
	u := &k.adminUse
	u.mu.Lock()
	if u.revoked == nil {
		u.revoked = map[string]time.Time{}
	}
	u.revoked[name] = k.now()
	u.mu.Unlock()
	k.audit(r.Context(), r, AuditEvent{Action: "token.revoke", Outcome: "ok", Detail: map[string]string{"token": name}})
	writeJSON(w, http.StatusOK, map[string]string{"revoked": name})
}

// ---------- processes ----------

type processInfo struct {
	Name     string   `json:"name"`
	Since    string   `json:"since,omitempty"`
	Features []string `json:"features"`
}

// GET /admin/processes lists the features processes that run features.
func (k *Kernel) listProcesses(w http.ResponseWriter, r *http.Request) {
	by := map[string]*processInfo{}
	for name, e := range k.entries() {
		p := e.meta["process"]
		if p == "" {
			continue
		}
		pi := by[p]
		if pi == nil {
			pi = &processInfo{Name: p, Since: e.meta["since"]}
			by[p] = pi
		}
		if s := e.meta["since"]; s != "" && (pi.Since == "" || s < pi.Since) {
			pi.Since = s
		}
		pi.Features = append(pi.Features, name)
	}
	out := make([]processInfo, 0, len(by))
	for _, pi := range by {
		sort.Strings(pi.Features)
		out = append(out, *pi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// ---------- events ----------

// EventSource tells the admin page about events. The ready-made kernel gives one
// that reads the Postgres outbox and the broker.
type EventSource interface {
	Stats(ctx context.Context) (EventStats, error)
	// Replay moves the dead letters of a topic back to its handlers. It returns how many.
	Replay(ctx context.Context, topic string) (int, error)
}

// EventStats is the state of the events.
type EventStats struct {
	Waiting     int          `json:"waiting"`                 // outbox rows not yet confirmed by the broker
	OldestAgeMs int64        `json:"oldest_age_ms,omitempty"` // age of the oldest waiting row
	Retries     int64        `json:"retries"`                 // failed handler runs that were tried again, since this kernel started
	DeadLetters int64        `json:"dead_letters"`            // events moved to a dead-letter topic, since this kernel started
	Topics      []TopicStats `json:"topics"`
	Durable     bool         `json:"durable"`
}

// TopicStats is the event counts of one topic in GET /admin/events.
type TopicStats struct {
	Topic       string   `json:"topic"`
	Waiting     int      `json:"waiting"`
	Retries     int64    `json:"retries"`
	DeadLetters int64    `json:"dead_letters"`
	Subscribers []string `json:"subscribers,omitempty"`
}

// WithEventSource gives the admin page its view of the events.
func WithEventSource(s EventSource) Option { return func(k *Kernel) { k.events = s } }

// GET /admin/events
func (k *Kernel) showEvents(w http.ResponseWriter, r *http.Request) {
	if k.events == nil {
		writeJSON(w, http.StatusOK, EventStats{Topics: []TopicStats{}})
		return
	}
	st, err := k.events.Stats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "cannot read the events: " + err.Error()})
		return
	}
	if st.Topics == nil {
		st.Topics = []TopicStats{}
	}
	// Add who listens to each topic. The kernel knows it from the subscriptions.
	subs := map[string][]string{}
	k.subMu.Lock()
	for key, s := range k.subs {
		feature, topic, _ := strings.Cut(key, "\x00")
		if len(s.get()) > 0 {
			subs[topic] = append(subs[topic], feature)
		}
	}
	k.subMu.Unlock()
	for i := range st.Topics {
		l := subs[st.Topics[i].Topic]
		sort.Strings(l)
		st.Topics[i].Subscribers = l
	}
	writeJSON(w, http.StatusOK, st)
}

// POST /admin/events/replay {"topic": "order.placed"}
func (k *Kernel) replayEvents(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Topic string `json:"topic"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if k.events == nil || in.Topic == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name a topic, and run the kernel with a broker"})
		return
	}
	n, err := k.events.Replay(r.Context(), in.Topic)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	k.audit(r.Context(), r, AuditEvent{Action: "events.replay", Outcome: outcome, Detail: map[string]string{"topic": in.Topic, "moved": strconv.Itoa(n)}})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error(), "moved": strconv.Itoa(n)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"moved": n})
}

// ---------- storage ----------

// StorageStatus describes the storage for the admin page.
type StorageStatus struct {
	Backends   []BackendStatus `json:"backends"`
	Migrations []MigrationInfo `json:"migrations"`
	Note       string          `json:"note,omitempty"`
}

// BackendStatus is the state of one backend (storage, cache or events) in GET /admin/storage.
type BackendStatus struct {
	Kind    string `json:"kind"` // "postgres", "mariadb", "sqlite", "redis", "kafka" ...
	Address string `json:"address,omitempty"`
	Healthy bool   `json:"healthy"`
	Error   string `json:"error,omitempty"`
	// LatencyMs is how long one check of the backend took, in milliseconds.
	LatencyMs float64 `json:"latency_ms,omitempty"`
	// ConsumerLag is how many messages the kernel's consumers are behind on a
	// broker. It is nil when the broker cannot tell.
	ConsumerLag *int64 `json:"consumer_lag,omitempty"`
	Open        int    `json:"open_connections,omitempty"`
	Max         int    `json:"max_connections,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// MigrationInfo is one applied or waiting migration of a feature in GET /admin/storage.
type MigrationInfo struct {
	Feature   string    `json:"feature"`
	File      string    `json:"file"`
	Checksum  string    `json:"checksum"`
	AppliedAt time.Time `json:"applied_at"`
}

// StorageInfoFunc reads the storage state when the admin page asks.
type StorageInfoFunc func(ctx context.Context) (StorageStatus, error)

// WithStorageInfo gives the admin page its view of the storage.
func WithStorageInfo(f StorageInfoFunc) Option { return func(k *Kernel) { k.storInfo = f } }

// GET /admin/storage
func (k *Kernel) showStorage(w http.ResponseWriter, r *http.Request) {
	if k.storInfo == nil {
		writeJSON(w, http.StatusOK, StorageStatus{Backends: []BackendStatus{}, Migrations: []MigrationInfo{}, Note: "the data is in memory"})
		return
	}
	st, err := k.storInfo(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "cannot read the storage: " + err.Error()})
		return
	}
	if st.Backends == nil {
		st.Backends = []BackendStatus{}
	}
	if st.Migrations == nil {
		st.Migrations = []MigrationInfo{}
	}
	writeJSON(w, http.StatusOK, st)
}

// ---------- API keys ----------

// KeySource lets the admin page list and stop API keys. The sign-in chain of
// the ready-made kernel gives one.
type KeySource interface {
	Keys() []KeyInfo
	// Revoke stops a key until the keys file is read again. It reports whether the key exists.
	Revoke(name string) bool
}

// KeyInfo is one API key. The key itself is never shown.
type KeyInfo struct {
	Name     string     `json:"name"`
	Provider string     `json:"provider"`
	Subject  string     `json:"subject"`
	Tenant   string     `json:"tenant,omitempty"`
	Scopes   []string   `json:"scopes,omitempty"`
	Operator bool       `json:"operator,omitempty"`
	LastUsed *time.Time `json:"last_used,omitempty"`
	Requests int64      `json:"requests"`
	Revoked  bool       `json:"revoked,omitempty"`
}

// WithKeySource gives the admin page its view of the API keys.
func WithKeySource(s KeySource) Option { return func(k *Kernel) { k.keys = s } }

// GET /admin/keys
func (k *Kernel) listKeys(w http.ResponseWriter, r *http.Request) {
	out := []KeyInfo{}
	if k.keys != nil {
		out = append(out, k.keys.Keys()...)
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /admin/keys/{name}/revoke
func (k *Kernel) revokeKey(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if k.keys == nil || !k.keys.Revoke(name) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown key"})
		return
	}
	k.audit(r.Context(), r, AuditEvent{Action: "key.revoke", Outcome: "ok", Detail: map[string]string{"key": name}})
	writeJSON(w, http.StatusOK, map[string]string{"revoked": name})
}

// ---------- security summary ----------

// SecurityFacts are the parts of the security picture that only the program
// that runs the kernel knows.
type SecurityFacts struct {
	TLS              bool   `json:"tls"`
	AdminSeparate    bool   `json:"admin_separate"`    // the admin routes have their own address
	ClientCert       bool   `json:"client_cert"`       // the admin address asks for a client certificate
	SocketPrivate    bool   `json:"socket_private"`    // a socket for a features process is on and checks the peer
	SignIn           bool   `json:"sign_in"`           // a sign-in config is loaded
	StorageIsolation string `json:"storage_isolation"` // "role", "user", "shared" or ""
}

// WithSecurityFacts tells the admin page what the program knows.
func WithSecurityFacts(f func() SecurityFacts) Option { return func(k *Kernel) { k.secFacts = f } }

// defaultDevToken is the admin token that kernelctl dev uses. It is public.
const defaultDevToken = "change-me-please-0123"

// GET /admin/security
func (k *Kernel) showSecurity(w http.ResponseWriter, r *http.Request) {
	all := k.allAdminTokens()
	allScopes, expiring, hasDefault := 0, 0, false
	for _, t := range all {
		if t.Token == defaultDevToken {
			hasDefault = true
		}
		if slices.Contains(t.Scopes, "*") && !k.tokenRevoked(t.Name) {
			allScopes++
		}
		if !t.Expires.IsZero() {
			expiring++
		}
	}
	out := map[string]any{
		"admin_tokens":             len(all),
		"admin_tokens_all_scopes":  allScopes,
		"admin_tokens_with_expiry": expiring,
		"default_admin_token":      hasDefault,
		"failed_admin_signins_1h":  k.failedAdminSince(k.now().Add(-time.Hour)),
		"blocked_addresses":        sortedAddrs(k.blockedList()),
		"lockout_on":               k.lockCfg().Failures >= 0,
	}
	if k.secFacts != nil {
		out["facts"] = k.secFacts()
	}
	writeJSON(w, http.StatusOK, out)
}
