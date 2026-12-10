// cmd/kernel/sql_remote_test.go

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gopcorn/kernel/adapters/sqlite"
	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// notes is a feature with its own SQL table. It runs in a features process and
// offers a typed service to the feature "digest" in the same process.
type notes struct{}

type Counter interface {
	Count(ctx context.Context) (int, error)
}

func (notes) Name() string { return "notes" }

func (n notes) Provide(h sdk.Host) error {
	sdk.Provide[Counter](h, notesCounter{h}, func(get func() Counter, gate sdk.Gate) Counter {
		return gatedCounter{get, gate}
	})
	return nil
}

type gatedCounter struct {
	get  func() Counter
	gate sdk.Gate
}

func (g gatedCounter) Count(ctx context.Context) (int, error) {
	if err := g.gate(); err != nil {
		return 0, err
	}
	return g.get().Count(ctx)
}

type notesCounter struct{ h sdk.Host }

func (c notesCounter) Count(ctx context.Context) (int, error) {
	var n int
	err := c.h.Store().InTx(ctx, func(tx sdk.Tx) error {
		return tx.(sdk.SQL).QueryRow(ctx, `SELECT count(*) FROM notes`).Scan(&n)
	})
	return n, err
}

func (notes) Init(h sdk.Host) error {
	h.Schema(sdk.Schema{Migrations: fstest.MapFS{"0001_notes.sql": {Data: []byte(
		`CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT NOT NULL, stars INTEGER, body TEXT, at TIMESTAMP)`)}}})
	h.Handle(sdk.Op{Name: "run", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		var out string
		err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
			db, ok := tx.(sdk.SQL)
			if !ok {
				return errors.New("no sql")
			}
			at := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
			n, err := db.Exec(ctx, `INSERT INTO notes (title, stars, body, at) VALUES (?, ?, ?, ?), (?, ?, NULL, ?)`,
				"first", 5, "hello", at, "second", 3, at)
			if err != nil || n != 2 {
				return errors.New("exec: " + err.Error())
			}
			rows, err := db.Query(ctx, `SELECT id, title, stars, body, at FROM notes ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id, stars int
				var title string
				var body *string
				var when time.Time
				if err := rows.Scan(&id, &title, &stars, &body, &when); err != nil {
					return err
				}
				if body == nil {
					out += title + ":nil;"
				} else {
					out += title + ":" + *body + ";"
				}
				if !when.Equal(at) {
					return errors.New("time changed: " + when.String())
				}
			}
			var title string
			if err := db.QueryRow(ctx, `SELECT title FROM notes WHERE id = ?`, 99).Scan(&title); !errors.Is(err, sdk.ErrNotFound) {
				return errors.New("a missing row must be sdk.ErrNotFound, got " + errString(err))
			}
			return rows.Err()
		})
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return sdk.Response{Status: 200, Body: []byte(out)}
	}})
	return nil
}

func errString(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

type digest struct{ c Counter }

func (digest) Name() string { return "digest" }
func (d *digest) Init(h sdk.Host) error {
	d.c = sdk.Require[Counter](h)
	h.Handle(sdk.Op{Name: "count", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
		n, err := d.c.Count(ctx)
		if err != nil {
			var e *sdk.Error
			if errors.As(err, &e) {
				return sdk.Fail(e.Status, e.Code, e.Message)
			}
			return sdk.Fail(500, "internal", err.Error())
		}
		return sdk.Response{Status: 200, Body: []byte(time.Duration(n).String())}
	}})
	return nil
}

func TestRemoteFeatureUsesSQLAndTypedCalls(t *testing.T) {
	dir, err := os.MkdirTemp("", "kr")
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
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithStorage(store), kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: "change-me-please-0123", Scopes: []string{"*"}}))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 2)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Log: quiet}, &digest{}, notes{})
	}()
	if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil { // 0: the process says it has two
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	call := func(feature, op string) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{Feature: feature, Op: op})
	}

	if r := call("notes", "run"); r.Status != 200 || string(r.Body) != "first:hello;second:nil;" {
		t.Fatalf("sql over the socket: %d %s", r.Status, r.Body)
	}
	// Typed call between two features of the features process: 2 rows, shown as "2ns".
	if r := call("digest", "count"); r.Status != 200 || string(r.Body) != "2ns" {
		t.Fatalf("typed call: %d %s", r.Status, r.Body)
	}
	// The gate asks the kernel: with notes switched off, the typed call fails.
	off := httptest.NewRequest("PUT", "/admin/features/notes", strings.NewReader(`{"enabled": false}`))
	off.Header.Set("Authorization", "Bearer change-me-please-0123")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, off)
	if w.Code != 200 {
		t.Fatalf("switch off: %d %s", w.Code, w.Body)
	}
	time.Sleep(1100 * time.Millisecond) // the answer "on" is kept for one second
	if r := call("digest", "count"); r.Status != 503 {
		t.Fatalf("typed call to a switched-off feature: %d %s", r.Status, r.Body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("client.Run: %v", err)
	}
}
