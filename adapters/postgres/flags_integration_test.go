// adapters/postgres/flags_integration_test.go

//go:build integration

package postgres

import (
	"context"
	"testing"
)

func TestFlagsPersist(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	f := NewFlags(s)
	if err := f.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	name := uniqueName("flag")
	if err := f.Save(ctx, name, false); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(ctx, name, true); err != nil { // upsert
		t.Fatal(err)
	}
	if err := f.Save(ctx, name, false); err != nil {
		t.Fatal(err)
	}
	got, err := NewFlags(s).Load(ctx) // a second handle, like a restart
	if err != nil {
		t.Fatal(err)
	}
	if on, ok := got[name]; !ok || on {
		t.Fatalf("flag %s = %v, present %v", name, on, ok)
	}
}
