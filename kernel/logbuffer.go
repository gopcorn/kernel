// kernel/logbuffer.go

package kernel

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultLogLimit = 200
	maxLogLimit     = 500
)

// WithLogBuffer keeps the newest size log lines in memory and serves them on
// GET /admin/logs (scope log:read). Size 0 or less keeps nothing. The buffer
// holds only the lines that the logger passes, so the log level applies. It
// is meant for development: a production kernel should not run it.
func WithLogBuffer(size int) Option { return func(k *Kernel) { k.logBufSize = size } }

// WithLogMask gives the buffer the same masking as the logger has, so that an
// attribute that the logger hides is hidden in GET /admin/logs too. The adapter
// logging.Logger has such a function (Mask). The function gets the group path
// and the attribute, and returns the attribute to keep.
func WithLogMask(mask func(groups []string, a slog.Attr) slog.Attr) Option {
	return func(k *Kernel) { k.logMask = mask }
}

// LogBuffer is a log buffer that exists before the kernel does, so that the
// lines a program logs while it starts are kept too. Make one with
// NewLogBuffer, wrap the base logger with Handler, and give it to the kernel
// with WithLogBuffers.
type LogBuffer struct{ ring *logRing }

// NewLogBuffer makes a buffer for size lines. Size 0 or less gives nil.
func NewLogBuffer(size int) *LogBuffer {
	if size <= 0 {
		return nil
	}
	return &LogBuffer{newLogRing(size)}
}

// Handler returns a handler that copies each line into the buffer and passes
// it to inner. mask may be nil. It also reads request_id and trace_id from
// the context or from the line.
func (b *LogBuffer) Handler(inner slog.Handler, mask func([]string, slog.Attr) slog.Attr) slog.Handler {
	return &logBufHandler{inner: inner, ring: b.ring, mask: mask}
}

// WithLogBuffers uses a buffer made by NewLogBuffer, whose handler already
// wraps the logger. The kernel then serves it and does not wrap the logger
// again, so there is one sequence of lines. A nil buffer changes nothing.
func WithLogBuffers(b *LogBuffer) Option {
	return func(k *Kernel) {
		if b != nil {
			k.logBuf, k.logBufShared = b.ring, true
		}
	}
}

type logKV struct{ k, v string }

type logLine struct {
	seq       uint64
	time      time.Time
	level     slog.Level
	msg       string
	requestID string
	traceID   string
	attrs     []logKV
}

// logRing is a fixed ring of lines with one mutex.
type logRing struct {
	mu      sync.Mutex
	lines   []logLine
	next    int    // slot of the next write
	count   int    // lines held
	seq     uint64 // the last sequence number given
	dropped uint64 // lines overwritten
}

func newLogRing(size int) *logRing { return &logRing{lines: make([]logLine, size)} }

func (r *logRing) add(l logLine) {
	r.mu.Lock()
	r.seq++
	l.seq = r.seq
	if r.count == len(r.lines) {
		r.dropped++
	} else {
		r.count++
	}
	r.lines[r.next] = l
	r.next = (r.next + 1) % len(r.lines)
	r.mu.Unlock()
}

// query returns matching lines, newest first, with the counters.
func (r *logRing) query(min slog.Level, q string, after uint64, limit int) (out []logLine, dropped uint64, size int, cursor uint64) {
	q = strings.ToLower(q)
	r.mu.Lock()
	defer r.mu.Unlock()
	size, dropped = len(r.lines), r.dropped
	if r.count > 0 {
		cursor = r.seq
	}
	for i := 1; i <= r.count && len(out) < limit; i++ {
		l := r.lines[(r.next-i+len(r.lines))%len(r.lines)]
		if l.seq <= after {
			break
		}
		if l.level < min || (q != "" && !l.matches(q)) {
			continue
		}
		out = append(out, l)
	}
	return out, dropped, size, cursor
}

func (l logLine) matches(q string) bool {
	if strings.Contains(strings.ToLower(l.msg), q) {
		return true
	}
	for _, a := range l.attrs {
		if strings.Contains(strings.ToLower(a.v), q) {
			return true
		}
	}
	return false
}

// logBufHandler copies each line into the ring and passes it on. It sits
// outside the request ID handler, so it adds the IDs itself.
type logBufHandler struct {
	inner  slog.Handler
	ring   *logRing
	mask   func([]string, slog.Attr) slog.Attr
	trace  func(context.Context) string
	groups []string // open groups
	attrs  []logKV  // attributes of WithAttrs, already masked and flattened
}

func (h *logBufHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h *logBufHandler) Handle(ctx context.Context, r slog.Record) error {
	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	l := logLine{time: t.UTC(), level: r.Level, msg: r.Message, requestID: RequestID(ctx)}
	if h.trace != nil {
		l.traceID = h.trace(ctx)
	}
	l.attrs = make([]logKV, len(h.attrs), len(h.attrs)+r.NumAttrs())
	copy(l.attrs, h.attrs)
	r.Attrs(func(a slog.Attr) bool {
		if len(h.groups) == 0 && a.Value.Kind() == slog.KindString { // added by the request ID handler further out
			switch a.Key {
			case "request_id":
				if l.requestID == "" || l.requestID == a.Value.String() {
					l.requestID = a.Value.String()
					return true
				}
			case "trace_id":
				if l.traceID == "" || l.traceID == a.Value.String() {
					l.traceID = a.Value.String()
					return true
				}
			}
		}
		l.attrs = h.flatten(l.attrs, h.groups, a)
		return true
	})
	h.ring.add(l)
	return h.inner.Handle(ctx, r)
}

func (h *logBufHandler) flatten(dst []logKV, groups []string, a slog.Attr) []logKV {
	a.Value = a.Value.Resolve()
	if h.mask != nil && a.Value.Kind() != slog.KindGroup {
		a = h.mask(groups, a)
		a.Value = a.Value.Resolve()
	}
	if a.Value.Kind() == slog.KindGroup {
		ga := a.Value.Group()
		if len(ga) == 0 {
			return dst
		}
		sub := groups
		if a.Key != "" {
			sub = append(groups[:len(groups):len(groups)], a.Key)
		}
		for _, x := range ga {
			dst = h.flatten(dst, sub, x)
		}
		return dst
	}
	if a.Equal(slog.Attr{}) {
		return dst
	}
	key := a.Key
	if len(groups) > 0 {
		key = strings.Join(groups, ".") + "." + key
	}
	return append(dst, logKV{key, a.Value.String()})
}

func (h *logBufHandler) WithAttrs(as []slog.Attr) slog.Handler {
	n := *h
	n.inner = h.inner.WithAttrs(as)
	n.attrs = append([]logKV(nil), h.attrs...)
	for _, a := range as {
		n.attrs = h.flatten(n.attrs, h.groups, a)
	}
	return &n
}

func (h *logBufHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	n := *h
	n.inner = h.inner.WithGroup(name)
	n.groups = append(h.groups[:len(h.groups):len(h.groups)], name)
	return &n
}

type logLineJSON struct {
	Seq       uint64            `json:"seq"`
	Time      string            `json:"time"`
	Level     string            `json:"level"`
	Msg       string            `json:"msg"`
	RequestID string            `json:"request_id,omitempty"`
	TraceID   string            `json:"trace_id,omitempty"`
	Attrs     map[string]string `json:"attrs"`
}

// showLogs is GET /admin/logs (scope log:read).
//
// A log buffer (development) answers from memory. With no buffer and a log
// file (WithLogFile, production), it reads the end of the file. The answer
// says which in "source".
func (k *Kernel) showLogs(w http.ResponseWriter, r *http.Request) {
	switch {
	case k.logBuf != nil:
	case k.logFile != nil && k.logFile.cfg.Path == "":
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "the kernel writes no log file: set KERNEL_LOG_OUTPUT=both and KERNEL_LOG_FILE to read logs here"})
		return
	case k.logFile == nil:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "the log buffer is off (it runs only when KERNEL_ENV is empty or development)"})
		return
	}
	qs := r.URL.Query()
	min := slog.LevelDebug
	switch strings.ToLower(qs.Get("level")) {
	case "", "debug":
	case "info":
		min = slog.LevelInfo
	case "warn":
		min = slog.LevelWarn
	case "error":
		min = slog.LevelError
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "level must be debug, info, warn or error"})
		return
	}
	limit := defaultLogLimit
	if v := qs.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a whole number of 1 or more"})
			return
		}
		limit = min2(n, maxLogLimit)
	}
	var after uint64
	if v := qs.Get("after"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "after must be a whole number of 0 or more"})
			return
		}
		after = n
	}
	if k.logBuf == nil {
		k.showLogFile(w, min, qs.Get("level") != "", qs.Get("q"), after, limit)
		return
	}
	lines, dropped, size, cursor := k.logBuf.query(min, qs.Get("q"), after, limit)
	out := make([]logLineJSON, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.json(l.level.String()))
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "buffer", "dropped": dropped, "size": size, "cursor": cursor, "lines": out})
}

// showLogFile answers GET /admin/logs from the end of the log file.
func (k *Kernel) showLogFile(w http.ResponseWriter, min slog.Level, levelSet bool, q string, after uint64, limit int) {
	fr, err := k.logFile.read(k.now())
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	lines := fr.query(min, levelSet, q, after, limit)
	out := make([]logLineJSON, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.json(l.levelText))
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "file", "file_id": fr.fileID, "dropped": 0, "size": fr.size, "cursor": fr.cursor, "lines": out})
}

// json gives the line in the shape of GET /admin/logs. A zero time is "".
func (l logLine) json(level string) logLineJSON {
	j := logLineJSON{Seq: l.seq, Level: level, Msg: l.msg, RequestID: l.requestID, TraceID: l.traceID,
		Attrs: make(map[string]string, len(l.attrs))}
	if !l.time.IsZero() {
		j.Time = l.time.Format(time.RFC3339Nano)
	}
	for _, a := range l.attrs {
		j.Attrs[a.k] = a.v
	}
	return j
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}
