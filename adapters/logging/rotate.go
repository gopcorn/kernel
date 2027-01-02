// adapters/logging/rotate.go

package logging

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RotatorConfig says when a log file is rotated and how many old ones are kept.
type RotatorConfig struct {
	Path       string
	Mode       os.FileMode   // permissions of a new file; 0 means 0640
	MaxSize    int64         // rotate before a write that would pass this many bytes; 0 means never
	MaxAge     time.Duration // delete rotated files older than this; 0 keeps them
	MaxBackups int           // keep at most this many rotated files; 0 keeps all
	Compress   bool          // gzip rotated files
}

// Rotator is an io.WriteCloser for a log file. It rotates by size, prunes by
// age and count, compresses old files, and can reopen the file when something
// else (logrotate) has moved it.
//
// A rotated file is named name-20260102T150405.000.ext, with .gz added when
// compressed, in the same directory.
type Rotator struct {
	cfg RotatorConfig
	now func() time.Time

	mu   sync.Mutex
	f    *os.File
	size int64
	wg   sync.WaitGroup // background compression and pruning
}

// NewRotator opens (or creates) the file.
func NewRotator(cfg RotatorConfig) (*Rotator, error) {
	if cfg.Path == "" {
		return nil, fmt.Errorf("log file: no path")
	}
	if cfg.Mode == 0 {
		cfg.Mode = 0o640
	}
	r := &Rotator{cfg: cfg, now: time.Now}
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o750); err != nil {
		return nil, err
	}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Rotator) open() error {
	f, err := os.OpenFile(r.cfg.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, r.cfg.Mode)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

// Write appends p, rotating first if it would not fit. A line is never split
// across two files.
func (r *Rotator) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	if r.cfg.MaxSize > 0 && r.size > 0 && r.size+int64(len(p)) > r.cfg.MaxSize {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// Rotate closes the current file, renames it, and starts a new one.
func (r *Rotator) Rotate() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rotate()
}

func (r *Rotator) rotate() error {
	if r.f != nil {
		if err := r.f.Close(); err != nil {
			return err
		}
		r.f = nil
	}
	dir, base, ext := r.parts()
	// Two rotations in one millisecond must not share a name, or the second would replace the first.
	at := r.now().UTC()
	var backup string
	for {
		backup = filepath.Join(dir, base+"-"+at.Format("20060102T150405.000")+ext)
		_, e1 := os.Stat(backup)
		_, e2 := os.Stat(backup + ".gz")
		if os.IsNotExist(e1) && os.IsNotExist(e2) {
			break
		}
		at = at.Add(time.Millisecond)
	}
	if err := os.Rename(r.cfg.Path, backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := r.open(); err != nil {
		return err
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if r.cfg.Compress {
			_ = compressFile(backup, r.cfg.Mode)
		}
		r.prune()
	}()
	return nil
}

// Reopen closes and opens the file again, without renaming it. Call it after
// logrotate has moved the file (on SIGHUP).
func (r *Rotator) Reopen() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
	return r.open()
}

// Close waits for background work and closes the file.
func (r *Rotator) Close() error {
	r.wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

func (r *Rotator) parts() (dir, base, ext string) {
	dir = filepath.Dir(r.cfg.Path)
	name := filepath.Base(r.cfg.Path)
	ext = filepath.Ext(name)
	return dir, strings.TrimSuffix(name, ext), ext
}

// backup is a rotated file found in the directory.
type backup struct {
	path string
	at   time.Time
}

func (r *Rotator) backups() []backup {
	dir, base, ext := r.parts()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []backup
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".gz")
		rest, ok := strings.CutPrefix(name, base+"-")
		if !ok {
			continue
		}
		stamp, ok := strings.CutSuffix(rest, ext)
		if !ok {
			continue
		}
		t, err := time.Parse("20060102T150405.000", stamp)
		if err != nil {
			continue
		}
		out = append(out, backup{filepath.Join(dir, e.Name()), t})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.After(out[j].at) }) // newest first
	return out
}

func (r *Rotator) prune() {
	for i, b := range r.backups() {
		tooMany := r.cfg.MaxBackups > 0 && i >= r.cfg.MaxBackups
		tooOld := r.cfg.MaxAge > 0 && r.now().Sub(b.at) > r.cfg.MaxAge
		if tooMany || tooOld {
			_ = os.Remove(b.path)
		}
	}
}

// compressFile replaces path with path.gz. mode is the mode of the log file, so a
// private log stays private when it is compressed.
func compressFile(path string, mode os.FileMode) error {
	in, err := os.Open(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := path + ".gz.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode) // #nosec G302 G304 -- the operator sets the path and the mode
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	_, err = io.Copy(zw, in)
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path+".gz"); err != nil {
		return err
	}
	return os.Remove(path)
}
