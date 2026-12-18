package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceStamp(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package a")
	base := sourceStamp(dir)
	if sourceStamp(dir) != base {
		t.Fatal("stamp changed with no change")
	}
	write("notes.txt", "x")
	write(".git/x.go", "ignored")
	write("vendor/v.go", "ignored")
	if sourceStamp(dir) != base {
		t.Fatal("ignored files changed the stamp")
	}
	write("cmd/features/features.yaml", "a: 1")
	if sourceStamp(dir) == base {
		t.Fatal("a YAML file did not change the stamp")
	}
	base = sourceStamp(dir)
	write("cmd/features/b.go", "package main")
	if sourceStamp(dir) == base {
		t.Fatal("a new Go file did not change the stamp")
	}
}

func TestWatchSourcesSendsOnce(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := watchSources(ctx, dir, 20*time.Millisecond)
	for _, n := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("package a"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("no change reported")
	}
	select {
	case <-ch:
		t.Fatal("one burst of changes gave two values")
	case <-time.After(300 * time.Millisecond):
	}
}
