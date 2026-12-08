// cmd/kernel/remote_test.go

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/proto/kernelv1"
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
	// keyed has a built-in guard: the kernel runs it with its own secret.
	// custom has a guard written here: it runs in this process.
	echo := func(_ context.Context, r sdk.Request) sdk.Response {
		b, _ := json.Marshal(r.Headers)
		return ok(string(b))
	}
	h.Handle(sdk.Op{Name: "keyed", Access: sdk.Public, Headers: []string{"X-Event"},
		Guards: []sdk.Guard{sdk.StaticKey("X-Hook-Key", "REMOTE_TEST_HOOK_KEY")}, Handle: echo})
	// mixed has a StaticKey and a custom guard. The custom guard, in this
	// process, must never see the key (finding 2).
	h.Handle(sdk.Op{Name: "mixed", Access: sdk.Public, Headers: []string{"X-Event"},
		Guards: []sdk.Guard{
			sdk.StaticKey("X-Hook-Key", "REMOTE_TEST_HOOK_KEY"),
			sdk.HMACSHA256("X-Sig", "REMOTE_TEST_HOOK_KEY", sdk.HMACOptions{TimestampHeader: "X-Ts", Window: 1500 * time.Millisecond}),
			sdk.Custom(nil, func(_ context.Context, g sdk.GuardRequest) error {
				if g.Headers.Get("X-Hook-Key") != "" || g.Headers.Get("X-Sig") != "" {
					return errors.New("a custom guard saw a built-in guard's header")
				}
				return nil
			}),
		}, Handle: echo})
	h.Handle(sdk.Op{Name: "custom", Access: sdk.Public,
		Guards: []sdk.Guard{sdk.Custom([]string{"X-Token"}, func(_ context.Context, g sdk.GuardRequest) error {
			if g.Headers.Get("X-Token") != "open-sesame" || g.RemoteAddr == "" || string(g.Body) != "hi" {
				return errors.New("no")
			}
			return nil
		})}, Handle: echo})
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
	t.Setenv("REMOTE_TEST_HOOK_KEY", "remote-hook-key-0123456789") // read by the kernel only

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
	if err := k.Use(localRelay{}); err != nil { // an in-process feature that calls the remote one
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

	// Guards over HTTP: built-in in the kernel, custom in the features process.
	httpCall := func(op, body string, hdr map[string]string) (int, string) {
		r := httptest.NewRequest("POST", "/v1/remote/"+op, strings.NewReader(body))
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		k.Handler().ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, b := httpCall("keyed", "", map[string]string{"X-Hook-Key": "remote-hook-key-0123456789", "X-Event": "paid", "X-Other": "x"}); c != 200 || b != `{"X-Event":"paid"}` {
		t.Fatalf("keyed with the key: %d %s", c, b)
	}
	if c, b := httpCall("keyed", "", map[string]string{"X-Hook-Key": "wrong"}); c != 401 || !strings.Contains(b, "guard_failed") {
		t.Fatalf("keyed without the key: %d %s", c, b)
	}
	if c, b := httpCall("custom", "hi", map[string]string{"X-Token": "open-sesame"}); c != 200 || b != "null" {
		t.Fatalf("custom guard passing: %d %s", c, b)
	}
	if c, b := httpCall("custom", "hi", map[string]string{"X-Token": "nope"}); c != 401 || !strings.Contains(b, "guard_failed") {
		t.Fatalf("custom guard refusing: %d %s", c, b)
	}

	// Finding 2: built-in headers stay in the kernel. Finding 7: a 1.5s window
	// with a window that is not whole seconds still works over the socket.
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	m := hmac.New(sha256.New, []byte("remote-hook-key-0123456789"))
	m.Write([]byte(ts + "."))
	sig := hex.EncodeToString(m.Sum(nil))
	if c, b := httpCall("mixed", "", map[string]string{"X-Hook-Key": "remote-hook-key-0123456789", "X-Sig": sig, "X-Ts": ts, "X-Event": "paid"}); c != 200 || b != `{"X-Event":"paid"}` {
		t.Fatalf("mixed: %d %s", c, b)
	}
	// Finding 1: a call from an in-process feature to a remote one carries no
	// headers from the outer HTTP request.
	r := httptest.NewRequest("POST", "/v1/local/relay", nil)
	r.Header.Set("X-Event", "outer")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "null" {
		t.Fatalf("a call between features reached the remote op with headers: %d %s", w.Code, w.Body)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("client.Run: %v", err)
	}
}

// localRelay runs in the kernel's process. Its relay op lists X-Event and
// calls the remote feature's keyed op, which echoes the headers it got.
type localRelay struct{}

func (localRelay) Name() string { return "local" }
func (localRelay) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "relay", Access: sdk.Public, Headers: []string{"X-Event"},
		Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
			res, _ := h.Call(ctx, "remote", "keyed", "", nil)
			return res
		}})
	return nil
}

// Finding 7: the HMAC window crosses the socket in milliseconds.
func TestGuardWindowCrossesInMillis(t *testing.T) {
	g := guardsFrom([]*kernelv1.GuardSpec{{Kind: "hmac_sha256", Header: "X-Sig", Secret: "S", TimestampHeader: "X-Ts", Encoding: "hex", WindowMillis: 1500}})
	if g[0].Err() != nil || g[0].Spec().Window != 1500*time.Millisecond {
		t.Fatalf("window = %v, err = %v", g[0].Spec().Window, g[0].Err())
	}
}
