// adapters/postgres/lock_integration_test.go

//go:build integration

package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
	"github.com/jackc/pgx/v5"
)

func TestLockerContract(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run the Postgres tests")
	}
	adaptertest.Locker(t, func(t *testing.T) (sdk.Locker, sdk.Locker) {
		var out [2]sdk.Locker
		for i := range out { // two pools: two kernel instances
			pool, err := Open(context.Background(), url, 5)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			out[i] = NewLocker(pool)
		}
		return out[0], out[1]
	})
}

// A lock is freed by the server when the holder's connection dies.
func TestLockerIsFreedWhenTheHolderGoesAway(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run the Postgres tests")
	}
	ctx := context.Background()
	// A process that holds the lock and dies: its session ends without an unlock.
	holder, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Open(ctx, url, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p2.Close)
	name := uniqueName("away")
	var got bool
	if err := holder.QueryRow(ctx, "select pg_try_advisory_lock($1)", lockKey(name)).Scan(&got); err != nil || !got {
		t.Fatalf("%v %v", got, err)
	}
	if _, ok, _ := NewLocker(p2).TryLock(ctx, name, time.Second); ok {
		t.Fatal("taken while held")
	}
	holder.Close(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ls, ok, _ := NewLocker(p2).TryLock(ctx, name, time.Second)
		if ok {
			ls.Unlock(ctx)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the lock was not freed")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A terminated connection makes the lease Lost.
func TestLockerReportsALostConnection(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run the Postgres tests")
	}
	ctx := context.Background()
	pool, err := Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	name := uniqueName("lost")
	ls, ok, err := NewLocker(pool).TryLock(ctx, name, time.Second)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `select pg_terminate_backend(pid) from pg_locks where locktype='advisory' and granted and pid <> pg_backend_pid()`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ls.Lost():
	case <-time.After(3 * time.Second):
		t.Fatal("not reported lost")
	}
	if err := ls.Unlock(ctx); err != nil {
		t.Fatal(err)
	}
}
