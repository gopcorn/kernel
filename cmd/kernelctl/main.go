// cmd/kernelctl/main.go

// Command kernelctl scaffolds projects and features for the gopcorn kernel and
// drives a running kernel's admin API. It uses only the standard library.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
// When it is not set, it comes from the module version that "go install"
// records in the binary, and is "dev" for a local build.
var version = moduleVersion()

func moduleVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

const usage = `kernelctl: work with the gopcorn kernel

Scaffolding
  kernelctl new project <module-path> [dir]   create a runnable project: your features run in their
                                              own process, next to the ready-made kernel
        --embedded            put the kernel in your program (cmd/server) instead; needed for
                              nothing in the default layout, but you control main.go
        --kernel-path <dir>   use a local checkout of the kernel repository
                              (instead of downloading released versions)
        --no-get              do not run "go get" / "go mod tidy"
  kernelctl new feature <name>                add features/<name> to the project in the current directory
  kernelctl new workflow <feature> <name>     add a workflow (and its test) to a feature

Run
  kernelctl dev [--kernel <path>] [--addr :8080] [--admin-addr 127.0.0.1:9090] [--no-watch]
                                              start the ready-made kernel and the features process of the
                                              project in the current directory; Ctrl-C stops both.
                                              Settings come from kernel.env (see kernel.env.example)

Config
  kernelctl config check <file>               check a kernel config file as the kernel would at startup
  kernelctl config print <file>               every value and the layer it came from (secrets hidden)
  kernelctl config diff <a> <b>               what differs between two files
  kernelctl build --config <file> [-o bin] [--kernel-path <dir>] [--seal] [--without <names>]
                                              build the ready-made kernel with the file compiled into it
        --seal                the file's values win over the environment; no external file is read
        --without <names>     leave batteries out of the binary: kafka, mongodb, nats, otel, rabbitmq, sqlite, streams, temporal

Sign-in config
  kernelctl auth check [--no-env] <file>      check a KERNEL_AUTH_CONFIG file as the kernel would at startup
        --no-env              do not require the secrets it names to be set here

A running kernel (set KERNEL_URL, default http://127.0.0.1:8080, and KERNEL_ADMIN_TOKEN, the token to send, one from the kernel's KERNEL_ADMIN_TOKENS_FILE;
  with a private CA set KERNEL_CACERT, and KERNEL_CLIENT_CERT and KERNEL_CLIENT_KEY when the admin listener asks for a client certificate)
  kernelctl features                          list features, state, rollout and tenant switches
  kernelctl features on|off <name>            switch a feature on or off for everyone
  kernelctl features percent <name> <0-100>   roll a feature out to a share of users (100 removes the limit)
  kernelctl features tenant <name> <tenant> on|off|clear
                                              give one tenant its own switch (clear removes it)
  kernelctl op on|off <feature.operation>     switch one operation off or on (503 operation_off while off)
  kernelctl ops [feature]                     list operations with their access level, required scopes and guards
  kernelctl workflows [list]                  workflows of the kernel's engine: id, name, status
  kernelctl workflows show <id>               one workflow with its result or error
  kernelctl workflows signal <id> <signal> [json]
                                              send a signal to a running workflow
  kernelctl workflows terminate <id> [reason] stop a workflow (an audited admin change)
  kernelctl runners list                      the runners of features: state, ready, restarts, last error
  kernelctl policy show                       the policy file in force (KERNEL_POLICY_FILE)
  kernelctl policy reload                     read the policy file again; a file with a mistake is refused
  kernelctl version
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kernelctl:", err)
		os.Exit(1)
	}
}
