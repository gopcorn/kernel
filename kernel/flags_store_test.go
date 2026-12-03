// kernel/flags_store_test.go

package kernel

import (
	"context"
	"sync"
	"testing"

	"github.com/gopcorn/kernel/sdk/memory"
)

func TestStoreFlagsPersistThroughAStore(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	a := NewStoreFlags(store)
	if got, err := a.Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("fresh: %v %v", got, err)
	}
	if err := a.Save(ctx, "echo", false); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(ctx, "calls", true); err != nil {
		t.Fatal(err)
	}
	got, err := NewStoreFlags(store).Load(ctx) // a new handle, like a restart
	if err != nil || got["echo"] || !got["calls"] || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestStoreFlagsConcurrentSavesInOneProcessDoNotLoseFlags(t *testing.T) {
	store := memory.NewStore()
	f := NewStoreFlags(store)
	ctx := context.Background()
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		wg.Add(1)
		go func() { defer wg.Done(); _ = f.Save(ctx, name, true) }()
	}
	wg.Wait()
	got, _ := f.Load(ctx)
	if len(got) != 8 {
		t.Fatalf("lost flags: %v", got)
	}
}
