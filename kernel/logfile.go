// kernel/logfile.go

package kernel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// maxLogFileRead is the most that GET /admin/logs reads from the end of the log file.
	maxLogFileRead = 1 << 20
	// logFileCacheTTL is how long a parsed read of the log file is kept.
	logFileCacheTTL = 2 * time.Second
)

// LogFile tells a production kernel where its log file is and how its lines
// look, so that GET /admin/logs can read the end of the file. The values come
// from the log: config (adapters/logging Config), never from a request.
type LogFile struct {
	// Path is the current log file. Empty means the kernel writes no log file
	// (output stderr or stdout): GET /admin/logs then answers 404.
	Path       string
	Format     string            // json (default) or text
	Keys       map[string]string // renames of time, level, msg, source, as in log.keys
	TimeFormat string            // log.time_format: a Go layout, unix, unix_ms or empty
}

// WithLogFile makes GET /admin/logs read the end of the log file. It is for
// production, where the kernel keeps no log buffer. When a log buffer is on,
// the buffer wins. Only the newest 1 MiB of the current file is read; rotated
// and compressed files are never read. The lines in the file are already
// masked by the logger, so the kernel masks nothing more.
func WithLogFile(f LogFile) Option {
	return func(k *Kernel) {
		f.Keys = maps.Clone(f.Keys)
		k.logFile = &logFileReader{cfg: f}
	}
}

// fileLine is one parsed line of the log file. seq is the byte offset where
// the line starts.
type fileLine struct {
	logLine
	levelText string // the level as written; "" for a text line
	known     bool   // the level is debug, info, warn or error (or a step of one)
}

// fileRead is one parsed read of the end of the file, oldest line first.
type fileRead struct {
	at     time.Time
	fileID string
	size   int    // bytes read
	file   uint64 // the file size at read
	cursor uint64 // the end of the last whole line: the file size at read, less a line still being written
	lines  []fileLine
}

// logFileReader reads and caches the end of the log file. One per kernel.
type logFileReader struct {
	cfg   LogFile
	mu    sync.Mutex
	cache *fileRead
}

// errLogFileUnreadable is returned when the file cannot be opened or read.
var errLogFileUnreadable = fmt.Errorf("the log file cannot be read")

// read returns the parsed end of the file, from the cache when it is newer
// than 2 seconds.
func (r *logFileReader) read(now time.Time) (*fileRead, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.cache; c != nil && now.Sub(c.at) >= 0 && now.Sub(c.at) < logFileCacheTTL {
		return c, nil
	}
	f, err := os.Open(r.cfg.Path) // read-only
	if err != nil {
		return nil, errLogFileUnreadable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errLogFileUnreadable
	}
	size := st.Size()
	start := size - maxLogFileRead
	if start < 0 {
		start = 0
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return nil, errLogFileUnreadable
	}
	buf = buf[:n]
	res := &fileRead{at: now, fileID: fileID(st), size: n, file: uint64(size)}
	off := start
	if start > 0 { // the first line is cut: skip it
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			buf = nil
		} else {
			buf, off = buf[i+1:], off+int64(i)+1
		}
	}
	// A last line with no newline is still being written: leave it for the next read.
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		buf = buf[:i+1]
	} else {
		buf = nil
	}
	res.cursor = uint64(off) + uint64(len(buf))
	for len(buf) > 0 {
		i := bytes.IndexByte(buf, '\n')
		line := bytes.TrimRight(buf[:i], "\r")
		if len(line) > 0 {
			if l, ok := r.parse(line); ok {
				l.seq = uint64(off)
				res.lines = append(res.lines, l)
			}
		}
		buf, off = buf[i+1:], off+int64(i)+1
	}
	r.cache = res
	return res, nil
}

func (r *logFileReader) key(name string) string {
	if to := r.cfg.Keys[name]; to != "" {
		return to
	}
	return name
}

// parse reads one line. A text line becomes the message, with no level.
func (r *logFileReader) parse(line []byte) (fileLine, bool) {
	if r.cfg.Format == "text" {
		return fileLine{logLine: logLine{msg: string(line)}}, true
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return fileLine{}, false
	}
	var l fileLine
	if v, ok := m[r.key("time")]; ok {
		delete(m, r.key("time"))
		l.time = r.parseTime(v)
	}
	if v, ok := m[r.key("level")]; ok {
		delete(m, r.key("level"))
		l.levelText = scalar(v)
		var lv slog.Level
		if err := lv.UnmarshalText([]byte(l.levelText)); err == nil {
			l.level, l.known = lv, true
		}
	}
	if v, ok := m[r.key("msg")]; ok {
		delete(m, r.key("msg"))
		l.msg = scalar(v)
	}
	if v, ok := m[r.key("source")]; ok {
		delete(m, r.key("source"))
		src := scalar(v)
		if s, ok := v.(map[string]any); ok {
			src = fmt.Sprintf("%s:%s", scalar(s["file"]), scalar(s["line"]))
		}
		l.attrs = append(l.attrs, logKV{"source", src})
	}
	if v, ok := m["request_id"].(string); ok {
		delete(m, "request_id")
		l.requestID = v
	}
	if v, ok := m["trace_id"].(string); ok {
		delete(m, "trace_id")
		l.traceID = v
	}
	l.attrs = flattenJSON(l.attrs, "", m)
	return l, true
}

// parseTime reads the time as log.time_format wrote it. A time that does not
// parse gives the zero time, which the answer shows as "".
func (r *logFileReader) parseTime(v any) time.Time {
	s := scalar(v)
	switch r.cfg.TimeFormat {
	case "unix", "unix_ms":
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return time.Time{}
		}
		if r.cfg.TimeFormat == "unix" {
			return time.Unix(n, 0).UTC()
		}
		return time.UnixMilli(n).UTC()
	case "":
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return time.Time{}
		}
		return t.UTC()
	default:
		t, err := time.Parse(r.cfg.TimeFormat, s)
		if err != nil {
			return time.Time{}
		}
		return t.UTC()
	}
}

func scalar(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// flattenJSON turns nested objects (slog groups) into dotted keys, in key order.
func flattenJSON(dst []logKV, prefix string, m map[string]any) []logKV {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		name := k
		if prefix != "" {
			name = prefix + "." + k
		}
		if sub, ok := m[k].(map[string]any); ok {
			dst = flattenJSON(dst, name, sub)
			continue
		}
		dst = append(dst, logKV{name, scalar(m[k])})
	}
	return dst
}

// query returns matching lines, newest first. after is a byte offset: lines
// that start at or after it are new. An after past the end of the file means
// the file was rotated: the newest lines of the new file are returned.
func (fr *fileRead) query(min slog.Level, levelSet bool, q string, after uint64, limit int) []fileLine {
	q = strings.ToLower(q)
	if after > fr.file {
		after = 0
	}
	var out []fileLine
	for i := len(fr.lines) - 1; i >= 0 && len(out) < limit; i-- {
		l := fr.lines[i]
		if after > 0 && l.seq < after {
			break
		}
		if levelSet && (!l.known || l.level < min) {
			continue
		}
		if q != "" && !l.matches(q) {
			continue
		}
		out = append(out, l)
	}
	return out
}
