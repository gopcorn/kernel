// adapters/mariadb/isolation_integration_test.go

//go:build integration

package mariadb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/sdk"
)

func isolatedStorage(t *testing.T) *Storage {
	t.Helper()
	dsn := os.Getenv("TEST_MARIADB_DSN")
	if dsn == "" {
		t.Skip("set TEST_MARIADB_DSN to run the MariaDB tests")
	}
	db, err := Open(context.Background(), dsn, 5)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db)
	if err := s.IsolateSQL(dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); db.Close() })
	return s
}

func prep(t *testing.T, s *Storage, feature, table string) sdk.Store {
	t.Helper()
	m := fstest.MapFS{"0001_t.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS " + table + " (id INT PRIMARY KEY, v VARCHAR(20))")}}
	if err := s.Prepare(context.Background(), feature, m); err != nil {
		t.Fatal(err)
	}
	return s.StoreFor(feature)
}

// A feature cannot read, change or list the tables of another feature, and
// its own tables work.
func TestFeatureSQLCannotReachAnotherFeature(t *testing.T) {
	s := isolatedStorage(t)
	suf := sdkSuffix()
	a, b := "isoa_"+suf, "isob_"+suf
	sa, sb := prep(t, s, a, "notes"), prep(t, s, b, "secrets")
	ctx := context.Background()
	if err := sb.InTx(ctx, func(tx sdk.Tx) error {
		_, err := tx.(sdk.SQL).Exec(ctx, "INSERT INTO secrets (id, v) VALUES (1, 'b-secret')")
		return err
	}); err != nil {
		t.Fatalf("feature b writes its own table: %v", err)
	}
	err := sa.InTx(ctx, func(tx sdk.Tx) error {
		db := tx.(sdk.SQL)
		if _, err := db.Exec(ctx, "INSERT INTO notes (id, v) VALUES (1, 'mine')"); err != nil {
			return err
		}
		var v string
		if err := db.QueryRow(ctx, "SELECT v FROM notes WHERE id = 1").Scan(&v); err != nil || v != "mine" {
			return errors.New("own table: " + v)
		}
		// Every way to reach feature b must fail.
		for _, q := range []string{
			"SELECT * FROM `kernel_" + b + "`.secrets",
			"UPDATE `kernel_" + b + "`.secrets SET v = 'x'",
			"DELETE FROM `kernel_" + b + "`.kv",
			"USE `kernel_" + b + "`",
			"SELECT * FROM kernel_system.feature_users",
			"CREATE USER 'evil'@'%' IDENTIFIED BY 'x'",
			"DROP DATABASE `kernel_" + b + "`",
		} {
			if rows, err := db.Query(ctx, q); err == nil {
				rows.Close()
				return errors.New("this statement worked, and must not: " + q)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Feature b still has its data.
	if err := sb.InTx(ctx, func(tx sdk.Tx) error {
		var v string
		if err := tx.(sdk.SQL).QueryRow(ctx, "SELECT v FROM secrets WHERE id = 1").Scan(&v); err != nil || v != "b-secret" {
			return errors.New("b's data changed: " + v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The SQL of a call rolls back when the call returns an error, and commits when it does not.
func TestIsolatedSQLFollowsTheCall(t *testing.T) {
	s := isolatedStorage(t)
	f := "isoc_" + sdkSuffix()
	st := prep(t, s, f, "t")
	ctx := context.Background()
	boom := errors.New("boom")
	err := st.InTx(ctx, func(tx sdk.Tx) error {
		if _, err := tx.(sdk.SQL).Exec(ctx, "INSERT INTO t (id, v) VALUES (1, 'x')"); err != nil {
			return err
		}
		if err := tx.Put(ctx, "k", []byte("v")); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	count := func() int {
		var n int
		if err := st.InTx(ctx, func(tx sdk.Tx) error {
			return tx.(sdk.SQL).QueryRow(ctx, "SELECT count(*) FROM t").Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("SQL of a failed call stayed: %d rows", n)
	}
	if _, err := st.Get(ctx, "k"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("key-value change of a failed call stayed: %v", err)
	}
	if err := st.InTx(ctx, func(tx sdk.Tx) error {
		_, err := tx.(sdk.SQL).Exec(ctx, "INSERT INTO t (id, v) VALUES (2, 'y')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("SQL of a good call: %d rows", n)
	}
	// A query with no row is sdk.ErrNotFound, as before.
	err = st.InTx(ctx, func(tx sdk.Tx) error {
		var v string
		return tx.(sdk.SQL).QueryRow(ctx, "SELECT v FROM t WHERE id = 99").Scan(&v)
	})
	if !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("no row: %v", err)
	}
}

// Running IsolateSQL again, as a second kernel does at startup, keeps working.
func TestIsolateSQLTwiceKeepsThePassword(t *testing.T) {
	s := isolatedStorage(t)
	f := "isod_" + sdkSuffix()
	prep(t, s, f, "t")
	s2 := isolatedStorage(t)
	st := prep(t, s2, f, "t")
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx sdk.Tx) error {
		_, err := tx.(sdk.SQL).Exec(ctx, "INSERT INTO t (id, v) VALUES (1, 'x')")
		return err
	}); err != nil && !strings.Contains(err.Error(), "Duplicate") {
		t.Fatal(err)
	}
}

func newIsolated(t *testing.T, derive string) *Storage {
	t.Helper()
	dsn := os.Getenv("TEST_MARIADB_DSN")
	if dsn == "" {
		t.Skip("set TEST_MARIADB_DSN to run the MariaDB tests")
	}
	db, err := Open(context.Background(), dsn, 5)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db)
	if err := s.IsolateSQL(dsn); err != nil {
		t.Fatal(err)
	}
	if derive != "" {
		if err := s.DerivePasswords([]byte(derive)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { s.Close(); db.Close() })
	return s
}

func storedPasswords(t *testing.T, s *Storage, feature string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM kernel_system.feature_users WHERE feature = ?", feature).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// With a secret, no password is stored; a password an earlier version stored is
// deleted; and a second kernel with the same secret gets the same access.
func TestDerivedPasswordsAreNotStoredAndOldRowsAreRemoved(t *testing.T) {
	ctx := context.Background()
	feature := "drv_" + sdkSuffix()
	secret := strings.Repeat("s", 32)

	old := newIsolated(t, "") // an earlier kernel: random password, stored
	prep(t, old, feature, "notes")
	if storedPasswords(t, old, feature) != 1 {
		t.Fatal("the earlier version stores the password")
	}

	s1 := newIsolated(t, secret)
	st1 := prep(t, s1, feature, "notes")
	if n := storedPasswords(t, s1, feature); n != 0 {
		t.Fatalf("the stored password must be deleted: %d rows", n)
	}
	if err := st1.InTx(ctx, func(tx sdk.Tx) error {
		_, err := tx.(sdk.SQL).Exec(ctx, "INSERT INTO notes (id, v) VALUES (1, 'one')")
		return err
	}); err != nil {
		t.Fatalf("the feature's SQL works with a derived password: %v", err)
	}

	s2 := newIsolated(t, secret) // another kernel with the same secret
	st2 := prep(t, s2, feature, "notes")
	if err := st2.InTx(ctx, func(tx sdk.Tx) error {
		rows, err := tx.(sdk.SQL).Query(ctx, "SELECT v FROM notes WHERE id = 1")
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			return errors.New("no row")
		}
		return nil
	}); err != nil {
		t.Fatalf("a second kernel with the same secret: %v", err)
	}
}
