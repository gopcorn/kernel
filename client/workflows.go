// client/workflows.go

package client

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// Workflow records a workflow that runs on this process's engine, and
// subscribes its triggers. Call it from Init.
func (h *host) Workflow(w sdk.Workflow) {
	if err := sdk.ValidateWorkflow(w); err != nil {
		panic(err.Error())
	}
	h.wfs = append(h.wfs, w)
	for _, t := range w.Triggers {
		h.Bus().Subscribe(t.Topic, sdk.TriggerHandler(w, t, func() sdk.Workflows {
			if h.engine == nil {
				return nil
			}
			return h.engine
		}))
	}
}

// Workflows is this process's engine when it has one, and the kernel's otherwise.
func (h *host) Workflows() sdk.Workflows {
	if h.engine != nil {
		return h.engine
	}
	return remoteWorkflows{h}
}

// declareWorkflows hands the declared workflows to the engine of this process.
// It reports whether any feature declared one.
func declareWorkflows(cfg Config, features []sdk.Feature, hosts map[string]*host) (bool, error) {
	var decls []sdk.WorkflowDecl
	seen := map[string]string{}
	for _, f := range features {
		for _, w := range hosts[f.Name()].wfs {
			if other, dup := seen[w.Name]; dup {
				return false, fmt.Errorf("workflow %s is declared by %s and by %s", w.Name, other, f.Name())
			}
			seen[w.Name] = f.Name()
			decls = append(decls, sdk.WorkflowDecl{Feature: f.Name(), Workflow: w})
		}
	}
	if len(decls) == 0 {
		return false, nil
	}
	if cfg.Workflows == nil {
		names := make([]string, 0, len(decls))
		for _, d := range decls {
			names = append(names, d.Feature+"/"+d.Name)
		}
		sort.Strings(names)
		return false, fmt.Errorf("features declare workflows (%s) but this features process has no workflow engine: set client.Config.Workflows (workflow code runs in the process that declares it)", strings.Join(names, ", "))
	}
	step := func(ctx context.Context, from, feature, op, key string, body []byte) sdk.Response {
		h, ok := hosts[from]
		if !ok {
			return sdk.Fail(500, "internal", "unknown declaring feature "+from)
		}
		res, err := h.Call(ctx, feature, op, key, body)
		if err != nil { // the kernel could not be reached: a 503 is retried by the engine
			return sdk.Fail(503, "kernel_unreachable", err.Error())
		}
		return res
	}
	if err := cfg.Workflows.Declare(decls, step); err != nil {
		return false, fmt.Errorf("workflow engine: %w", err)
	}
	return true, nil
}

// remoteWorkflows uses the kernel's engine over the socket.
type remoteWorkflows struct{ h *host }

func (r remoteWorkflows) check() error {
	if !r.h.kernelWorkflows.Load() {
		return sdk.ErrNoWorkflowEngine
	}
	return nil
}

func wfErr(err error) error {
	switch status.Code(err) {
	case codes.NotFound:
		return sdk.ErrWorkflowNotFound
	case codes.FailedPrecondition:
		return sdk.ErrNoWorkflowEngine
	}
	return err
}

func (r remoteWorkflows) Start(ctx context.Context, name, id string, in []byte) (bool, error) {
	if err := r.check(); err != nil {
		return false, err
	}
	reply, err := r.h.kernel.WorkflowStart(ctx, &kernelv1.WorkflowStartRequest{FromFeature: r.h.name, Name: name, Id: id, Input: in})
	if err != nil {
		return false, wfErr(err)
	}
	return reply.GetStarted(), nil
}

func (r remoteWorkflows) Signal(ctx context.Context, id, signal string, body []byte) error {
	if err := r.check(); err != nil {
		return err
	}
	_, err := r.h.kernel.WorkflowSignal(ctx, &kernelv1.WorkflowSignalRequest{FromFeature: r.h.name, Id: id, Signal: signal, Body: body})
	return wfErr(err)
}

func (r remoteWorkflows) Describe(ctx context.Context, id string) (sdk.WorkflowInfo, error) {
	if err := r.check(); err != nil {
		return sdk.WorkflowInfo{}, err
	}
	d, err := r.h.kernel.WorkflowDescribe(ctx, &kernelv1.WorkflowRef{FromFeature: r.h.name, Id: id})
	if err != nil {
		return sdk.WorkflowInfo{}, wfErr(err)
	}
	info := sdk.WorkflowInfo{ID: d.GetId(), Name: d.GetName(), Status: sdk.WorkflowStatus(d.GetStatus()), Result: d.GetResult(), Error: d.GetError()}
	if n := d.GetStartUnixNanos(); n > 0 {
		info.Start = time.Unix(0, n)
	}
	if n := d.GetEndUnixNanos(); n > 0 {
		info.End = time.Unix(0, n)
	}
	return info, nil
}
