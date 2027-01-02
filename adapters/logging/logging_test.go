package logging

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultIsJSONOnStderrAtInfo(t *testing.T) {
	var out, errb bytes.Buffer
	l, err := New(Config{}, &out, &errb)
	if err != nil {
		t.Fatal(err)
	}
	l.Debug("hidden")
	l.Info("shown", "k", 1)
	if out.Len() != 0 {
		t.Fatal("nothing on stdout by default")
	}
	var m map[string]any
	if err := json.Unmarshal(errb.Bytes(), &m); err != nil || m["msg"] != "shown" || m["k"] != float64(1) {
		t.Fatalf("%v %s", err, errb.String())
	}
	if strings.Contains(errb.String(), "hidden") {
		t.Fatal("debug leaked at info")
	}
}

func TestFormatsAndOutputs(t *testing.T) {
	var out, errb bytes.Buffer
	l, _ := New(Config{Format: "text", Output: "stdout", Level: "debug"}, &out, &errb)
	l.Debug("hello", "a", "b")
	if !strings.Contains(out.String(), "level=DEBUG") || !strings.Contains(out.String(), "a=b") || errb.Len() != 0 {
		t.Fatalf("out=%q err=%q", out.String(), errb.String())
	}
	dir := t.TempDir()
	out.Reset()
	l, err := New(Config{Output: "both", File: File{Path: filepath.Join(dir, "k.log")}}, &out, &errb)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("twice")
	l.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "k.log"))
	if !strings.Contains(string(b), "twice") || !strings.Contains(out.String(), "twice") {
		t.Fatalf("file=%q stdout=%q", b, out.String())
	}
	st, _ := os.Stat(filepath.Join(dir, "k.log"))
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestRuntimeLevelChange(t *testing.T) {
	var errb bytes.Buffer
	l, _ := New(Config{}, nil, &errb)
	l.Debug("no")
	l.Level.Set(slog.LevelDebug)
	l.Debug("yes")
	if strings.Contains(errb.String(), `"no"`) || !strings.Contains(errb.String(), `"yes"`) {
		t.Fatal(errb.String())
	}
}

func TestRedaction(t *testing.T) {
	var errb bytes.Buffer
	l, _ := New(Config{Redact: []string{"msisdn"}}, nil, &errb)
	l.Info("x", "Authorization", "Bearer abc", "password", "p", "stripe_key", "k", "msisdn", "254700", "user", "sam",
		slog.Group("g", "api_token", "t", "ok", "fine"))
	s := errb.String()
	for _, leak := range []string{"Bearer abc", `"p"`, `"k"`, "254700", `"t"`} {
		if strings.Contains(s, leak) {
			t.Errorf("leaked %s in %s", leak, s)
		}
	}
	if !strings.Contains(s, "sam") || !strings.Contains(s, "fine") {
		t.Fatalf("over-masked: %s", s)
	}
}

func TestValidate(t *testing.T) {
	for name, c := range map[string]Config{
		"level":   {Level: "loud"},
		"format":  {Format: "xml"},
		"output":  {Output: "syslog"},
		"neg":     {File: File{MaxSizeMB: -1}},
		"badmode": {File: File{Mode: "rw"}},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestFileOutputNeedsAPath(t *testing.T) {
	if _, err := New(Config{Output: "file"}, nil, nil); err == nil {
		t.Fatal("want an error")
	}
}

func TestApplyEnv(t *testing.T) {
	env := map[string]string{"KERNEL_LOG_LEVEL": "debug", "KERNEL_LOG_FILE": "/x/k.log", "KERNEL_LOG_MAX_SIZE_MB": "5", "KERNEL_LOG_COMPRESS": "true", "KERNEL_LOG_REDACT": "a,b"}
	c := Config{Format: "text"}
	if err := c.ApplyEnv(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if c.Level != "debug" || c.Format != "text" || c.Output != "file" || c.File.MaxSizeMB != 5 || !c.File.Compress || len(c.Redact) != 2 {
		t.Fatalf("%+v", c)
	}
	env["KERNEL_LOG_MAX_SIZE_MB"] = "lots"
	if err := (&Config{}).ApplyEnv(func(k string) string { return env[k] }); err == nil {
		t.Fatal("want an error")
	}
}

// --- rotation ---

func rotator(t *testing.T, cfg RotatorConfig) (*Rotator, *time.Time) {
	t.Helper()
	cfg.Path = filepath.Join(t.TempDir(), "app.log")
	r, err := NewRotator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return clock }
	t.Cleanup(func() { r.Close() })
	return r, &clock
}

func names(t *testing.T, r *Rotator) []string {
	t.Helper()
	r.wg.Wait()
	es, _ := os.ReadDir(filepath.Dir(r.cfg.Path))
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestRotatesBySizeWithoutSplittingALine(t *testing.T) {
	r, clock := rotator(t, RotatorConfig{MaxSize: 20})
	for i := 0; i < 3; i++ {
		*clock = clock.Add(time.Second)
		if _, err := r.Write([]byte("0123456789\n")); err != nil { // 11 bytes: two do not fit in 20
			t.Fatal(err)
		}
	}
	got := names(t, r)
	if len(got) != 3 { // app.log plus two rotated files
		t.Fatalf("files: %v", got)
	}
	for _, n := range got {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(r.cfg.Path), n))
		if string(b) != "0123456789\n" {
			t.Fatalf("%s holds %q: a line was split or lost", n, b)
		}
	}
}

func TestPrunesByCountAndAge(t *testing.T) {
	r, clock := rotator(t, RotatorConfig{MaxBackups: 2})
	for i := 0; i < 5; i++ {
		*clock = clock.Add(time.Hour)
		r.Write([]byte("x\n"))
		if err := r.Rotate(); err != nil {
			t.Fatal(err)
		}
		r.wg.Wait()
	}
	if got := names(t, r); len(got) != 3 { // 2 backups + the live file
		t.Fatalf("count: %v", got)
	}
	r.cfg.MaxBackups, r.cfg.MaxAge = 0, 90*time.Minute
	*clock = clock.Add(time.Hour) // the older backup is now 2h old, the newer 1h
	r.prune()
	if got := names(t, r); len(got) != 2 {
		t.Fatalf("age: %v", got)
	}
}

func TestCompress(t *testing.T) {
	r, clock := rotator(t, RotatorConfig{Compress: true})
	*clock = clock.Add(time.Second)
	r.Write([]byte("keep me\n"))
	if err := r.Rotate(); err != nil {
		t.Fatal(err)
	}
	var gz string
	for _, n := range names(t, r) {
		if strings.HasSuffix(n, ".gz") {
			gz = n
		}
		if strings.HasSuffix(n, ".tmp") {
			t.Fatalf("temp file left: %s", n)
		}
	}
	if gz == "" {
		t.Fatalf("no gz file: %v", names(t, r))
	}
	f, _ := os.Open(filepath.Join(filepath.Dir(r.cfg.Path), gz))
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(zr)
	if string(b) != "keep me\n" {
		t.Fatalf("%q", b)
	}
	if len(names(t, r)) != 2 {
		t.Fatalf("the plain backup should be gone: %v", names(t, r))
	}
}

// A compressed backup keeps the mode of the log: the audit log is 0600.
func TestCompressKeepsTheMode(t *testing.T) {
	r, err := File{Mode: "0600", Compress: true}.rotator(filepath.Join(t.TempDir(), "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Write([]byte("private\n")); err != nil {
		t.Fatal(err)
	}
	if err := r.Rotate(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil { // waits for the compression
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(filepath.Dir(r.cfg.Path), "*.gz"))
	if err != nil || len(found) != 1 {
		t.Fatalf("gz files: %v, %v", found, err)
	}
	st, err := os.Stat(found[0])
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", st.Mode())
	}
}

func TestReopenAfterExternalMove(t *testing.T) {
	r, _ := rotator(t, RotatorConfig{})
	r.Write([]byte("before\n"))
	moved := r.cfg.Path + ".1"
	if err := os.Rename(r.cfg.Path, moved); err != nil { // what logrotate does
		t.Fatal(err)
	}
	if err := r.Reopen(); err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("after\n"))
	a, _ := os.ReadFile(moved)
	b, _ := os.ReadFile(r.cfg.Path)
	if string(a) != "before\n" || string(b) != "after\n" {
		t.Fatalf("moved=%q new=%q", a, b)
	}
}

func TestConcurrentWritesAreWholeLines(t *testing.T) {
	r, _ := rotator(t, RotatorConfig{MaxSize: 4096, MaxBackups: 100})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				r.Write([]byte("a whole line of text\n"))
			}
		}()
	}
	wg.Wait()
	total := 0
	for _, n := range names(t, r) {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(r.cfg.Path), n))
		for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
			if line != "" && line != "a whole line of text" {
				t.Fatalf("torn line %q", line)
			}
			if line != "" {
				total++
			}
		}
	}
	if total != 1600 {
		t.Fatalf("lost lines: %d of 1600", total)
	}
}

func TestAuditFileUsesTheSameRotation(t *testing.T) {
	dir := t.TempDir()
	l, err := New(Config{AuditFile: filepath.Join(dir, "audit.log"), File: File{MaxSizeMB: 1}}, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Audit == nil || l.Audit.cfg.MaxSize != 1<<20 {
		t.Fatalf("audit rotator: %+v", l.Audit)
	}
}

func TestKeysAndTimeFormat(t *testing.T) {
	var errb bytes.Buffer
	l, err := New(Config{TimeFormat: "unix", Keys: map[string]string{"level": "severity", "msg": "message"}}, nil, &errb)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("hi")
	var m map[string]any
	if err := json.Unmarshal(errb.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["severity"] != "INFO" || m["message"] != "hi" || m["time"] == nil {
		t.Fatalf("%v", m)
	}
	if _, ok := m["time"].(float64); !ok {
		t.Fatalf("time should be a number: %v", m["time"])
	}
	if _, err := New(Config{Keys: map[string]string{"bogus": "x"}}, nil, nil); err == nil {
		t.Fatal("unknown key must be refused")
	}
}
