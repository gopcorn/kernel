package main

import (
	"runtime/debug"
	"strings"
)

// kernelModule is the module whose version the kernel program reports.
const kernelModule = "github.com/gopcorn/kernel/kernel"

func init() { setVersion() }

// setVersion normalises the version at start.
func setVersion() {
	version = strings.TrimPrefix(version, "kernel/") // a release tag is kernel/v1.2.3; the version is v1.2.3
	if version == "dev" {
		version = moduleVersion()
	}
}

// moduleVersion is the version of the kernel module that this program was built
// with, read from the build info that "go install" records. It is "dev" for a
// build in a checkout or with a replaced module.
//
// The program has no version of its own: it is not released by itself, so
// "go install" gives it a pseudo-version.
func moduleVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	return versionFromBuildInfo(bi)
}

func versionFromBuildInfo(bi *debug.BuildInfo) string {
	for _, d := range bi.Deps {
		if d.Path != kernelModule {
			continue
		}
		if d.Replace != nil {
			return "dev"
		}
		if v := d.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}
