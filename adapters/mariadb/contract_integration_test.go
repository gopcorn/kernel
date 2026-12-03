// adapters/mariadb/contract_integration_test.go

//go:build integration

package mariadb

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func testStorage(t *testing.T) *Storage {
	t.Helper()
	dsn := os.Getenv("TEST_MARIADB_DSN") // e.g. root:pw@tcp(127.0.0.1:3306)/
	if dsn == "" {
		t.Skip("set TEST_MARIADB_DSN to run the MariaDB tests")
	}
	db, err := Open(context.Background(), dsn, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func TestStoreContract(t *testing.T) {
	s := testStorage(t)
	adaptertest.Store(t, func(t *testing.T, feature string) sdk.Store {
		if err := s.Prepare(context.Background(), feature, nil); err != nil {
			t.Fatal(err)
		}
		return s.StoreFor(feature)
	})
}

func TestMigrationsRunOnceAndRefuseEdits(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	feature := "mig" + sdkSuffix()
	files := fstest.MapFS{"0001_init.sql": {Data: []byte("CREATE TABLE notes (id INT PRIMARY KEY, body TEXT);")}}
	if err := s.Prepare(ctx, feature, files); err != nil {
		t.Fatal(err)
	}
	if err := s.Prepare(ctx, feature, files); err != nil { // second run: nothing to do
		t.Fatal(err)
	}
	// the feature's own table is reachable through sdk.SQL, unqualified
	err := s.StoreFor(feature).InTx(ctx, func(tx sdk.Tx) error {
		db := tx.(sdk.SQL)
		if _, err := db.Exec(ctx, "INSERT INTO notes (id, body) VALUES (?, ?)", 1, "hi"); err != nil {
			return err
		}
		var body string
		return db.QueryRow(ctx, "SELECT body FROM notes WHERE id = ?", 1).Scan(&body)
	})
	if err != nil {
		t.Fatal(err)
	}
	files["0001_init.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE notes (id INT);")}
	if err := s.Prepare(ctx, feature, files); err == nil {
		t.Fatal("an edited migration must be refused")
	}
}

func TestRequestTransactionRollsBack(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	feature := "req" + sdkSuffix()
	if err := s.Prepare(ctx, feature, nil); err != nil {
		t.Fatal(err)
	}
	res := s.InTransaction(ctx, func(ctx context.Context) sdk.Response {
		if err := s.StoreFor(feature).Put(ctx, "k", []byte("v")); err != nil {
			t.Error(err)
		}
		return sdk.Fail(409, "conflict", "no")
	})
	if res.Status != 409 {
		t.Fatalf("status %d", res.Status)
	}
	if _, err := s.StoreFor(feature).Get(ctx, "k"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("a failed request must roll back its writes: %v", err)
	}
}

func TestFlagsPersist(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	f := NewFlags(s)
	if err := f.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	name := "flag" + sdkSuffix()
	for _, on := range []bool{false, true, false} { // upsert
		if err := f.Save(ctx, name, on); err != nil {
			t.Fatal(err)
		}
	}
	got, err := NewFlags(s).Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if on, ok := got[name]; !ok || on {
		t.Fatalf("flag %s = %v, present %v", name, on, ok)
	}
}

func TestSettingsPersist(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	f := NewFlags(s)
	if err := f.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	key := "rollout/feat" + sdkSuffix()
	for _, v := range []string{"30", "40"} { // second is an upsert
		if err := f.SaveSetting(ctx, key, v); err != nil {
			t.Fatal(err)
		}
	}
	got, err := NewFlags(s).LoadSettings(ctx)
	if err != nil || got[key] != "40" {
		t.Fatalf("%v %v", got[key], err)
	}
	if err := f.SaveSetting(ctx, key, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.LoadSettings(ctx); got[key] != "" {
		t.Fatal("the setting was not removed")
	}
}
