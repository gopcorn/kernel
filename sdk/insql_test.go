package sdk_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

// sqlStore is a store whose transactions can run SQL.
type sqlStore struct{ *memory.Store }

type sqlTx struct {
	sdk.Tx
	sdk.SQL
	execs *int
}

func (t sqlTx) Exec(context.Context, string, ...any) (int64, error) { *t.execs++; return 1, nil }

func (s sqlStore) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	n := 0
	return s.Store.InTx(ctx, func(tx sdk.Tx) error { return fn(sqlTx{Tx: tx, execs: &n}) })
}

func TestInSQLRunsFnWithSQL(t *testing.T) {
	ran := false
	err := sdk.InSQL(context.Background(), sqlStore{memory.NewStore()}, func(db sdk.SQL) error {
		ran = true
		_, err := db.Exec(context.Background(), "UPDATE t SET x = 1")
		return err
	})
	if err != nil || !ran {
		t.Fatalf("err = %v, ran = %v", err, ran)
	}
}

func TestInSQLPassesFnError(t *testing.T) {
	boom := errors.New("boom")
	err := sdk.InSQL(context.Background(), sqlStore{memory.NewStore()}, func(sdk.SQL) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestInSQLWithoutSQLIs501(t *testing.T) {
	called := false
	err := sdk.InSQL(context.Background(), memory.NewStore(), func(sdk.SQL) error { called = true; return nil })
	var e *sdk.Error
	if !errors.As(err, &e) || e.Status != 501 || e.Code != "no_sql" || called {
		t.Fatalf("err = %v, called = %v", err, called)
	}
}
