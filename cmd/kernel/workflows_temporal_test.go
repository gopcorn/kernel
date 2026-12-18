//go:build integration

package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/adapters/temporal"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// payFlow is the worked example: an event starts it, the M-Pesa style callback
// confirms it with a signal, and a missing confirmation releases the hold.
type payFlow struct{}

func (payFlow) Name() string { return "pay" }
func (payFlow) Init(h sdk.Host) error {
	h.Workflow(sdk.Workflow{
		Name: "pay.collect",
		Triggers: []sdk.Trigger{
			{Topic: "deposit.requested", IDFrom: "order_id"},
			{Topic: "deposit.confirmed", IDFrom: "order_id", Signal: "confirmed"},
		},
		Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
			if _, err := w.Call("books", "book", in); err != nil {
				return nil, err
			}
			if _, ok := w.WaitSignal("confirmed", time.Minute); !ok {
				return nil, sdk.Err(408, "timeout", "not confirmed")
			}
			return w.Call("books", "book", []byte("capture"))
		},
	})
	return nil
}

// TestKernelRunsWorkflowsOnTemporal is the whole path on a real server: event
// -> trigger -> workflow -> step through Dispatch -> signal from an event ->
// admin API.
func TestKernelRunsWorkflowsOnTemporal(t *testing.T) {
	addr := os.Getenv("TEMPORAL_TEST_ADDRESS")
	if addr == "" {
		t.Skip("set TEMPORAL_TEST_ADDRESS to run this test")
	}
	engine := temporal.New(temporal.Config{Address: addr, TaskQueue: fmt.Sprintf("k-%d", time.Now().UnixNano())}, quietLog())
	k := kernel.New(kernel.WithLogger(quietLog()), kernel.WithWorkflows(engine), kernel.WithMetrics(engine),
		kernel.WithAdminTokens(kernel.AdminToken{Name: "a", Token: "s3cret", Scopes: []string{"*"}}))
	books := bookKeeper{booked: make(chan sdk.Request, 8)}
	if err := k.Use(books); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(payFlow{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Drain(); _ = k.StopRunners(context.Background()) })

	admin := func(method, path string) (int, string) {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if code, _ := admin("GET", "/readyz"); code == 200 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the kernel never became ready: the worker did not connect")
		}
	}

	ctx := context.Background()
	if r := k.Dispatch(ctx, sdk.Request{Feature: "books", Op: "emit", Body: []byte(`{"order_id":"ord-1"}`)}); r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	select {
	case r := <-books.booked:
		if r.Caller.Feature != "pay" || !strings.HasPrefix(r.Key, "wf:ord-1:") {
			t.Fatalf("%+v", r)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the first step never ran")
	}
	if code, body := admin("GET", "/admin/workflows/ord-1"); code != 200 || !strings.Contains(body, `"status":"running"`) {
		t.Fatalf("%d %s", code, body)
	}
	// The confirmation arrives as an event and becomes a signal.
	k.Dispatch(ctx, sdk.Request{Feature: "books", Op: "emit-confirmed", Body: []byte(`{"order_id":"ord-1"}`)})
	select {
	case <-books.booked:
	case <-time.After(20 * time.Second):
		t.Fatal("the second step never ran after the signal")
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, body := admin("GET", "/admin/workflows/ord-1"); strings.Contains(body, `"status":"completed"`) {
			break
		}
		if time.Now().After(end) {
			code, body := admin("GET", "/admin/workflows/ord-1")
			t.Fatalf("not completed: %d %s", code, body)
		}
	}
	if _, body := admin("GET", "/metrics"); !strings.Contains(body, "temporal_") || !strings.Contains(body, "kernel_runner_state{feature=\"workflows\"") {
		t.Fatalf("temporal and runner metrics must be in /metrics")
	}
	if code, body := admin("GET", "/admin/workflows"); code != 200 || !strings.Contains(body, "ord-1") {
		t.Fatalf("%d %s", code, body)
	}
}
