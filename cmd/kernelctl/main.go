// cmd/kernelctl/main.go

// Command kernelctl scaffolds projects and features for the gopcorn kernel and
// drives a running kernel's admin API. It uses only the standard library.
package main

import (
	"fmt"
	"os"
)

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
var version = "dev"

const usage = `kernelctl: work with the gopcorn kernel

Scaffolding
  kernelctl new project <module-path> [dir]   create a runnable project
        --kernel-path <dir>   use a local checkout of the kernel repository
                              (instead of downloading released versions)
        --no-get              do not run "go get" / "go mod tidy"
  kernelctl new feature <name>                add features/<name> to the project in the current directory

A running kernel (set KERNEL_URL, default http://127.0.0.1:8080, and KERNEL_ADMIN_TOKEN)
  kernelctl features                          list features, state, rollout and tenant switches
  kernelctl features on|off <name>            switch a feature on or off for everyone
  kernelctl features percent <name> <0-100>   roll a feature out to a share of users (100 removes the limit)
  kernelctl features tenant <name> <tenant> on|off|clear
                                              give one tenant its own switch (clear removes it)
  kernelctl version
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kernelctl:", err)
		os.Exit(1)
	}
}
