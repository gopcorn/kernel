// kernel/flags_file_test.go

package kernel

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileFlagsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flags.json")
	ctx := context.Background()

	first := NewFileFlags(path)
	if got, err := first.Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("fresh store: %v, %v", got, err)
	}
	if err := first.Save(ctx, "echo", false); err != nil {
		t.Fatal(err)
	}
	if err := first.Save(ctx, "calls", true); err != nil {
		t.Fatal(err)
	}

	second := NewFileFlags(path) // a new process
	got, err := second.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["echo"] || !got["calls"] || len(got) != 2 {
		t.Fatalf("loaded %v", got)
	}
}

func TestFileFlagsRejectCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flags.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileFlags(path).Load(context.Background()); err == nil {
		t.Fatal("a corrupt file must be an error, not an empty store")
	}
}

func TestFlagsSurviveKernelRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flags.json")
	ctx := context.Background()

	k1 := New(WithFlagStore(NewFileFlags(path)))
	if err := k1.flags.Save(ctx, "echo", false); err != nil {
		t.Fatal(err)
	}
	k2 := New(WithFlagStore(NewFileFlags(path)))
	if err := k2.LoadFlags(ctx); err != nil {
		t.Fatal(err)
	}
	if k2.flagEnabled("echo") {
		t.Fatal("echo was switched off before the restart and must stay off")
	}
	if !k2.flagEnabled("other") {
		t.Fatal("an unknown feature is on")
	}
}
