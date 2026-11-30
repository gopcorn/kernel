// sdk/memory/bus.go

package memory

import (
	"context"
	"sync"

	"github.com/gopcorn/kernel/sdk"
)

// Bus is an in-memory sdk.Bus. Publish calls the subscribers directly.
type Bus struct {
	mu   sync.Mutex
	subs map[string][]sdk.EventHandler
}

func NewBus() *Bus {
	return &Bus{subs: map[string][]sdk.EventHandler{}}
}

func (b *Bus) Subscribe(topic string, h sdk.EventHandler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[topic] = append(b.subs[topic], h)
}

// Publish runs every subscriber in order. It stops at the first error.
func (b *Bus) Publish(ctx context.Context, e sdk.Event) error {
	b.mu.Lock()
	handlers := append([]sdk.EventHandler(nil), b.subs[e.Topic]...) // copy, then unlock
	b.mu.Unlock()
	for _, h := range handlers {
		if err := h(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
