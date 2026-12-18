// sdk/lock.go: a lock that one holder at a time can take, across processes.
package sdk

import (
	"context"
	"time"
)

// Locker gives a named lock to one holder at a time. The kernel uses it to run
// an exclusive Runner on one instance of a cluster. Postgres (an advisory lock)
// and Redis or Valkey (a key with a lease) implement it; sdk/memory has one for
// a single process.
//
// A lock is a lease, not a fence: after a network failure two holders can both
// believe they hold it for a short time (up to ttl). Work that is run under a
// lock must still be safe to repeat.
type Locker interface {
	// TryLock takes the lock name without waiting. ok is false, with a nil
	// error, when another holder has it. The lease keeps itself alive until it
	// is unlocked or lost. ttl is how long the lock survives if the holder
	// disappears without unlocking (a crash); the adapter renews it about
	// three times in that time.
	TryLock(ctx context.Context, name string, ttl time.Duration) (lease Lease, ok bool, err error)
}

// Lease is a lock that is held.
type Lease interface {
	// Lost is closed when the holder can no longer be sure it has the lock: the
	// renewal failed or the connection broke. The holder must stop its work.
	Lost() <-chan struct{}
	// Unlock gives the lock back. It is safe to call more than once.
	Unlock(ctx context.Context) error
}
