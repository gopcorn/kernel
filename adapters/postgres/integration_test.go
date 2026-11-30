// adapters/postgres/integration_test.go

//go:build integration

package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/sdk"
)

func testStorage(t *testing.T) *Storage {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run the Postgres tests")
	}
	pool, err := Open(context.Background(), url, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool)
}

// uniqueName gives each test its own feature name, so tests never meet.
func uniqueName(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func files(sql string) fstest.MapFS {
	return fstest.MapFS{"0001_init.sql": {Data: []byte(sql)}}
}

func TestMigrationRunsOnceAndAnEditStopsTheKernel(t *testing.T) {
	s, ctx, name := testStorage(t), context.Background(), uniqueName("mig")
	if err := s.Prepare(ctx, name, files(`CREATE TABLE t (id int)`)); err != nil {
		t.Fatal(err)
	}
	// The same file again: nothing happens (a second CREATE TABLE would fail).
	if err := s.Prepare(ctx, name, files(`CREATE TABLE t (id int)`)); err != nil {
		t.Fatalf("second start: %v", err)
	}
	// An edited file is refused.
	err := s.Prepare(ctx, name, files(`CREATE TABLE t (id bigint)`))
	if err == nil || !strings.Contains(err.Error(), "was changed") {
		t.Fatalf("err = %v, want a 'was changed' error", err)
	}
}

func TestAFailedMigrationLeavesNothingBehind(t *testing.T) {
	s, ctx, name := testStorage(t), context.Background(), uniqueName("bad")
	if err := s.Prepare(ctx, name, files(`CREATE TABLE half (id int); SELECT 1/0;`)); err == nil {
		t.Fatal("want an error")
	}
	var n int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM kernel.migrations WHERE feature = $1`, name).Scan(&n)
	if n != 0 {
		t.Fatalf("a failed file was recorded (%d rows)", n)
	}
}

func TestTwoKernelsStartingTogetherApplyEachFileOnce(t *testing.T) {
	a, b, ctx, name := testStorage(t), testStorage(t), context.Background(), uniqueName("race")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Storage{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Prepare(ctx, name, files(`CREATE TABLE t (id int)`))
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("errors: %v %v", errs[0], errs[1])
	}
}

func TestOneFeatureCannotReadAnothers(t *testing.T) {
	s, ctx := testStorage(t), context.Background()
	mine, theirs := uniqueName("mine"), uniqueName("theirs")
	for _, n := range []string{mine, theirs} {
		if err := s.Prepare(ctx, n, files(`CREATE TABLE secret (v text)`)); err != nil {
			t.Fatal(err)
		}
	}
	err := s.StoreFor(mine).InTx(ctx, func(tx sdk.Tx) error {
		db := tx.(sdk.SQL)
		var n int
		// Its own table works...
		if err := db.QueryRow(ctx, `SELECT count(*) FROM secret`).Scan(&n); err != nil {
			return err
		}
		// ...the other feature's does not.
		return db.QueryRow(ctx, `SELECT count(*) FROM `+theirs+`.secret`).Scan(&n)
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v, want permission denied", err)
	}
}

func TestStoreKeyValueRoundTrip(t *testing.T) {
	s, ctx, name := testStorage(t), context.Background(), uniqueName("kv")
	if err := s.Prepare(ctx, name, nil); err != nil {
		t.Fatal(err)
	}
	st := s.StoreFor(name)
	if _, err := st.Get(ctx, "k"); err != sdk.ErrNotFound {
		t.Fatalf("missing key: err = %v, want ErrNotFound", err)
	}
	_ = st.Put(ctx, "k", []byte("v1"))
	_ = st.Put(ctx, "k", []byte("v2"))
	if v, err := st.Get(ctx, "k"); err != nil || string(v) != "v2" {
		t.Fatalf("Get = %q, %v", v, err)
	}
}
