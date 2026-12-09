// cmd/kernel/sql_limit_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gopcorn/kernel/adapters/sqlite"
	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// wide has a table of big text values and an operation that reads some of them.
type wide struct{}

func (wide) Name() string { return "wide" }
func (wide) Init(h sdk.Host) error {
	h.Schema(sdk.Schema{Migrations: fstest.MapFS{"0001_t.sql": {Data: []byte(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`)}}})
	// fill puts n rows of 1 MiB each.
	h.Handle(sdk.Op{Name: "fill", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		n, _ := strconv.Atoi(string(r.Body))
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			big := strings.Repeat("x", 1<<20)
			for i := 0; i < n; i++ {
				if _, err := tx.(sdk.SQL).Exec(ctx, `INSERT OR REPLACE INTO t (id, v) VALUES (?, ?)`, i, big); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return sdk.Response{Status: 200}
	}})
	// read reads all rows and says how many bytes it got.
	h.Handle(sdk.Op{Name: "read", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		total := 0
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			rows, err := tx.(sdk.SQL).Query(ctx, `SELECT v FROM t ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					return err
				}
				total += len(v)
			}
			return rows.Err()
		})
		if err != nil {
			return sdk.Fail(413, "too_large", err.Error())
		}
		return sdk.Response{Status: 200, Body: []byte(strconv.Itoa(total))}
	}})
	return nil
}

// A result of 6 MiB passes (the gRPC default of 4 MiB would refuse it). A
// result above 8 MiB is refused with a message that says to use LIMIT.
func TestWideQueryResults(t *testing.T) {
	dir, err := os.MkdirTemp("", "kw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	store, err := sqlite.New(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithStorage(store), kernel.WithTimeout(30*time.Second))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 2)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Log: quiet}, wide{})
	if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	call := func(op, body string) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{Feature: "wide", Op: op, Body: []byte(body)})
	}
	if r := call("fill", "6"); r.Status != 200 {
		t.Fatalf("fill: %d %s", r.Status, r.Body)
	}
	if r := call("read", ""); r.Status != 200 || string(r.Body) != strconv.Itoa(6<<20) {
		t.Fatalf("a 6 MiB result must pass: %d %.80s", r.Status, r.Body)
	}
	if r := call("fill", "10"); r.Status != 200 {
		t.Fatalf("fill: %d %s", r.Status, r.Body)
	}
	r := call("read", "")
	if r.Status != 413 || !strings.Contains(string(r.Body), "8 MiB") || !strings.Contains(string(r.Body), "LIMIT") {
		t.Fatalf("a 10 MiB result must be refused with a clear message: %d %.200s", r.Status, r.Body)
	}
}
