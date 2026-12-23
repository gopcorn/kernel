package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionFromBuildInfo(t *testing.T) {
	dep := func(path, ver string, repl *debug.Module) *debug.Module {
		return &debug.Module{Path: path, Version: ver, Replace: repl}
	}
	for _, tc := range []struct {
		name string
		deps []*debug.Module
		want string
	}{
		{"released module", []*debug.Module{dep("github.com/gopcorn/kernel/sdk", "v1.4.0", nil), dep(kernelModule, "v1.7.0", nil)}, "v1.7.0"},
		{"replaced by a checkout", []*debug.Module{dep(kernelModule, "v1.7.0", &debug.Module{Path: "../kernel"})}, "dev"},
		{"workspace build", []*debug.Module{dep(kernelModule, "(devel)", nil)}, "dev"},
		{"module missing", []*debug.Module{dep("github.com/gopcorn/kernel/sdk", "v1.4.0", nil)}, "dev"},
		{"no deps", nil, "dev"},
	} {
		if got := versionFromBuildInfo(&debug.BuildInfo{Deps: tc.deps}); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The release workflow may pass the whole tag; the program shows the version only.
func TestVersionHasNoTagPrefix(t *testing.T) {
	old := version
	defer func() { version = old }()
	version = "kernel/v1.9.2"
	setVersion()
	if version != "v1.9.2" {
		t.Fatalf("version = %q, want v1.9.2", version)
	}
}
