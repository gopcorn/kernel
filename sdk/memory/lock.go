// sdk/memory/lock.go

package memory

import (
	"context"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Locker is an in-process sdk.Locker. It does not span processes: use it for a
// single kernel, for tests, and as the fallback when no database is set.
type Locker struct {
	mu   sync.Mutex
	held map[string]*lease
}

// NewLocker returns an empty Locker.
func NewLocker() *Locker { return &Locker{held: map[string]*lease{}} }

// TryLock implements sdk.Locker.
func (l *Locker) TryLock(ctx context.Context, name string, _ time.Duration) (sdk.Lease, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.held[name]; ok {
		return nil, false, nil
	}
	ls := &lease{l: l, name: name, lost: make(chan struct{})}
	l.held[name] = ls
	return ls, true, nil
}

// Break marks the lease on name as lost and frees the lock, as a failed renewal
// would. For tests.
func (l *Locker) Break(name string) {
	l.mu.Lock()
	ls := l.held[name]
	delete(l.held, name)
	l.mu.Unlock()
	if ls != nil {
		ls.once.Do(func() { close(ls.lost) })
	}
}

type lease struct {
	l    *Locker
	name string
	lost chan struct{}
	once sync.Once
}

func (s *lease) Lost() <-chan struct{} { return s.lost }

func (s *lease) Unlock(context.Context) error {
	s.l.mu.Lock()
	if s.l.held[s.name] == s {
		delete(s.l.held, s.name)
	}
	s.l.mu.Unlock()
	return nil
}
