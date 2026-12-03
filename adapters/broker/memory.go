// adapters/broker/memory.go

package broker

import (
	"context"
	"sync"
)

// Memory is an in-process Broker for tests and local development. It keeps
// every message until a consumer group for the topic exists, then delivers in
// order, redelivering a message whose handler returned an error.
type Memory struct {
	mu     sync.Mutex
	groups map[string]*memGroup // topic + "\x00" + group
	held   map[string][]Message // published before anyone subscribed
	closed bool
}

type memGroup struct {
	queue chan Message
}

func NewMemory() *Memory {
	return &Memory{groups: map[string]*memGroup{}, held: map[string][]Message{}}
}

func (m *Memory) Publish(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	any := false
	for key, g := range m.groups {
		if topicOf(key) == msg.Topic {
			any = true
			g.queue <- msg
		}
	}
	if !any {
		m.held[msg.Topic] = append(m.held[msg.Topic], msg)
	}
	return nil
}

func topicOf(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return key[:i]
		}
	}
	return key
}

func (m *Memory) Subscribe(ctx context.Context, topic, group string, h Handler) error {
	m.mu.Lock()
	key := topic + "\x00" + group
	g, ok := m.groups[key]
	if !ok {
		g = &memGroup{queue: make(chan Message, 1024)}
		m.groups[key] = g
		for _, held := range m.held[topic] {
			g.queue <- held
		}
		delete(m.held, topic)
	}
	m.mu.Unlock()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-g.queue:
				if err := h(ctx, msg); err != nil {
					g.queue <- msg // at least once: try again
				}
			}
		}
	}()
	return nil
}

func (m *Memory) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}
