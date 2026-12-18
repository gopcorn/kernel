// cmd/kernel/locks_remote.go: locks for the exclusive runners of features processes.

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// A features process takes a lock through the kernel's own Locker (Postgres,
// Redis or in memory). The kernel holds the lease. The process keeps it alive with
// KeepLock; if the calls stop for the ttl (the process died), the kernel
// frees the lock so that another process can take over.

type heldLock struct {
	lease   sdk.Lease
	name    string
	feature string
	ttl     time.Duration
	stop    chan struct{}

	mu   sync.Mutex
	seen time.Time
}

type lockTable struct {
	mu   sync.Mutex
	held map[string]*heldLock // token -> lock
}

func (s *socketServer) lockTable() *lockTable {
	s.locksOnce.Do(func() { s.locks = &lockTable{held: map[string]*heldLock{}} })
	return s.locks
}

func (t *lockTable) remove(token string) *heldLock {
	t.mu.Lock()
	defer t.mu.Unlock()
	h := t.held[token]
	delete(t.held, token)
	return h
}

// TryLock takes the lock name for a feature of the caller's process.
func (s *socketServer) TryLock(ctx context.Context, in *kernelv1.TryLockRequest) (*kernelv1.TryLockReply, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(in.GetName(), "runner:"+in.GetFromFeature()+"/") {
		return nil, status.Errorf(codes.PermissionDenied, "a feature may lock only names that start with runner:%s/", in.GetFromFeature())
	}
	ttl := time.Duration(in.GetTtlNanos())
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	ttl = min(max(ttl, 300*time.Millisecond), 5*time.Minute)
	lease, ok, err := s.k.Locker().TryLock(ctx, in.GetName(), ttl)
	if err != nil {
		return nil, toStatus(err)
	}
	if !ok {
		return &kernelv1.TryLockReply{}, nil
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	h := &heldLock{lease: lease, name: in.GetName(), feature: in.GetFromFeature(), ttl: ttl, stop: make(chan struct{}), seen: time.Now()}
	t := s.lockTable()
	t.mu.Lock()
	t.held[token] = h
	t.mu.Unlock()
	go func() { // free the lock when the process stops asking for it
		tick := time.NewTicker(ttl / 3)
		defer tick.Stop()
		for {
			select {
			case <-h.stop:
				return
			case <-lease.Lost():
				t.remove(token)
				return
			case <-tick.C:
				h.mu.Lock()
				gone := time.Since(h.seen) > ttl
				h.mu.Unlock()
				if gone {
					if t.remove(token) != nil {
						uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						_ = lease.Unlock(uctx)
						cancel()
					}
					return
				}
			}
		}
	}()
	return &kernelv1.TryLockReply{Ok: true, Token: token}, nil
}

// KeepLock tells the kernel that the holder is alive. It answers whether the lock is still held.
func (s *socketServer) KeepLock(ctx context.Context, in *kernelv1.LockRef) (*kernelv1.KeepLockReply, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	t := s.lockTable()
	t.mu.Lock()
	h := t.held[in.GetToken()]
	t.mu.Unlock()
	if h == nil || h.name != in.GetName() || h.feature != in.GetFromFeature() {
		return &kernelv1.KeepLockReply{}, nil
	}
	select {
	case <-h.lease.Lost():
		t.remove(in.GetToken())
		return &kernelv1.KeepLockReply{}, nil
	default:
	}
	h.mu.Lock()
	h.seen = time.Now()
	h.mu.Unlock()
	return &kernelv1.KeepLockReply{Held: true}, nil
}

// Unlock gives the lock back.
func (s *socketServer) Unlock(ctx context.Context, in *kernelv1.LockRef) (*kernelv1.Empty, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	t := s.lockTable()
	t.mu.Lock()
	h := t.held[in.GetToken()]
	if h != nil && (h.name != in.GetName() || h.feature != in.GetFromFeature()) {
		h = nil // not the holder's lock
	}
	if h != nil {
		delete(t.held, in.GetToken())
	}
	t.mu.Unlock()
	if h != nil {
		close(h.stop)
		_ = h.lease.Unlock(ctx)
	}
	return &kernelv1.Empty{}, nil
}
