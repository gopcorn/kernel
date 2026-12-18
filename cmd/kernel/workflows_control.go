// cmd/kernel/workflows_control.go: the workflow engine of a features process, for the admin API.

package main

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// remoteEngine is a kernel.WorkflowControl that asks the features process.
type remoteEngine struct{ c kernelv1.FeaturesClient }

func newRemoteEngine(conn grpc.ClientConnInterface) remoteEngine {
	return remoteEngine{kernelv1.NewFeaturesClient(conn)}
}

func engineErr(err error) error {
	if status.Code(err) == codes.NotFound {
		return sdk.ErrWorkflowNotFound
	}
	return err
}

func infoOf(d *kernelv1.WorkflowDescription) sdk.WorkflowInfo {
	i := sdk.WorkflowInfo{ID: d.GetId(), Name: d.GetName(), Status: sdk.WorkflowStatus(d.GetStatus()), Result: d.GetResult(), Error: d.GetError()}
	if n := d.GetStartUnixNanos(); n != 0 {
		i.Start = time.Unix(0, n)
	}
	if n := d.GetEndUnixNanos(); n != 0 {
		i.End = time.Unix(0, n)
	}
	return i
}

func (e remoteEngine) List(ctx context.Context) ([]sdk.WorkflowInfo, error) {
	r, err := e.c.EngineList(ctx, &kernelv1.Empty{})
	if err != nil {
		return nil, err
	}
	out := make([]sdk.WorkflowInfo, 0, len(r.GetWorkflows()))
	for _, d := range r.GetWorkflows() {
		out = append(out, infoOf(d))
	}
	return out, nil
}

func (e remoteEngine) Describe(ctx context.Context, id string) (sdk.WorkflowInfo, error) {
	d, err := e.c.EngineDescribe(ctx, &kernelv1.WorkflowRef{Id: id})
	if err != nil {
		return sdk.WorkflowInfo{}, engineErr(err)
	}
	return infoOf(d), nil
}

func (e remoteEngine) Signal(ctx context.Context, id, signal string, body []byte) error {
	_, err := e.c.EngineSignal(ctx, &kernelv1.WorkflowSignalRequest{Id: id, Signal: signal, Body: body})
	return engineErr(err)
}

func (e remoteEngine) Terminate(ctx context.Context, id, reason string) error {
	_, err := e.c.EngineTerminate(ctx, &kernelv1.WorkflowTerminateRequest{Id: id, Reason: reason})
	return engineErr(err)
}
