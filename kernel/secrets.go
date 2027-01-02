// kernel/secrets.go

package kernel

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/gopcorn/kernel/sdk"
)

// LookupSecret reads a secret by name. It returns the value of the environment
// variable NAME. If NAME is not set, it reads the file that NAME_FILE names,
// without the white space at its end. A secret manager can mount such a file,
// and a changed file is read again by ReloadSecrets. It is like os.LookupEnv.
func LookupSecret(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	if path, ok := os.LookupEnv(name + "_FILE"); ok && path != "" {
		b, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
		if err != nil {
			return "", false // the guard reports a missing secret at startup
		}
		return strings.TrimSpace(string(b)), true
	}
	return "", false
}

// liveGuard is a guard that is ready to run. ReloadSecrets can replace its
// function while requests run, so each call loads it from an atomic pointer.
type liveGuard struct {
	g  sdk.Guard
	fn atomic.Pointer[sdk.GuardFunc]
}

func newLiveGuard(g sdk.Guard, fn sdk.GuardFunc) *liveGuard {
	lg := &liveGuard{g: g}
	lg.fn.Store(&fn)
	return lg
}

func (l *liveGuard) run(ctx context.Context, r sdk.GuardRequest) error { return (*l.fn.Load())(ctx, r) }

// ReloadSecrets reads the secrets of all guards again, and the kernel uses the
// new values from the next request. A guard whose secret cannot be read keeps
// the old one. The errors are returned together. The ready-made kernel calls it
// on SIGHUP. Use NAME_FILE variables (see LookupSecret) so that a secret can change.
func (k *Kernel) ReloadSecrets() error {
	var errs []string
	for name, e := range k.entries() {
		for op, g := range e.guarded {
			for i, lg := range g.guards {
				fn, err := lg.g.Prepare(k.getenv)
				if err != nil {
					errs = append(errs, fmt.Sprintf("%s.%s guard %d: %v", name, op, i+1, err))
					continue
				}
				lg.fn.Store(&fn)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("reload secrets: %s", strings.Join(errs, "; "))
	}
	return nil
}
