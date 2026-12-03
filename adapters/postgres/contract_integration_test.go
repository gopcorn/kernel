// adapters/postgres/contract_integration_test.go

//go:build integration

package postgres

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func TestStoreContract(t *testing.T) {
	s := testStorage(t)
	adaptertest.Store(t, func(t *testing.T, feature string) sdk.Store {
		if err := s.Prepare(context.Background(), feature, nil); err != nil {
			t.Fatal(err)
		}
		return s.StoreFor(feature)
	})
}

func TestBusContract(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	if err := s.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	adaptertest.Bus(t, func(t *testing.T) (sdk.Bus, func()) {
		o := NewOutbox(s, slog.New(slog.NewTextHandler(io.Discard, nil)))
		// Run the relay the way the kernel binary does: it delivers new rows and
		// retries rows whose handler failed, every round.
		rctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { o.Run(rctx, 20*time.Millisecond); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
		return o, func() {}
	})
}
