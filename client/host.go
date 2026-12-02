// client/host.go

package client

import (
	"context"
	"fmt"
	"log/slog"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// host is the sdk.Host a feature gets in a features process.
type host struct {
	name   string
	kernel kernelv1.KernelClient
	log    *slog.Logger
	ops    map[string]sdk.Op
}

func (h *host) Handle(op sdk.Op) {
	if _, dup := h.ops[op.Name]; dup {
		panic("declared " + op.Name + " twice")
	}
	h.ops[op.Name] = op
}

// Call goes to the kernel, which runs it through Dispatch. The kernel fills in
// that the caller is a feature; we only say which one.
func (h *host) Call(ctx context.Context, feature, op, key string, body []byte) (sdk.Response, error) {
	reply, err := h.kernel.Call(ctx, &kernelv1.CallRequest{
		FromFeature: h.name, Feature: feature, Op: op, Key: key, Body: body,
	})
	if err != nil {
		return sdk.Response{}, err
	}
	return sdk.Response{Status: int(reply.GetStatus()), Body: reply.GetBody()}, nil
}

func (h *host) Log() *slog.Logger { return h.log }

// Not available over the socket yet. They panic with a clear message, and
// initFeature turns a panic in Init into an error that names the feature.
func unsupported(what string) string {
	return fmt.Sprintf("%s is not available to a feature in a separate process yet", what)
}

func (h *host) Store() sdk.Store         { panic(unsupported("Store")) }
func (h *host) Cache() sdk.Cache         { panic(unsupported("Cache")) }
func (h *host) Bus() sdk.Bus             { panic(unsupported("Bus")) }
func (h *host) Schema(sdk.Schema)        { panic(unsupported("Schema")) }
func (h *host) Keys(...sdk.KeySpace)     { panic(unsupported("Keys")) }
func (h *host) Key(string) sdk.KeyHandle { panic(unsupported("Key")) }
