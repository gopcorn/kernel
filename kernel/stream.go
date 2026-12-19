// kernel/stream.go

package kernel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// GET /admin/stream is a server-sent events stream for a dashboard that watches
// several kernels. It carries:
//
//	hello     once, when the stream opens: the instance, the version and the config hash
//	snapshot  every second: running totals for each feature, so the reader works out rates
//	audit     each audit event as it happens (a feature switched, a token revoked, an alert)
//	failure   each call that ended with status 500 or more, as in GET /admin/failures
//
// A comment line (": keepalive") goes out every 15 seconds so that proxies keep
// the connection open. The stream needs the scope "read". A reader that is too
// slow to keep up loses events, not the kernel's time: each reader has a small
// buffer, and a full buffer drops the event ("dropped" in the next snapshot says how many).
const (
	streamEvery  = time.Second
	streamBuffer = 64
	streamKeep   = 15 * time.Second
	maxStreams   = 32 // readers at once; a dashboard needs one for each kernel
)

type streamEvent struct {
	name string
	data any
}

type streamReader struct {
	ch      chan streamEvent
	dropped int64 // guarded by streamHub.mu
}

// streamHub sends events to every open stream.
type streamHub struct {
	mu      sync.Mutex
	readers map[*streamReader]struct{}
}

func (h *streamHub) open() (*streamReader, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.readers) >= maxStreams {
		return nil, false
	}
	if h.readers == nil {
		h.readers = map[*streamReader]struct{}{}
	}
	r := &streamReader{ch: make(chan streamEvent, streamBuffer)}
	h.readers[r] = struct{}{}
	return r, true
}

func (h *streamHub) close(r *streamReader) {
	h.mu.Lock()
	delete(h.readers, r)
	h.mu.Unlock()
}

// publish never blocks: a reader with a full buffer misses the event.
func (h *streamHub) publish(name string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for r := range h.readers {
		select {
		case r.ch <- streamEvent{name, data}:
		default:
			r.dropped++
		}
	}
}

func (h *streamHub) takeDropped(r *streamReader) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := r.dropped
	r.dropped = 0
	return n
}

type streamHello struct {
	Instance   string    `json:"instance_id"`
	Hostname   string    `json:"hostname"`
	Version    string    `json:"version"`
	ConfigHash string    `json:"config_hash"`
	StartedAt  time.Time `json:"started_at"`
}

type streamFeature struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Circuit string `json:"circuit,omitempty"`
	Calls   int64  `json:"calls"`
	C4xx    int64  `json:"client_errors"`
	C5xx    int64  `json:"server_errors"`
}

type streamSnapshot struct {
	Time          time.Time       `json:"time"`
	Ready         bool            `json:"ready"`
	Draining      bool            `json:"draining"`
	InFlight      int64           `json:"in_flight"`
	UptimeSeconds float64         `json:"uptime_seconds"`
	Firing        int             `json:"alerts_firing"`
	Dropped       int64           `json:"dropped"`
	Features      []streamFeature `json:"features"`
}

// snapshotNow reads the running totals for each feature.
func (k *Kernel) snapshotNow() streamSnapshot {
	now := k.now()
	totals := map[string]*streamFeature{}
	for _, st := range k.metrics.snapshot() {
		if st.feature == "_unmatched" {
			continue
		}
		f := totals[st.feature]
		if f == nil {
			f = &streamFeature{Name: st.feature}
			totals[st.feature] = f
		}
		f.Calls += st.Calls
		for status, n := range st.ByStatus {
			if status >= 500 {
				f.C5xx += n
			} else if status >= 400 {
				f.C4xx += n
			}
		}
	}
	for _, name := range k.featureNames() { // a feature that has had no calls still shows
		if totals[name] == nil {
			totals[name] = &streamFeature{Name: name}
		}
	}
	snap := streamSnapshot{
		Time: now, Ready: k.ready.Load() && !k.draining.Load(), Draining: k.draining.Load(),
		InFlight: k.inFlight.Load(), UptimeSeconds: now.Sub(k.startedAt).Seconds(),
		Features: []streamFeature{},
	}
	for name, f := range totals {
		if k.feature(name) != nil {
			f.Enabled = k.enabled(name)
			if k.breakers != nil {
				f.Circuit = k.breakers.states()[name].String()
			}
		}
		snap.Features = append(snap.Features, *f)
	}
	sort.Slice(snap.Features, func(i, j int) bool { return snap.Features[i].Name < snap.Features[j].Name })
	k.alerts.mu.Lock()
	for _, st := range k.alerts.state {
		if st.firing {
			snap.Firing++
		}
	}
	k.alerts.mu.Unlock()
	return snap
}

func (k *Kernel) helloNow() streamHello {
	return streamHello{Instance: k.instanceID, Hostname: k.hostname, Version: k.build.version, ConfigHash: k.build.config, StartedAt: k.startedAt}
}

func writeEvent(w http.ResponseWriter, name string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
	return err
}

// GET /admin/stream   Scope: read.
func (k *Kernel) streamAdmin(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	// The server's write timeout would end a stream after a few seconds.
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "this connection cannot stream"})
		return
	}
	reader, ok := k.stream.open()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "too many streams"})
		return
	}
	defer k.stream.close(reader)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx must not hold the events back
	w.WriteHeader(http.StatusOK)
	send := func(name string, data any) bool {
		if writeEvent(w, name, data) != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("hello", k.helloNow()) {
		return
	}
	snap := func() bool {
		s := k.snapshotNow()
		s.Dropped = k.stream.takeDropped(reader)
		return send("snapshot", s)
	}
	if !snap() {
		return
	}
	tick, keep := time.NewTicker(streamEvery), time.NewTicker(streamKeep)
	defer tick.Stop()
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if !snap() || k.draining.Load() { // the last snapshot says "draining", then the stream ends so a shutdown is not held up
				return
			}
		case <-keep.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case ev := <-reader.ch:
			if !send(ev.name, ev.data) {
				return
			}
		}
	}
}
