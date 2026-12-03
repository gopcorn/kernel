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

func TestSettingsPersist(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	f := NewFlags(s)
	if err := f.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	key := "rollout/" + uniqueName("feat")
	if err := f.SaveSetting(ctx, key, "30"); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveSetting(ctx, key, "40"); err != nil { // upsert
		t.Fatal(err)
	}
	got, err := NewFlags(s).LoadSettings(ctx)
	if err != nil || got[key] != "40" {
		t.Fatalf("%v %v", got[key], err)
	}
	if err := f.SaveSetting(ctx, key, ""); err != nil { // an empty value removes it
		t.Fatal(err)
	}
	if got, _ := f.LoadSettings(ctx); got[key] != "" {
		t.Fatal("the setting was not removed")
	}
}
