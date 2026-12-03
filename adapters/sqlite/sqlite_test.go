// adapters/sqlite/sqlite_test.go

package sqlite

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func contract(t *testing.T, dir string) {
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	adaptertest.Store(t, func(t *testing.T, feature string) sdk.Store {
		if err := s.Prepare(context.Background(), feature, nil); err != nil {
			t.Fatal(err)
		}
		return s.StoreFor(feature)
	})
}

// SQLite must pass the same contract as Postgres and MariaDB, on disk and in memory.
func TestStoreContractOnDisk(t *testing.T)   { contract(t, t.TempDir()) }
func TestStoreContractInMemory(t *testing.T) { contract(t, "") }

func TestDataSurvivesReopening(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s1, _ := New(dir)
	if err := s1.Prepare(ctx, "notes", nil); err != nil {
		t.Fatal(err)
	}
	if err := s1.StoreFor("notes").Put(ctx, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	s1.Close()

	s2, _ := New(dir)
	defer s2.Close()
	got, err := s2.StoreFor("notes").Get(ctx, "k")
	if err != nil || string(got) != "v" {
		t.Fatalf("after reopening: %q %v", got, err)
	}
}

func TestMigrationsRunOnceAndRefuseEdits(t *testing.T) {
	s, _ := New(t.TempDir())
	defer s.Close()
	ctx := context.Background()
	files := fstest.MapFS{"0001_init.sql": {Data: []byte(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT);`)}}
	for i := 0; i < 2; i++ { // the second run must change nothing
		if err := s.Prepare(ctx, "notes", files); err != nil {
			t.Fatal(err)
		}
	}
	err := s.StoreFor("notes").InTx(ctx, func(tx sdk.Tx) error {
		db := tx.(sdk.SQL)
		if _, err := db.Exec(ctx, `INSERT INTO notes (id, body) VALUES (?, ?)`, 1, "hi"); err != nil {
			return err
		}
		var body string
		return db.QueryRow(ctx, `SELECT body FROM notes WHERE id = ?`, 1).Scan(&body)
	})
	if err != nil {
		t.Fatal(err)
	}
	files["0001_init.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE notes (id INTEGER);`)}
	if err := s.Prepare(ctx, "notes", files); err == nil {
		t.Fatal("an edited migration must be refused")
	}
}

func TestAFailedMigrationLeavesNothingBehind(t *testing.T) {
	s, _ := New(t.TempDir())
	defer s.Close()
	ctx := context.Background()
	bad := fstest.MapFS{"0001_bad.sql": {Data: []byte(`CREATE TABLE half (id INTEGER); INSERT INTO nope VALUES (1);`)}}
	if err := s.Prepare(ctx, "oops", bad); err == nil {
		t.Fatal("want an error")
	}
	// the half-made table must be gone, so a corrected file can run
	good := fstest.MapFS{"0001_bad.sql": {Data: []byte(`CREATE TABLE half (id INTEGER);`)}}
	if err := s.Prepare(ctx, "oops", good); err != nil {
		t.Fatalf("a failed migration left its table behind: %v", err)
	}
}

func TestFeaturesCannotReachEachOthersTables(t *testing.T) {
	s, _ := New(t.TempDir())
	defer s.Close()
	ctx := context.Background()
	mine := fstest.MapFS{"0001.sql": {Data: []byte(`CREATE TABLE secret (v TEXT)`)}}
	if err := s.Prepare(ctx, "mine", mine); err != nil {
		t.Fatal(err)
	}
	if err := s.Prepare(ctx, "theirs", nil); err != nil {
		t.Fatal(err)
	}
	err := s.StoreFor("theirs").InTx(ctx, func(tx sdk.Tx) error {
		var n int
		return tx.(sdk.SQL).QueryRow(ctx, `SELECT count(*) FROM secret`).Scan(&n)
	})
	if err == nil {
		t.Fatal("feature theirs read feature mine's table")
	}
}

func TestBadFeatureNameIsRefused(t *testing.T) {
	s, _ := New(t.TempDir())
	defer s.Close()
	for _, name := range []string{"", "../etc/passwd", "A", "a b", "a;drop"} {
		if err := s.Prepare(context.Background(), name, nil); err == nil {
			t.Errorf("%q should be refused (it becomes a file name)", name)
		}
	}
}

func TestConcurrentWritersDoNotCollide(t *testing.T) {
	s, _ := New(t.TempDir())
	defer s.Close()
	ctx := context.Background()
	if err := s.Prepare(ctx, "c", nil); err != nil {
		t.Fatal(err)
	}
	st := s.StoreFor("c")
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- st.InTx(ctx, func(tx sdk.Tx) error {
				v, err := tx.Get(ctx, "n")
				if err != nil && !errors.Is(err, sdk.ErrNotFound) {
					return err
				}
				return tx.Put(ctx, "n", append(v, 'x'))
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := st.Get(ctx, "n"); len(v) != 50 {
		t.Fatalf("read-modify-write lost updates: %d of 50", len(v))
	}
}
