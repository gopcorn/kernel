// kernel/typed_test.go

package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

// Greeter stands in for a feature's api interface, e.g. wallet/api.Service.
type Greeter interface {
	Greet(ctx context.Context, name string) (string, error)
}

// greeterGuard is the provider's hand-written wrapper.
func greeterGuard(get func() Greeter, gate sdk.Gate) Greeter { return guardedGreeter{get, gate} }

type guardedGreeter struct {
	get  func() Greeter
	gate sdk.Gate
}

func (g guardedGreeter) Greet(ctx context.Context, name string) (string, error) {
	if err := g.gate(); err != nil {
		return "", err
	}
	return g.get().Greet(ctx, name)
}

type realGreeter struct{}

func (realGreeter) Greet(_ context.Context, name string) (string, error) { return "hello " + name, nil }

// providerFeature offers a Greeter.
type providerFeature struct{ name string }

func (p providerFeature) Name() string          { return p.name }
func (p providerFeature) Init(h sdk.Host) error { return nil }
func (p providerFeature) Provide(h sdk.Host) error {
	sdk.Provide[Greeter](h, realGreeter{}, greeterGuard)
	return nil
}

// consumerFeature requires a Greeter in Init and keeps it.
type consumerFeature struct {
	name string
	got  *Greeter
}

func (c consumerFeature) Name() string { return c.name }
func (c consumerFeature) Init(h sdk.Host) error {
	*c.got = sdk.Require[Greeter](h)
	return nil
}

func TestTypedCallRunsDirectlyThenStopsWhenSwitchedOff(t *testing.T) {
	k := New(WithLogger(quiet))
	var g Greeter
	// "a-consumer" sorts before "z-provider": Provide must still run first.
	if err := k.load(consumerFeature{"a-consumer", &g}, providerFeature{"z-provider"}); err != nil {
		t.Fatal(err)
	}
	got, err := g.Greet(context.Background(), "sam")
	if err != nil || got != "hello sam" {
		t.Fatalf("Greet = %q, %v", got, err)
	}

	k.setEnabled("z-provider", false)
	_, err = g.Greet(context.Background(), "sam")
	var e *sdk.Error
	if !errors.As(err, &e) || e.Status != 503 {
		t.Fatalf("err = %v, want a 503 sdk.Error", err)
	}

	k.setEnabled("z-provider", true)
	if _, err := g.Greet(context.Background(), "sam"); err != nil {
		t.Fatalf("after switching back on: %v", err)
	}
}

func TestRequireWithoutProviderStopsStartup(t *testing.T) {
	k := New(WithLogger(quiet))
	var g Greeter
	err := k.Use(consumerFeature{"lonely", &g})
	if err == nil || !strings.Contains(err.Error(), "lonely") || !strings.Contains(err.Error(), "Greeter") {
		t.Fatalf("err = %v, want it to name the consumer and the type", err)
	}
	if k.features["lonely"] != nil {
		t.Fatal("a failed feature must not stay loaded")
	}
}

func TestTwoProvidersOfOneTypeStopStartup(t *testing.T) {
	k := New(WithLogger(quiet))
	err := k.load(providerFeature{"one"}, providerFeature{"two"})
	if err == nil || !strings.Contains(err.Error(), "already does") {
		t.Fatalf("err = %v", err)
	}
}

// Ping and Pong are two interfaces that call each other, which is a cycle.
type Ping interface{ Ping() }
type Pong interface{ Pong() }

type pinger struct{}
type ponger struct{}

func (pinger) Ping() {}
func (ponger) Pong() {}

type cycleA struct{}

func (cycleA) Name() string { return "a" }
func (cycleA) Provide(h sdk.Host) error {
	sdk.Provide[Ping](h, pinger{}, func(get func() Ping, _ sdk.Gate) Ping { return get() })
	return nil
}
func (cycleA) Init(h sdk.Host) error { sdk.Require[Pong](h); return nil }

type cycleB struct{}

func (cycleB) Name() string { return "b" }
func (cycleB) Provide(h sdk.Host) error {
	sdk.Provide[Pong](h, ponger{}, func(get func() Pong, _ sdk.Gate) Pong { return get() })
	return nil
}
func (cycleB) Init(h sdk.Host) error { sdk.Require[Ping](h); return nil }

func TestCycleStopsStartup(t *testing.T) {
	k := New(WithLogger(quiet))
	err := k.load(cycleA{}, cycleB{})
	if err == nil || !strings.Contains(err.Error(), "a -> b -> a") {
		t.Fatalf("err = %v, want the whole cycle a -> b -> a", err)
	}
	if len(k.features) != 0 || len(k.providers) != 0 {
		t.Fatal("nothing may stay loaded after a failed start")
	}
}
