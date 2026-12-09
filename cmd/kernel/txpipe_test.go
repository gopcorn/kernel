// cmd/kernel/txpipe_test.go

package main

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

// flakyStorage is a memory storage whose transactions refuse a write to the key "bad".
type flakyStorage struct{ inner *memory.Store }

func (f flakyStorage) StoreFor(string) sdk.Store                  { return flakyStore{f.inner} }
func (flakyStorage) Prepare(context.Context, string, fs.FS) error { return nil }

type flakyStore struct{ *memory.Store }

func (s flakyStore) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	return s.Store.InTx(ctx, func(tx sdk.Tx) error { return fn(flakyTx{tx}) })
}

type flakyTx struct{ sdk.Tx }

func (t flakyTx) Put(ctx context.Context, key string, v []byte) error {
	if key == "bad" {
		return errors.New("the storage refused this write")
	}
	return t.Tx.Put(ctx, key, v)
}

type txFeature struct{}

func (txFeature) Name() string { return "tx" }
func (txFeature) Init(h sdk.Host) error {
	// ignore: the handler does not look at the error of the failing write.
	h.Handle(sdk.Op{Name: "ignore", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			_ = tx.Put(ctx, "a", []byte("1"))
			_ = tx.Put(ctx, "bad", []byte("1"))
			_ = tx.Put(ctx, "c", []byte("1"))
			return nil
		})
		if err == nil {
			return sdk.Response{Status: 200}
		}
		return sdk.Fail(500, "commit_failed", err.Error())
	}})
	// read: the failing write is followed by a read, which must report it.
	h.Handle(sdk.Op{Name: "read", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
		var got string
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			_ = tx.Put(ctx, "bad", []byte("1"))
			_, err := tx.Get(ctx, "a")
			if err != nil && !errors.Is(err, sdk.ErrNotFound) {
				got = err.Error()
			}
			return err
		})
		if err == nil || errors.Is(err, sdk.ErrNotFound) {
			return sdk.Response{Status: 200, Body: []byte(got)}
		}
		return sdk.Fail(500, "read_failed", err.Error())
	}})
	h.Handle(sdk.Op{Name: "get", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		v, err := h.Store().Get(ctx, string(r.Body))
		if err != nil {
			return sdk.Fail(404, "not_found", err.Error())
		}
		return sdk.Response{Status: 200, Body: v}
	}})
	return nil
}

// A write that goes without waiting may fail. The transaction then cannot
// commit, whether the handler saw the error or not, and nothing of it stays.
func TestFailedWriteInAPipelinedTransactionStopsTheCommit(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()), kernel.WithStorage(flakyStorage{memory.NewStore()}))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 2)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	stop := runProcess(t, kSock, filepath.Join(dir, "f.sock"), txFeature{})
	defer stop()
	ctx := context.Background()
	if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	call := func(op, body string) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{Feature: "tx", Op: op, Body: []byte(body)})
	}
	if r := call("ignore", ""); r.Status != 500 {
		t.Fatalf("the commit must fail after a failed write, got %d %s", r.Status, r.Body)
	}
	for _, key := range []string{"a", "c"} {
		if r := call("get", key); r.Status != 404 {
			t.Fatalf("nothing of the failed transaction may stay: %q is there (%d)", key, r.Status)
		}
	}
	// The read after the failed write reports the failure.
	if r := call("read", ""); r.Status != 500 {
		t.Fatalf("the read after a failed write must fail, got %d %s", r.Status, r.Body)
	}
}
