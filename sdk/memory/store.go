// sdk/memory/store.go

package memory

import (
	"context"
	"sync"

	"github.com/gopcorn/kernel/sdk"
)

// Store is an in-memory sdk.Store. It is for tests and demos.
type Store struct {
	mu   sync.Mutex
	data map[string][]byte
}

func NewStore() *Store {
	return &Store{data: map[string][]byte{}}
}

func (s *Store) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrNotFound
	}
	return clone(v), nil
}

func (s *Store) Put(_ context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = clone(value)
	return nil
}

func (s *Store) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

// InTx runs fn against a staging area. The writes are merged into the real
// data only if fn returns nil.
func (s *Store) InTx(_ context.Context, fn func(sdk.Tx) error) error {
	tx := &stagedTx{store: s, staged: map[string]change{}}
	if err := fn(tx); err != nil {
		return err // staged is dropped: nothing was written
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range tx.staged {
		if c.deleted {
			delete(s.data, k)
		} else {
			s.data[k] = c.value
		}
	}
	return nil
}

type change struct {
	value   []byte
	deleted bool
}

type stagedTx struct {
	store  *Store
	staged map[string]change
}

func (t *stagedTx) Get(ctx context.Context, key string) ([]byte, error) {
	if c, ok := t.staged[key]; ok {
		if c.deleted {
			return nil, sdk.ErrNotFound
		}
		return clone(c.value), nil
	}
	return t.store.Get(ctx, key)
}

func (t *stagedTx) Put(_ context.Context, key string, value []byte) error {
	t.staged[key] = change{value: clone(value)}
	return nil
}

func (t *stagedTx) Delete(_ context.Context, key string) error {
	t.staged[key] = change{deleted: true}
	return nil
}

func clone(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
