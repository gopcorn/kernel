// sdk/sdktest/host.go

// Package sdktest is a fake kernel for testing one feature on its own.
package sdktest

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

// Call records one call a feature made to another feature.
type Call struct {
	Feature, Op, Key string
	Body             []byte
}

// Host is a fake sdk.Host.
type Host struct {
	t     testing.TB
	name  string
	ops   map[string]sdk.Op
	stubs map[string]sdk.Handler
	Calls []Call
	store *memory.Store
	cache *memory.Cache
	bus   *memory.Bus
	log   *slog.Logger
	clock time.Time

	config any // WithConfig
	engine *Engine

	// Migrations is what the feature passed to Schema, so a test can look at it.
	Migrations fs.FS
	spaces     map[string]sdk.KeySpace
}

// Option changes a test host before Init runs.
type Option func(*Host)

// WithConfig sets what Host.Config decodes into the feature's config type. The
// value is copied into the struct that the feature passes to Config, so it
// must have the same type. A pointer to a struct or a struct both work.
func WithConfig(v any) Option { return func(h *Host) { h.config = v } }

// New builds a host for f, calls f.Init, and fails the test if Init fails.
func New(t testing.TB, f sdk.Feature, opts ...Option) *Host {
	t.Helper()
	h := &Host{
		t:      t,
		name:   f.Name(),
		ops:    map[string]sdk.Op{},
		stubs:  map[string]sdk.Handler{},
		spaces: map[string]sdk.KeySpace{},
		store:  memory.NewStore(),
		bus:    memory.NewBus(),
		clock:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		log:    slog.New(slog.NewTextHandler(testWriter{t}, nil)),
	}
	h.cache = memory.NewCache(func() time.Time { return h.clock })
	h.engine = newEngine(h)
	for _, o := range opts {
		o(h)
	}
	if err := f.Init(h); err != nil {
		t.Fatalf("sdktest: %s.Init: %v", h.name, err)
	}
	return h
}

// Handle records an operation. A repeated name panics, as the real kernel does.
func (h *Host) Handle(op sdk.Op) {
	if _, dup := h.ops[op.Name]; dup {
		panic("feature " + h.name + " declared " + op.Name + " twice")
	}
	if err := op.ValidateRequires(); err != nil { // the same checks as the real kernel
		panic("feature " + h.name + ": " + err.Error())
	}
	if err := op.ValidateHeadersAndGuards(); err != nil {
		panic("feature " + h.name + ": " + err.Error())
	}
	op.Requires = op.NormalizedRequires()
	op.Headers = op.CanonicalHeaders()
	h.ops[op.Name] = op
}

// Stub pretends another feature's operation exists.
func (h *Host) Stub(feature, op string, fn sdk.Handler) {
	h.stubs[feature+"."+op] = fn
}

// Call finds a stub, records the call and runs it.
func (h *Host) Call(ctx context.Context, feature, op, key string, body []byte) (sdk.Response, error) {
	h.Calls = append(h.Calls, Call{feature, op, key, body})
	fn, ok := h.stubs[feature+"."+op]
	if !ok {
		return sdk.Response{}, fmt.Errorf("sdktest: no stub for %s.%s: call h.Stub first", feature, op)
	}
	return fn(ctx, sdk.Request{
		Feature: feature, Op: op, Key: key, Body: body,
		Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: h.name},
	}), nil
}

// Do calls one of the feature's own operations directly. It skips access
// checks and flags: those belong to Dispatch and are tested there.
func (h *Host) Do(ctx context.Context, op string, c sdk.Caller, body []byte) sdk.Response {
	o, ok := h.ops[op]
	if !ok {
		return sdk.Fail(404, "unknown_op", op)
	}
	res := o.Handle(ctx, sdk.Request{Feature: h.name, Op: op, Body: body, Caller: c})
	if res.Status == 0 {
		res.Status = 200
	}
	return res
}

// Schema records the migrations. The fake host does not run them.
func (h *Host) Schema(s sdk.Schema) { h.Migrations = s.Migrations }

// Keys declares key spaces, with the same checks as the real kernel.
func (h *Host) Keys(spaces ...sdk.KeySpace) {
	for _, s := range spaces {
		if err := s.Validate(); err != nil {
			panic(err.Error())
		}
		h.spaces[s.Name] = s
		h.cache.DeclareSpace(h.name+":"+s.Name, s.TTL)
	}
}

// Key returns a handle on a declared space.
func (h *Host) Key(space string) sdk.KeyHandle {
	if _, ok := h.spaces[space]; !ok {
		panic("key space " + space + " was not declared")
	}
	return fakeKeys{h.cache, h.name + ":" + space}
}

type fakeKeys struct {
	c     *memory.Cache
	space string
}

func (f fakeKeys) Get(ctx context.Context, k string) ([]byte, bool, error) {
	return f.c.Get(ctx, f.space, k)
}
func (f fakeKeys) Set(ctx context.Context, k string, v []byte) error {
	return f.c.Set(ctx, f.space, k, v)
}
func (f fakeKeys) Delete(ctx context.Context, k string) error { return f.c.Delete(ctx, f.space, k) }

// Advance moves the fake clock that the cache and the workflow engine use.
func (h *Host) Advance(d time.Duration) {
	h.clock = h.clock.Add(d)
	h.engine.advance(d) // workflow waits that run out
}

func (h *Host) Store() sdk.Store  { return h.store }
func (h *Host) Cache() sdk.Cache  { return h.cache }
func (h *Host) Bus() sdk.Bus      { return h.bus }
func (h *Host) Log() *slog.Logger { return h.log }

// Config copies the value given to WithConfig into into, then runs Validate if
// into has one. With no WithConfig the feature gets the zero value.
func (h *Host) Config(into any) error {
	if h.config != nil {
		dst := reflect.ValueOf(into)
		if dst.Kind() != reflect.Pointer || dst.IsNil() {
			return fmt.Errorf("sdktest: Config needs a pointer, got %T", into)
		}
		src := reflect.ValueOf(h.config)
		if src.Kind() == reflect.Pointer {
			src = src.Elem()
		}
		if !src.Type().AssignableTo(dst.Elem().Type()) {
			return fmt.Errorf("sdktest: WithConfig holds a %s but the feature asked for a %s", src.Type(), dst.Elem().Type())
		}
		dst.Elem().Set(src)
	}
	if v, ok := into.(sdk.Validator); ok {
		return v.Validate()
	}
	return nil
}

// testWriter sends log lines to t.Log so they show up with the failing test.
type testWriter struct{ t testing.TB }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p))
	return len(p), nil
}

// RunGuards runs an operation's guards on r, as the kernel would, reading
// secrets from this process's environment (set them with t.Setenv). It
// returns the first refusal, or nil. Do does not run guards.
func (h *Host) RunGuards(ctx context.Context, op string, r sdk.GuardRequest) error {
	o, ok := h.ops[op]
	if !ok {
		return fmt.Errorf("sdktest: no operation %s", op)
	}
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	r.Feature, r.Op = h.name, op
	for _, g := range o.Guards {
		check, err := g.Prepare(os.LookupEnv)
		if err != nil {
			return err
		}
		if err := check(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
