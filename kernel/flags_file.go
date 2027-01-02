// kernel/flags_file.go

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// FileFlags is a FlagStore that keeps flags in one JSON file, so they survive
// a restart. It is meant for a single kernel process. Use a shared store (such
// as the Postgres one) when several kernels run side by side.
type FileFlags struct {
	path string
	mu   sync.Mutex
}

// NewFileFlags returns a store that reads and writes path. The file is
// created on the first Save; a missing file means "no flags saved yet".
func NewFileFlags(path string) *FileFlags { return &FileFlags{path: path} }

func (f *FileFlags) Load(context.Context) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.read()
}

func (f *FileFlags) read() (map[string]bool, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	flags := map[string]bool{}
	if len(data) == 0 {
		return flags, nil
	}
	if err := json.Unmarshal(data, &flags); err != nil {
		return nil, fmt.Errorf("flags file %s: %w", f.path, err)
	}
	return flags, nil
}

// Save writes through a temporary file and a rename, so a crash never leaves
// a half-written file behind.
func (f *FileFlags) Save(_ context.Context, feature string, enabled bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	flags, err := f.read()
	if err != nil {
		return err
	}
	flags[feature] = enabled
	data, err := json.MarshalIndent(flags, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".flags-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.path)
}

// settingsPath is where tenant switches and rollouts are kept: next to the flags file.
func (f *FileFlags) settingsPath() string { return f.path + ".settings.json" }

func (f *FileFlags) LoadSettings(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return readJSONMap[string](f.settingsPath())
}

func (f *FileFlags) SaveSetting(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := readJSONMap[string](f.settingsPath())
	if err != nil {
		return err
	}
	if value == "" {
		delete(m, key)
	} else {
		m[key] = value
	}
	return writeJSONAtomic(f.settingsPath(), m)
}

func readJSONMap[V any](path string) (map[string]V, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if errors.Is(err, os.ErrNotExist) {
		return map[string]V{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]V{}
	if len(data) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".flags-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
