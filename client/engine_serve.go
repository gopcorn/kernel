// client/engine_serve.go: the workflow engine of this process, for the kernel's admin API.

package client

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

func (s *invoker) engineErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sdk.ErrWorkflowNotFound):
		return status.Error(codes.NotFound, err.Error())
	}
	return status.Error(codes.Internal, err.Error())
}

func (s *invoker) needEngine() error {
	if s.engine == nil {
		return status.Error(codes.FailedPrecondition, "this features process has no workflow engine")
	}
	return nil
}

func describe(i sdk.WorkflowInfo) *kernelv1.WorkflowDescription {
	d := &kernelv1.WorkflowDescription{Id: i.ID, Name: i.Name, Status: string(i.Status), Result: i.Result, Error: i.Error}
	if !i.Start.IsZero() {
		d.StartUnixNanos = i.Start.UnixNano()
	}
	if !i.End.IsZero() {
		d.EndUnixNanos = i.End.UnixNano()
	}
	return d
}

func (s *invoker) EngineList(ctx context.Context, _ *kernelv1.Empty) (*kernelv1.WorkflowList, error) {
	if err := s.needEngine(); err != nil {
		return nil, err
	}
	infos, err := s.engine.List(ctx)
	if err != nil {
		return nil, s.engineErr(err)
	}
	out := &kernelv1.WorkflowList{}
	for _, i := range infos {
		out.Workflows = append(out.Workflows, describe(i))
	}
	return out, nil
}

func (s *invoker) EngineDescribe(ctx context.Context, in *kernelv1.WorkflowRef) (*kernelv1.WorkflowDescription, error) {
	if err := s.needEngine(); err != nil {
		return nil, err
	}
	i, err := s.engine.Describe(ctx, in.GetId())
	if err != nil {
		return nil, s.engineErr(err)
	}
	return describe(i), nil
}

func (s *invoker) EngineSignal(ctx context.Context, in *kernelv1.WorkflowSignalRequest) (*kernelv1.Empty, error) {
	if err := s.needEngine(); err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, s.engineErr(s.engine.Signal(ctx, in.GetId(), in.GetSignal(), in.GetBody()))
}

func (s *invoker) EngineTerminate(ctx context.Context, in *kernelv1.WorkflowTerminateRequest) (*kernelv1.Empty, error) {
	if err := s.needEngine(); err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, s.engineErr(s.engine.Terminate(ctx, in.GetId(), in.GetReason()))
}
