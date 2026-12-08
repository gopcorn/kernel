// kernel/host.go

package kernel

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/sdk"
)

// scopedHost is the sdk.Host one feature receives. The only thing that
// differs between hosts is name: that is what makes the rest safe.
type scopedHost struct {
	k    *Kernel
	name string // the feature this host belongs to
	e    *entry // where its operations are collected
	log  *slog.Logger
	bus  sdk.Bus
}

func newScopedHost(k *Kernel, name string, e *entry) *scopedHost {
	return &scopedHost{
		k:    k,
		name: name,
		e:    e,
		log:  k.log.With("feature", name),
		bus:  &scopedBus{inner: k.bus, k: k, name: name},
	}
}

// Handle declares an operation. A repeated name panics: it is a programming
// mistake, and Use turns the panic into an error that stops startup.
func (h *scopedHost) Handle(op sdk.Op) {
	if _, dup := h.e.ops[op.Name]; dup {
		panic("declared " + op.Name + " twice")
	}
	if err := op.ValidateRequires(); err != nil {
		panic(err.Error())
	}
	if err := op.ValidateHeadersAndGuards(); err != nil {
		panic(err.Error())
	}
	op.Requires = op.NormalizedRequires() // our own copies: the feature's slices can no longer change them
	read := op.GuardHeaders()
	for _, name := range read { // headers that sign-in uses never reach a feature
		if h.k.protected[name] {
			panic("operation " + op.Name + ": " + name + " carries sign-in credentials and cannot be read by an operation")
		}
	}
	g := guardedOp{read: read, forward: op.ForwardHeaders()}
	for i, guard := range op.Guards {
		fn, err := guard.Prepare(h.k.getenv) // reads the secret now, so a missing one stops startup
		if err != nil {
			panic("operation " + op.Name + ": " + err.Error())
		}
		g.guards = append(g.guards, fn)
		g.sees = append(g.sees, op.GuardSees(i))
	}
	op.Headers = op.CanonicalHeaders()
	op.Guards = append([]sdk.Guard(nil), op.Guards...)
	h.e.ops[op.Name] = op
	if len(read) > 0 || len(g.guards) > 0 {
		h.e.guarded[op.Name] = g
	}
}

// Call runs another feature's operation through Dispatch. The caller is
// filled in here, never by the feature, so a feature cannot pretend to be
// another one.
func (h *scopedHost) Call(ctx context.Context, feature, op, key string, body []byte) (sdk.Response, error) {
	return h.k.Dispatch(ctx, sdk.Request{
		Feature: feature, Op: op, Key: key, Body: body,
		Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: h.name},
	}), nil
}

func (h *scopedHost) Store() sdk.Store  { return h.k.storage.StoreFor(h.name) } // was: h.k.store
func (h *scopedHost) Cache() sdk.Cache  { return h.k.cache }
func (h *scopedHost) Bus() sdk.Bus      { return h.bus }
func (h *scopedHost) Log() *slog.Logger { return h.log }

// scopedBus wraps a feature's event handlers so a switched-off feature never runs.
type scopedBus struct {
	inner sdk.Bus
	k     *Kernel
	name  string
}

func (b *scopedBus) Publish(ctx context.Context, e sdk.Event) error {
	return b.inner.Publish(ctx, e)
}

func (b *scopedBus) Subscribe(topic string, h sdk.EventHandler) {
	b.inner.Subscribe(topic, func(ctx context.Context, e sdk.Event) error {
		if !b.k.enabled(b.name) {
			if _, ok := b.inner.(durable); ok {
				return errFeatureOff // a durable bus keeps the event for later
			}
			return nil // the in-memory bus has nothing to keep: skip the event
		}
		return h(ctx, e)
	})
}
