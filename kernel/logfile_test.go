package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fileLogsBody struct {
	logsBody
	Source string `json:"source"`
	FileID string `json:"file_id"`
}

func getFileLogs(t *testing.T, url, query string) fileLogsBody {
	t.Helper()
	res, body := do(t, "GET", url+"/admin/logs"+query, "logslogslogslogs", "")
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var b fileLogsBody
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err, body)
	}
	return b
}

func writeLog(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
}

// fileKernel is a kernel with the file backend and a clock that the test moves.
func fileKernel(t *testing.T, lf LogFile) (string, func(time.Duration)) {
	t.Helper()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	k, url := logsKernel(t, WithLogFile(lf))
	var mu sync.Mutex
	k.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return url, func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
}

func TestLogFileRenamedKeysAndTimeFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path,
		`{"ts":1764583200,"severity":"INFO","message":"started","source":{"function":"main.run","file":"main.go","line":12},"request_id":"r1","http":{"status":200},"n":3}`,
		`not json at all`,
		`{"ts":1764583201,"severity":"ERROR","message":"failed","err":"boom"}`)
	url, _ := fileKernel(t, LogFile{Path: path, TimeFormat: "unix",
		Keys: map[string]string{"time": "ts", "level": "severity", "msg": "message", "source": "where"}})
	// "source" is not renamed in this file: with keys.source = where, the plain "source" key is an attribute.
	b := getFileLogs(t, url, "")
	if b.Source != "file" || b.FileID == "" || b.Dropped != 0 || len(b.Lines) != 2 {
		t.Fatalf("%+v", b)
	}
	st, _ := os.Stat(path)
	if b.Cursor != int(st.Size()) || b.Size != int(st.Size()) {
		t.Fatalf("cursor %d size %d, file %d", b.Cursor, b.Size, st.Size())
	}
	e, s := b.Lines[0], b.Lines[1] // newest first
	if e.Msg != "failed" || e.Level != "ERROR" || e.Attrs["err"] != "boom" || e.Time != "2025-12-01T10:00:01Z" {
		t.Fatalf("%+v", e)
	}
	if s.Seq != 0 || s.Msg != "started" || s.RequestID != "r1" || s.Attrs["http.status"] != "200" || s.Attrs["n"] != "3" {
		t.Fatalf("%+v", s)
	}
	if s.Attrs["source.file"] != "main.go" || e.Seq <= s.Seq {
		t.Fatalf("%+v %+v", s, e)
	}
	if b := getFileLogs(t, url, "?level=warn"); len(b.Lines) != 1 || b.Lines[0].Msg != "failed" {
		t.Fatalf("level: %+v", b)
	}
}

func TestLogFileSourceKeyRenamedAndCustomTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `{"when":"2026-12-01 10:00:00","level":"WARN","msg":"slow","where":{"file":"a.go","line":7}}`)
	url, _ := fileKernel(t, LogFile{Path: path, TimeFormat: "2006-01-02 15:04:05",
		Keys: map[string]string{"time": "when", "source": "where"}})
	l := getFileLogs(t, url, "").Lines[0]
	if l.Time != "2026-12-01T10:00:00Z" || l.Attrs["source"] != "a.go:7" || l.Level != "WARN" {
		t.Fatalf("%+v", l)
	}
}

func TestLogFileTextFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `time=2026-12-01T10:00:00Z level=INFO msg=hello user=bob`, `time=2026-12-01T10:00:01Z level=WARN msg=other`)
	url, _ := fileKernel(t, LogFile{Path: path, Format: "text"})
	b := getFileLogs(t, url, "")
	if len(b.Lines) != 2 || b.Lines[0].Level != "" || !strings.Contains(b.Lines[0].Msg, "msg=other") {
		t.Fatalf("%+v", b)
	}
	if b := getFileLogs(t, url, "?q=BOB"); len(b.Lines) != 1 || !strings.Contains(b.Lines[0].Msg, "user=bob") {
		t.Fatalf("q: %+v", b)
	}
	if b := getFileLogs(t, url, "?level=debug"); len(b.Lines) != 0 {
		t.Fatalf("a set level hides lines of unknown level: %+v", b)
	}
}

func TestLogFileOneMiBLimitAndPartialFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	pad := strings.Repeat("x", 1000)
	var lines []string
	for i := 0; i < 3000; i++ { // about 3 MiB
		lines = append(lines, fmt.Sprintf(`{"level":"INFO","msg":"line %d","pad":"%s"}`, i, pad))
	}
	writeLog(t, path, lines...)
	url, _ := fileKernel(t, LogFile{Path: path})
	b := getFileLogs(t, url, "?limit=500&q=line")
	st, _ := os.Stat(path)
	if b.Size != maxLogFileRead || b.Cursor != int(st.Size()) || len(b.Lines) != 500 {
		t.Fatalf("size %d cursor %d lines %d", b.Size, b.Cursor, len(b.Lines))
	}
	if b.Lines[0].Msg != "line 2999" {
		t.Fatalf("newest: %+v", b.Lines[0].Msg)
	}
	// Every line read is whole: the cut first line is skipped, not parsed as a broken line.
	all := getFileLogs(t, url, "?limit=500&after="+fmt.Sprint(st.Size()-maxLogFileRead))
	for _, l := range all.Lines {
		if l.Attrs["pad"] != pad || int64(l.Seq) < st.Size()-maxLogFileRead {
			t.Fatalf("broken line %+v", l.Seq)
		}
	}
}

func TestLogFileCutFirstLineOnly(t *testing.T) {
	r := &logFileReader{cfg: LogFile{Path: filepath.Join(t.TempDir(), "kernel.log")}}
	big := strings.Repeat("y", maxLogFileRead) // one line longer than the window, then a short one
	writeLog(t, r.cfg.Path, `{"msg":"`+big+`"}`, `{"msg":"short"}`)
	fr, err := r.read(time.Now())
	if err != nil || len(fr.lines) != 1 || fr.lines[0].msg != "short" {
		t.Fatalf("%v %+v", err, fr)
	}
}

func TestLogFileRotationAndAfter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `{"level":"INFO","msg":"one"}`, `{"level":"INFO","msg":"two"}`)
	url, advance := fileKernel(t, LogFile{Path: path})
	first := getFileLogs(t, url, "")
	writeLog(t, path, `{"level":"INFO","msg":"three"}`)
	advance(3 * time.Second)
	b := getFileLogs(t, url, fmt.Sprintf("?after=%d", first.Cursor))
	if len(b.Lines) != 1 || b.Lines[0].Msg != "three" || b.Lines[0].Seq != first.Cursor {
		t.Fatalf("after: %+v", b)
	}
	// Rotation: the file is moved away and a new, smaller one starts.
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeLog(t, path, `{"level":"INFO","msg":"new file"}`)
	advance(3 * time.Second)
	r := getFileLogs(t, url, fmt.Sprintf("?after=%d", b.Cursor))
	if len(r.Lines) != 1 || r.Lines[0].Msg != "new file" || r.FileID == first.FileID {
		t.Fatalf("rotation: %+v (ids %s %s)", r, r.FileID, first.FileID)
	}
}

func TestLogFileCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `{"level":"INFO","msg":"one"}`)
	url, advance := fileKernel(t, LogFile{Path: path})
	getFileLogs(t, url, "")
	writeLog(t, path, `{"level":"INFO","msg":"two"}`)
	advance(1900 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ { // concurrent requests share the cache
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b := getFileLogs(t, url, ""); len(b.Lines) != 1 {
				t.Errorf("within 2 s the cached answer is used: %+v", b)
			}
		}()
	}
	wg.Wait()
	advance(200 * time.Millisecond)
	if b := getFileLogs(t, url, ""); len(b.Lines) != 2 {
		t.Fatalf("after 2 s the file is read again: %+v", b)
	}
}

func TestLogFileNotFoundAnswers(t *testing.T) {
	for _, c := range []struct {
		opts []Option
		want string
	}{
		{[]Option{WithLogFile(LogFile{})}, "the kernel writes no log file: set KERNEL_LOG_OUTPUT=both and KERNEL_LOG_FILE to read logs here"},
		{[]Option{WithLogFile(LogFile{Path: filepath.Join(t.TempDir(), "missing.log")})}, "the log file cannot be read"},
		{[]Option{WithLogFile(LogFile{Path: t.TempDir()})}, "the log file cannot be read"},
		{nil, "the log buffer is off (it runs only when KERNEL_ENV is empty or development)"},
	} {
		_, url := logsKernel(t, c.opts...)
		res, body := do(t, "GET", url+"/admin/logs", "logslogslogslogs", "")
		var e struct{ Error string }
		_ = json.Unmarshal([]byte(body), &e)
		if res.StatusCode != 404 || e.Error != c.want {
			t.Errorf("%d %s, want %q", res.StatusCode, body, c.want)
		}
	}
}

func TestLogFileNeedsScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `{"level":"INFO","msg":"one"}`)
	_, url := logsKernel(t, WithLogFile(LogFile{Path: path}))
	if res, _ := do(t, "GET", url+"/admin/logs", "readerreaderreader", ""); res.StatusCode != 403 {
		t.Fatalf("got %d", res.StatusCode)
	}
}

func TestLogBufferWinsOverFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.log")
	writeLog(t, path, `{"level":"INFO","msg":"from file"}`)
	_, url := logsKernel(t, WithLogBuffer(10), WithLogFile(LogFile{Path: path}))
	if b := getFileLogs(t, url, ""); b.Source != "buffer" || b.FileID != "" {
		t.Fatalf("%+v", b)
	}
}
