// client/host.go

package client

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// host is the sdk.Host a feature gets in a features process.
type host struct {
	name    string
	cfg     func(feature string) func(into any) error // client.Config.FeatureConfig
	version string                                    // from sdk.Versioned, or ""
	kernel  kernelv1.KernelClient
	log     *slog.Logger
	ops     map[string]sdk.Op
	typed   *typedRegistry // shared by the features of this process
	pipe    *atomic.Bool   // set when the kernel supports writes that do not wait; shared by the features of this process

	// Collected during Init and sent to the kernel in Hello.
	spaces     []*kernelv1.KeySpaceInfo
	declared   map[string]bool
	migrations []*kernelv1.MigrationFile
	subs       map[string][]sdk.EventHandler

	engine sdk.WorkflowEngine // client.Config.Workflows, shared by the features of this process; may be nil
	wfs    []sdk.Workflow     // declared in Init; they run on engine
	// kernelWorkflows says whether the kernel has a workflow engine (the hello reply lists "workflows"). Set after hello.
	kernelWorkflows *atomic.Bool
}

func (h *host) Handle(op sdk.Op) {
	if _, dup := h.ops[op.Name]; dup {
		panic("declared " + op.Name + " twice")
	}
	if err := op.ValidateRequires(); err != nil { // fail here, before saying hello
		panic(err.Error())
	}
	if err := op.ValidateHeadersAndGuards(); err != nil {
		panic(err.Error())
	}
	op.Requires = op.NormalizedRequires()
	op.Headers = op.CanonicalHeaders()
	h.ops[op.Name] = op
}

// Call goes to the kernel, which runs it through Dispatch. The kernel fills in
// that the caller is a feature; we only say which one.
func (h *host) Call(ctx context.Context, feature, op, key string, body []byte) (sdk.Response, error) {
	reply, err := h.kernel.Call(ctx, &kernelv1.CallRequest{
		FromFeature: h.name, Feature: feature, Op: op, Key: key, Body: body,
		Traceparent: traceOf(ctx).parent, Tracestate: traceOf(ctx).state,
	})
	if err != nil {
		return sdk.Response{}, err
	}
	return sdk.Response{Status: int(reply.GetStatus()), Body: reply.GetBody()}, nil
}

func (h *host) Log() *slog.Logger { return h.log }

// Config decodes this feature's own config section. Without FeatureConfig the
// feature gets the zero value.
func (h *host) Config(into any) error {
	if h.cfg == nil {
		if v, ok := into.(sdk.Validator); ok {
			return v.Validate()
		}
		return nil
	}
	return h.cfg(h.name)(into)
}

func (h *host) Store() sdk.Store { return remoteStore{feature: h.name, kernel: h.kernel, pipe: h.pipe} }
func (h *host) Cache() sdk.Cache { return remoteCache{feature: h.name, kernel: h.kernel} }
func (h *host) Bus() sdk.Bus     { return remoteBus{h: h} }

// Schema sends the feature's migrations to the kernel in Hello; the kernel
// applies them when it starts, exactly as for an in-process feature.
func (h *host) Schema(s sdk.Schema) {
	if s.Migrations == nil {
		return
	}
	files, err := readMigrations(s.Migrations)
	if err != nil {
		panic(fmt.Sprintf("read migrations: %v", err)) // initFeature turns this into an error
	}
	h.migrations = files
}

// Keys declares key spaces. The kernel validates and registers them in Hello.
func (h *host) Keys(spaces ...sdk.KeySpace) {
	for _, s := range spaces {
		if err := s.Validate(); err != nil {
			panic(err.Error())
		}
		if h.declared[s.Name] {
			panic(fmt.Sprintf("key space %q declared twice", s.Name))
		}
		h.declared[s.Name] = true
		h.spaces = append(h.spaces, keySpaceInfo(s))
	}
}

func (h *host) Key(space string) sdk.KeyHandle {
	if !h.declared[space] {
		panic(fmt.Sprintf("key space %q was not declared; call h.Keys first", space))
	}
	return remoteKeys{feature: h.name, space: space, kernel: h.kernel}
}
