// kernel/storage_test.go

package kernel

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/sdk"
)

// spyStorage records what the kernel asks of a Storage.
type spyStorage struct {
	memoryStorage
	prepared map[string]fs.FS
	begun    int
	commits  int
	rolled   int
}

type txKey struct{}

// InTransaction is a fake Transactor: it counts, and joins an outer one.
func (s *spyStorage) InTransaction(ctx context.Context, fn func(context.Context) sdk.Response) sdk.Response {
	if ctx.Value(txKey{}) != nil {
		return fn(ctx)
	}
	s.begun++
	committed := false
	defer func() {
		if !committed {
			s.rolled++
		}
	}()
	res := fn(context.WithValue(ctx, txKey{}, true))
	if res.Status < 400 {
		s.commits++
		committed = true
	}
	return res
}

func (s *spyStorage) Prepare(_ context.Context, feature string, m fs.FS) error {
	s.prepared[feature] = m
	return nil
}

type schemaFeature struct{ files fs.FS }

func (schemaFeature) Name() string { return "withsql" }
func (f schemaFeature) Init(h sdk.Host) error {
	h.Schema(sdk.Schema{Migrations: f.files})
	return nil
}

func TestStartPreparesEveryFeatureWithItsMigrations(t *testing.T) {
	spy := &spyStorage{memoryStorage: memoryStorage{}, prepared: map[string]fs.FS{}}
	k := New(WithLogger(quiet), WithStorage(spy))
	files := fstest.MapFS{"0001_init.sql": {Data: []byte("create table t();")}}
	if err := k.Use(schemaFeature{files}); err != nil {
		t.Fatal(err)
	}
	k.add("plain", sdk.Op{Name: "x", Access: sdk.Public, Handle: ok})
	k.setEnabled("plain", false) // a switched-off feature is prepared too
	if err := k.prepareStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if spy.prepared["withsql"] == nil {
		t.Fatalf("withsql was not given its migrations: %v", spy.prepared)
	}
	if _, ok := spy.prepared["plain"]; !ok {
		t.Fatal("a switched-off feature must be prepared too")
	}
}

func TestRequestRunsInOneTransactionAndRollsBackOnError(t *testing.T) {
	spy := &spyStorage{memoryStorage: memoryStorage{}, prepared: map[string]fs.FS{}}
	k := New(WithLogger(quiet), WithStorage(spy))
	k.add("inner", sdk.Op{Name: "run", Access: sdk.Internal, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(500, "boom", "inner failed")
	}})
	k.add("outer", sdk.Op{Name: "run", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		res, _ := newScopedHost(k, "outer", k.features["outer"]).Call(ctx, "inner", "run", "", nil)
		return res
	}})
	res := k.Dispatch(context.Background(), sdk.Request{Feature: "outer", Op: "run"})
	if res.Status != 500 {
		t.Fatalf("status = %d", res.Status)
	}
	if spy.begun != 1 || spy.commits != 0 || spy.rolled != 1 {
		t.Fatalf("begun=%d commits=%d rolled=%d: the nested call must join the outer transaction and roll it back", spy.begun, spy.commits, spy.rolled)
	}

	k.add("fine", sdk.Op{Name: "run", Access: sdk.Public, Handle: ok})
	k.Dispatch(context.Background(), sdk.Request{Feature: "fine", Op: "run"})
	if spy.commits != 1 {
		t.Fatalf("commits = %d, want 1", spy.commits)
	}
}

func TestPanicRollsBack(t *testing.T) {
	spy := &spyStorage{memoryStorage: memoryStorage{}, prepared: map[string]fs.FS{}}
	k := New(WithLogger(quiet), WithStorage(spy))
	k.add("p", sdk.Op{Name: "boom", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { panic("x") }})
	if res := k.Dispatch(context.Background(), sdk.Request{Feature: "p", Op: "boom"}); res.Status != 500 {
		t.Fatalf("status = %d", res.Status)
	}
	if spy.rolled != 1 || spy.commits != 0 {
		t.Fatalf("rolled=%d commits=%d", spy.rolled, spy.commits)
	}
}

func TestMemoryStorageRefusesSQLMigrations(t *testing.T) {
	k := New(WithLogger(quiet)) // the default storage is in memory
	files := fstest.MapFS{"0001_init.sql": {Data: []byte("create table t();")}}
	if err := k.Use(schemaFeature{files}); err != nil {
		t.Fatal(err)
	}
	err := k.prepareStorage(context.Background())
	if err == nil || !strings.Contains(err.Error(), "withsql") || !strings.Contains(err.Error(), "no SQL") {
		t.Fatalf("err = %v", err)
	}
}
