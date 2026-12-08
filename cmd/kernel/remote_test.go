// cmd/kernel/remote_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// remoteFeatureUnderTest uses Store, InTx, a key space and the bus, all through the socket.
type remoteFeatureUnderTest struct{}

func (remoteFeatureUnderTest) Name() string { return "remote" }

func (remoteFeatureUnderTest) Init(h sdk.Host) error {
	h.Keys(sdk.KeySpace{Name: "sess", TTL: time.Minute})
	h.Bus().Subscribe("things", func(ctx context.Context, e sdk.Event) error {
		return h.Store().Put(ctx, "seen:"+string(e.Payload), []byte("yes"))
	})
	op := func(name string, fn func(ctx context.Context, body string) sdk.Response) {
		h.Handle(sdk.Op{Name: name, Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			return fn(ctx, string(r.Body))
		}})
	}
	ok := func(s string) sdk.Response { return sdk.Response{Status: 200, Body: []byte(s)} }
	// scoped proves Requires and Caller.Scopes both cross the socket.
	h.Handle(sdk.Op{Name: "scoped", Access: sdk.User, Requires: []string{"remote:read"},
		Handle: func(_ context.Context, r sdk.Request) sdk.Response { return ok(r.Caller.Scopes.String()) }})
	op("put", func(ctx context.Context, b string) sdk.Response {
		if err := h.Store().Put(ctx, "k", []byte(b)); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return ok("")
	})
	op("get", func(ctx context.Context, b string) sdk.Response {
		v, err := h.Store().Get(ctx, b)
		if err == sdk.ErrNotFound {
			return sdk.Fail(404, "not_found", "no such key")
		}
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return ok(string(v))
	})
	op("tx-fail", func(ctx context.Context, b string) sdk.Response {
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			if err := tx.Put(ctx, "a", []byte("1")); err != nil {
				return err
			}
			if v, err := tx.Get(ctx, "a"); err != nil || string(v) != "1" {
				return sdk.Err(500, "internal", "no read-your-writes")
			}
			return sdk.Err(409, "conflict", "boom") // must roll back "a"
		})
		if err == nil {
			return ok("committed")
		}
		return ok("rolled back")
	})
	op("tx-ok", func(ctx context.Context, b string) sdk.Response {
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			if err := tx.Put(ctx, "x", []byte("1")); err != nil {
				return err
			}
			return tx.Put(ctx, "y", []byte("2"))
		})
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return ok("committed")
	})
	op("sess-set", func(ctx context.Context, b string) sdk.Response {
		if err := h.Key("sess").Set(ctx, "s1", []byte(b)); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return ok("")
	})
	op("sess-get", func(ctx context.Context, b string) sdk.Response {
		v, found, err := h.Key("sess").Get(ctx, "s1")
		if err != nil || !found {
			return sdk.Fail(404, "not_found", "miss")
		}
		return ok(string(v))
	})
	op("publish", func(ctx context.Context, b string) sdk.Response {
		if err := h.Bus().Publish(ctx, sdk.Event{Topic: "things", Payload: []byte(b)}); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return ok("")
	})
	return nil
}

func TestRemoteFeatureUsesStoreCacheAndBus(t *testing.T) {
	dir, err := os.MkdirTemp("", "kr") // short path: Unix socket paths are limited to ~100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	k := kernel.New(kernel.WithLogger(quiet))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 1)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Log: quiet}, remoteFeatureUnderTest{})
	}()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	call := func(op, body string) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{Feature: "remote", Op: op, Body: []byte(body)})
	}
	body := func(r sdk.Response) string { return string(r.Body) }

	if r := call("put", "hello"); r.Status != 200 {
		t.Fatalf("put: %d %s", r.Status, r.Body)
	}
	if r := call("get", "k"); r.Status != 200 || body(r) != "hello" {
		t.Fatalf("get: %d %s", r.Status, r.Body)
	}
	if r := call("get", "missing"); r.Status != 404 {
		t.Fatalf("a missing key must come back as sdk.ErrNotFound (404 here), got %d %s", r.Status, r.Body)
	}

	if r := call("tx-fail", ""); body(r) != "rolled back" {
		t.Fatalf("tx-fail: %s", r.Body)
	}
	if r := call("get", "a"); r.Status != 404 {
		t.Fatalf("a rolled-back write must not be visible: %d %s", r.Status, r.Body)
	}
	if r := call("tx-ok", ""); body(r) != "committed" {
		t.Fatalf("tx-ok: %d %s", r.Status, r.Body)
	}
	if r := call("get", "y"); body(r) != "2" {
		t.Fatalf("a committed write must be visible: %d %s", r.Status, r.Body)
	}

	if r := call("sess-set", "token"); r.Status != 200 {
		t.Fatalf("sess-set: %d %s", r.Status, r.Body)
	}
	if r := call("sess-get", ""); body(r) != "token" {
		t.Fatalf("sess-get: %d %s", r.Status, r.Body)
	}

	if r := call("publish", "p1"); r.Status != 200 {
		t.Fatalf("publish: %d %s", r.Status, r.Body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if r := call("get", "seen:p1"); r.Status == 200 && body(r) == "yes" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the event never reached the remote subscriber")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Requires came across in the hello, and the caller's scopes reach the handler.
	as := func(scopes sdk.ScopeSet) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{Feature: "remote", Op: "scoped",
			Caller: sdk.Caller{Kind: sdk.EndUser, Subject: "u1", Scopes: scopes}})
	}
	if r := as(sdk.Scopes("other:x")); r.Status != 403 {
		t.Fatalf("scoped without remote:read: %d %s", r.Status, r.Body)
	}
	if r := as(sdk.Scopes("remote:read", "other:x")); r.Status != 200 || body(r) != "other:x remote:read" {
		t.Fatalf("scoped with remote:read: %d %s", r.Status, r.Body)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("client.Run: %v", err)
	}
}
