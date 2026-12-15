// cmd/kernel/callback_remote_test.go

package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

const remoteCallbackSecret = "a-remote-callback-secret-0123456789"

// payments is a feature in a features process, with a callback operation behind
// a signed URL guard. The kernel checks the URL; the process only sees calls that passed.
type payments struct{ runs *atomic.Int32 }

func (payments) Name() string { return "pay" }
func (p payments) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "result", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.SignedURL("REMOTE_CB_SECRET")},
		Handle: func(context.Context, sdk.Request) sdk.Response {
			p.runs.Add(1)
			return sdk.Response{Status: 204}
		}})
	return nil
}

func TestSignedURLGuardCrossesTheSocket(t *testing.T) {
	if g := guardsFrom([]*kernelv1.GuardSpec{{Kind: "signed_url", Secret: "S"}}); g[0].Err() != nil || g[0].Spec().Kind != "signed_url" {
		t.Fatalf("the spec of a signed URL guard: %+v %v", g[0].Spec(), g[0].Err())
	}
	t.Setenv("REMOTE_CB_SECRET", remoteCallbackSecret) // the kernel reads it; the features process never does

	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	var runs atomic.Int32
	stop := runProcess(t, kSock, filepath.Join(dir, "f.sock"), payments{&runs})
	defer stop()
	if err := awaitFeatures(context.Background(), k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	post := func(u string) (int, string) {
		w := httptest.NewRecorder()
		k.Handler().ServeHTTP(w, httptest.NewRequest("POST", u, strings.NewReader("{}")))
		return w.Code, w.Body.String()
	}
	u, err := sdk.SignCallbackURL([]byte(remoteCallbackSecret), "", "/v1/pay/result", "pay-1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if c, b := post(u); c != 204 {
		t.Fatalf("a valid URL: %d %s", c, b)
	}
	if c, b := post(u); c != 409 || !strings.Contains(b, "already_handled") {
		t.Fatalf("the same URL again: %d %s", c, b)
	}
	if c, _ := post("/v1/pay/result"); c != 401 {
		t.Fatalf("no signature: %d", c)
	}
	if runs.Load() != 1 {
		t.Fatalf("the features process ran the handler %d times; want 1", runs.Load())
	}
}
