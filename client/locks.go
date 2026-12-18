// client/locks.go: a sdk.Locker that takes its locks from the kernel.

package client

import (
	"context"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// kernelLocker takes locks through the kernel's TryLock, KeepLock and Unlock.
// The kernel holds them with its own Locker (Postgres, Redis or in memory), so
// a features process needs no database of its own for an exclusive runner. feature
// is the feature whose runner takes the lock.
type kernelLocker struct {
	kernel  kernelv1.KernelClient
	feature string
}

// kernelLocks is the Locker of a features process that has none of its own. A
// lock name is "runner:<feature>/<runner>", and the kernel takes it for that feature.
type kernelLocks struct{ kernel kernelv1.KernelClient }

func (k kernelLocks) TryLock(ctx context.Context, name string, ttl time.Duration) (sdk.Lease, bool, error) {
	feature := strings.TrimPrefix(name, "runner:")
	feature, _, _ = strings.Cut(feature, "/")
	return kernelLocker{k.kernel, feature}.TryLock(ctx, name, ttl)
}

func (l kernelLocker) TryLock(ctx context.Context, name string, ttl time.Duration) (sdk.Lease, bool, error) {
	r, err := l.kernel.TryLock(ctx, &kernelv1.TryLockRequest{FromFeature: l.feature, Name: name, TtlNanos: int64(ttl)})
	if err != nil {
		return nil, false, err
	}
	if !r.GetOk() {
		return nil, false, nil
	}
	ls := &kernelLease{l: l, name: name, token: r.GetToken(), ttl: ttl, lost: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	go ls.keep()
	return ls, true, nil
}

type kernelLease struct {
	l          kernelLocker
	name       string
	token      string
	ttl        time.Duration
	lost       chan struct{}
	stop, done chan struct{}
	once       sync.Once
}

func (s *kernelLease) Lost() <-chan struct{} { return s.lost }

// keep tells the kernel every ttl/3 that this process is alive. The lease is lost
// when the kernel says so, or when it cannot be reached for two thirds of the ttl.
func (s *kernelLease) keep() {
	defer close(s.done)
	if s.ttl < 300*time.Millisecond {
		s.ttl = 300 * time.Millisecond
	}
	last := time.Now()
	t := time.NewTicker(s.ttl / 3)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.ttl/3)
		r, err := s.l.kernel.KeepLock(ctx, &kernelv1.LockRef{FromFeature: s.l.feature, Name: s.name, Token: s.token})
		cancel()
		switch {
		case err == nil && r.GetHeld():
			last = time.Now()
		case err == nil, status.Code(err) == codes.PermissionDenied, status.Code(err) == codes.Unimplemented:
			close(s.lost)
			return
		case time.Since(last) >= s.ttl*2/3:
			close(s.lost)
			return
		}
	}
}

func (s *kernelLease) Unlock(ctx context.Context) error {
	var err error
	s.once.Do(func() {
		close(s.stop)
		<-s.done
		_, err = s.l.kernel.Unlock(ctx, &kernelv1.LockRef{FromFeature: s.l.feature, Name: s.name, Token: s.token})
	})
	return err
}
