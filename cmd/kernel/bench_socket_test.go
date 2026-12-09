// cmd/kernel/bench_socket_test.go

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// speedFeature has the operations that the speed budget measures.
//
//	run    does nothing
//	put    one store write
//	chain  calls "other.run"
//	tx1    InTx with one write
//	tx3    InTx with two reads and a write
//	tx10   InTx with nine reads and a write
type speedFeature struct{ name string }

func (f speedFeature) Name() string { return f.name }
func (f speedFeature) Init(h sdk.Host) error {
	ok := sdk.Response{Status: 200, Body: []byte(`{}`)}
	handle := func(name string, fn func(ctx context.Context) error) {
		h.Handle(sdk.Op{Name: name, Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
			if err := fn(ctx); err != nil {
				return sdk.Fail(500, "internal", err.Error())
			}
			return ok
		}})
	}
	handle("run", func(context.Context) error { return nil })
	handle("put", func(ctx context.Context) error { return h.Store().Put(ctx, "k", []byte("v")) })
	handle("chain", func(ctx context.Context) error {
		res, err := h.Call(ctx, "other", "run", "", nil)
		if err == nil && res.Status != 200 {
			err = fmt.Errorf("status %d", res.Status)
		}
		return err
	})
	tx := func(reads int) func(context.Context) error {
		return func(ctx context.Context) error {
			return h.Store().InTx(ctx, func(t sdk.Tx) error {
				for i := 0; i < reads; i++ {
					if _, err := t.Get(ctx, fmt.Sprintf("r%d", i)); err != nil && err != sdk.ErrNotFound {
						return err
					}
				}
				return t.Put(ctx, "w", []byte("v"))
			})
		}
	}
	handle("tx1", tx(0))
	handle("tx3", tx(2))
	handle("tx10", tx(9))
	return nil
}

func benchOps(b *testing.B, k *kernel.Kernel) {
	h := k.Handler()
	for _, op := range []string{"run", "put", "chain", "tx1", "tx3", "tx10"} {
		path := "/v1/echo/" + op
		b.Run(op, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader("")))
					if w.Code != 200 {
						b.Fatal(w.Code, w.Body.String())
					}
				}
			})
		})
	}
}

// BenchmarkKernelProcess: the features run inside the kernel process.
func BenchmarkKernelProcess(b *testing.B) {
	k := kernel.New(kernel.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err := k.Use(speedFeature{"echo"}); err != nil {
		b.Fatal(err)
	}
	if err := k.Use(speedFeature{"other"}); err != nil {
		b.Fatal(err)
	}
	if err := k.Start(); err != nil {
		b.Fatal(err)
	}
	benchOps(b, k)
}

// BenchmarkFeaturesProcess: the same features run in a features process, and
// the kernel reaches them over the socket.
func BenchmarkFeaturesProcess(b *testing.B) {
	dir, err := os.MkdirTemp("", "kb")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(dir)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	k := kernel.New(kernel.WithLogger(quiet))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	ks, fs := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	gs, err := listenSocket(ks, s, quiet)
	if err != nil {
		b.Fatal(err)
	}
	defer gs.GracefulStop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Run(ctx, client.Config{KernelSocket: ks, OwnSocket: fs, Log: quiet}, speedFeature{"echo"}, speedFeature{"other"})
	if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil {
		b.Fatal(err)
	}
	if err := k.Start(); err != nil {
		b.Fatal(err)
	}
	benchOps(b, k)
}
