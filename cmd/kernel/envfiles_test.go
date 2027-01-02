package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileSettings(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "db")
	os.WriteFile(f, []byte("postgres://u:p@h/d\n"), 0o600)
	t.Setenv("DATABASE_URL_FILE", f)
	os.Unsetenv("DATABASE_URL")
	if err := applyFileSettings(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("DATABASE_URL"); got != "postgres://u:p@h/d" {
		t.Fatalf("%q", got)
	}
	os.Unsetenv("DATABASE_URL")
	// Both the variable and the file: refused.
	t.Setenv("DATABASE_URL", "x")
	if err := applyFileSettings(); err == nil {
		t.Fatal("NAME and NAME_FILE together must be refused")
	}
	os.Unsetenv("DATABASE_URL")
	t.Setenv("DATABASE_URL_FILE", filepath.Join(dir, "missing"))
	if err := applyFileSettings(); err == nil {
		t.Fatal("a missing file must stop the kernel")
	}
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, []byte("  \n"), 0o600)
	t.Setenv("DATABASE_URL_FILE", empty)
	if err := applyFileSettings(); err == nil {
		t.Fatal("an empty file must stop the kernel")
	}
	nul := filepath.Join(dir, "nul")
	os.WriteFile(nul, []byte("a\x00b"), 0o600)
	t.Setenv("DATABASE_URL_FILE", nul)
	if err := applyFileSettings(); err == nil {
		t.Fatal("a value that cannot be set must stop the kernel")
	}
}
