// cmd/kernel/adminhooks.go

package main

import (
	"context"
	"sort"
	"sync/atomic"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/mariadb"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/kernel/auth"
)

// eventSource gives the admin page its view of the events: what waits in the
// outbox, and what the broker bus counted.
type eventSource struct {
	outbox eventOutbox // nil when the storage has no outbox
	bus    *broker.Bus // nil without a broker
}

func (e eventSource) Stats(ctx context.Context) (kernel.EventStats, error) {
	st := kernel.EventStats{Durable: e.outbox != nil}
	topics := map[string]*kernel.TopicStats{}
	topic := func(name string) *kernel.TopicStats {
		t := topics[name]
		if t == nil {
			t = &kernel.TopicStats{Topic: name}
			topics[name] = t
		}
		return t
	}
	if e.outbox != nil {
		waiting, err := e.outbox.Waiting(ctx)
		if err != nil {
			return st, err
		}
		for _, w := range waiting {
			topic(w.Topic).Waiting = w.Waiting
			st.Waiting += w.Waiting
			if ms := w.Oldest.Milliseconds(); ms > st.OldestAgeMs {
				st.OldestAgeMs = ms
			}
		}
	}
	if e.bus != nil {
		for _, t := range e.bus.Topics() {
			topic(t)
		}
		for name, c := range e.bus.Counts() {
			t := topic(name)
			t.Retries, t.DeadLetters = c.Retries, c.DeadLetters
			st.Retries += c.Retries
			st.DeadLetters += c.DeadLetters
		}
	}
	for _, t := range topics {
		st.Topics = append(st.Topics, *t)
	}
	sort.Slice(st.Topics, func(i, j int) bool { return st.Topics[i].Topic < st.Topics[j].Topic })
	return st, nil
}

func (e eventSource) Replay(ctx context.Context, topic string) (int, error) {
	if e.bus == nil {
		return 0, errNoBroker
	}
	return e.bus.Replay(ctx, topic)
}

var errNoBroker = errorString("the kernel has no broker, so there are no dead letters to replay")

type errorString string

func (e errorString) Error() string { return string(e) }

// keySource gives the admin page the API keys of the sign-in chain.
type keySource struct{ chain *auth.Chain }

func (k keySource) Keys() []kernel.KeyInfo {
	var out []kernel.KeyInfo
	for _, s := range k.chain.Keys() {
		ki := kernel.KeyInfo{Name: s.Name, Provider: s.Provider, Subject: s.Subject, Tenant: s.Tenant, Scopes: s.Scopes,
			Operator: s.Operator, Requests: s.Requests, Revoked: s.Revoked}
		if !s.LastUsed.IsZero() {
			t := s.LastUsed
			ki.LastUsed = &t
		}
		out = append(out, ki)
	}
	return out
}

func (k keySource) Revoke(name string) bool { return k.chain.RevokeKey(name) }

// consumerLag reports how far the consumers of the broker are behind, when the
// broker can say (Kafka can). setupEvents sets it.
var consumerLag atomic.Pointer[func() int64]

// storageInfo reads the state of the databases and the cache for the admin page.
type storageInfo struct {
	pg        *postgres.Storage
	pgPing    func(context.Context) error
	maria     *mariadb.Storage
	mariaPng  func(context.Context) error
	features  func() []string // the features that have a database
	cache     func(context.Context) error
	cacheKind string
	broker    string
}

func (s storageInfo) status(ctx context.Context) (kernel.StorageStatus, error) {
	var out kernel.StorageStatus
	check := func(kind string, ping func(context.Context) error, open, max int) {
		b := kernel.BackendStatus{Kind: kind, Healthy: true, Open: open, Max: max}
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		start := time.Now()
		if err := ping(c); err != nil {
			b.Healthy, b.Error = false, err.Error()
		} else {
			b.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
		}
		out.Backends = append(out.Backends, b)
	}
	if s.pg != nil {
		d, err := s.pg.Describe(ctx)
		if err != nil {
			return out, err
		}
		check("postgres", s.pgPing, d.Open, d.Max)
		for _, m := range d.Migrations {
			out.Migrations = append(out.Migrations, kernel.MigrationInfo{Feature: m.Feature, File: m.File, Checksum: m.Checksum, AppliedAt: m.AppliedAt})
		}
	}
	if s.maria != nil {
		d, err := s.maria.Describe(ctx, s.features())
		if err != nil {
			return out, err
		}
		check("mariadb", s.mariaPng, d.Open, d.Max)
		for _, m := range d.Migrations {
			out.Migrations = append(out.Migrations, kernel.MigrationInfo{Feature: m.Feature, File: m.File, Checksum: m.Checksum, AppliedAt: m.AppliedAt})
		}
	}
	if s.cache != nil {
		check(s.cacheKind, s.cache, 0, 0)
	}
	if s.broker != "" {
		b := kernel.BackendStatus{Kind: s.broker, Healthy: true, Detail: "events"}
		if f := consumerLag.Load(); f != nil {
			n := (*f)()
			b.ConsumerLag = &n
		}
		out.Backends = append(out.Backends, b)
	}
	if s.pg == nil && s.maria == nil {
		out.Note = "the data of the features is not in a SQL database"
	}
	return out, nil
}
