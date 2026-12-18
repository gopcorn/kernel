// cmd/kernel/remote.go

package main

import (
	"context"
	"errors"
	"io"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

func (s *socketServer) setHost(name string, h sdk.Host) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hosts == nil {
		s.hosts = map[string]sdk.Host{}
	}
	s.hosts[name] = h
}

// currentHost returns the host that a feature has now, or nil.
func (s *socketServer) currentHost(name string) sdk.Host {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hosts[name]
}

// host finds the kernel's scoped host for a feature that has joined.
func (s *socketServer) host(feature string) (sdk.Host, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.hosts[feature]
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "feature "+feature+" has not joined the kernel")
	}
	return h, nil
}

func toStatus(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sdk.ErrNotFound):
		return status.Error(codes.NotFound, "not found")
	default:
		return status.Error(codes.Unknown, err.Error())
	}
}

func (s *socketServer) StoreGet(ctx context.Context, in *kernelv1.StoreKey) (*kernelv1.StoreValue, error) {
	h, err := s.hostFor(ctx, in.GetFeature())
	if err != nil {
		return nil, err
	}
	v, err := h.Store().Get(ctx, in.GetKey())
	if err != nil {
		return nil, toStatus(err)
	}
	return &kernelv1.StoreValue{Value: v}, nil
}

func (s *socketServer) StorePut(ctx context.Context, in *kernelv1.StorePutRequest) (*kernelv1.Empty, error) {
	h, err := s.hostFor(ctx, in.GetFeature())
	if err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, toStatus(h.Store().Put(ctx, in.GetKey(), in.GetValue()))
}

func (s *socketServer) StoreDelete(ctx context.Context, in *kernelv1.StoreKey) (*kernelv1.Empty, error) {
	h, err := s.hostFor(ctx, in.GetFeature())
	if err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, toStatus(h.Store().Delete(ctx, in.GetKey()))
}

var errRolledBack = errors.New("transaction rolled back")

// StoreTx runs one transaction for a remote feature. The Store.InTx call is
// open for as long as the stream is: every step arrives as a message, and the
// transaction commits only when the client says Commit.
func (s *socketServer) StoreTx(stream kernelv1.Kernel_StoreTxServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	name := first.GetBegin()
	if name == "" {
		return status.Error(codes.InvalidArgument, "the first message must be Begin with the feature name")
	}
	h, err := s.hostFor(stream.Context(), name)
	if err != nil {
		return err
	}
	ctx := stream.Context()
	txErr := h.Store().InTx(ctx, func(tx sdk.Tx) error {
		poisoned := false // a write failed: the client may not have seen it yet, so the commit must not go through
		for {
			msg, err := stream.Recv()
			if err != nil { // io.EOF or a broken stream: never commit
				return errRolledBack
			}
			var reply kernelv1.TxReply
			switch step := msg.GetStep().(type) {
			case *kernelv1.TxRequest_Get:
				v, err := tx.Get(ctx, step.Get)
				switch {
				case errors.Is(err, sdk.ErrNotFound):
					reply.NotFound = true
				case err != nil:
					reply.Error = err.Error()
				default:
					reply.Value = v
				}
			case *kernelv1.TxRequest_Put:
				if err := tx.Put(ctx, step.Put.GetKey(), step.Put.GetValue()); err != nil {
					reply.Error, poisoned = err.Error(), true
				}
			case *kernelv1.TxRequest_Delete:
				if err := tx.Delete(ctx, step.Delete); err != nil {
					reply.Error, poisoned = err.Error(), true
				}
			case *kernelv1.TxRequest_Exec:
				n, err := sqlExec(ctx, tx, step.Exec)
				if err != nil {
					reply.Error = err.Error()
				}
				reply.RowsAffected = n
			case *kernelv1.TxRequest_Query:
				cols, rows, err := sqlQuery(ctx, tx, step.Query)
				if err != nil {
					reply.Error = err.Error()
				}
				reply.Columns, reply.Rows = cols, rows
			case *kernelv1.TxRequest_Commit:
				if poisoned {
					return errors.New("an earlier write in this transaction failed")
				}
				return nil
			case *kernelv1.TxRequest_Rollback:
				return errRolledBack
			default:
				reply.Error = "unknown step"
			}
			if err := stream.Send(&reply); err != nil {
				return errRolledBack
			}
		}
	})
	final := &kernelv1.TxReply{Done: true}
	if txErr != nil {
		final.DoneError = txErr.Error()
	}
	if err := stream.Send(final); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// FeatureEnabled answers a features process that wants to know whether a
// feature is switched on.
func (s *socketServer) FeatureEnabled(ctx context.Context, in *kernelv1.FeatureRef) (*kernelv1.Enabled, error) {
	if _, err := s.sessionOf(ctx); err != nil { // any joined process may ask; a stranger may not
		return nil, err
	}
	return &kernelv1.Enabled{Enabled: s.k.Enabled(in.GetFeature())}, nil
}

// ReportRunners records the runners of a features process, for the admin API,
// /metrics and /readyz.
func (s *socketServer) ReportRunners(ctx context.Context, in *kernelv1.RunnersReport) (*kernelv1.Empty, error) {
	if _, err := s.sessionOf(ctx); err != nil {
		return nil, err
	}
	process := in.GetProcess()
	if process == "" {
		return nil, status.Error(codes.InvalidArgument, "the report needs a process name")
	}
	infos := make([]runner.Info, 0, len(in.GetRunners()))
	for _, r := range in.GetRunners() {
		i := runner.Info{Feature: r.GetFeature(), Name: r.GetName(), State: runner.State(r.GetState()), Ready: r.GetReady(),
			Required: r.GetRequireReady(), Restarts: r.GetRestarts(), LastError: r.GetLastError(), Off: r.GetSwitchedOff(), Exclusive: r.GetExclusive()}
		if n := r.GetLastStartUnixNanos(); n > 0 {
			i.LastStart = time.Unix(0, n)
		}
		infos = append(infos, i)
	}
	s.k.SetRemoteRunners(process, infos)
	return &kernelv1.Empty{}, nil
}

// wfStatus turns an error of the workflow port into a gRPC status.
func wfStatus(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sdk.ErrWorkflowNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, sdk.ErrNoWorkflowEngine):
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return toStatus(err)
}

// WorkflowStart starts a workflow on the kernel's engine, for a feature of the caller's process.
func (s *socketServer) WorkflowStart(ctx context.Context, in *kernelv1.WorkflowStartRequest) (*kernelv1.WorkflowStartReply, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	started, err := s.k.Workflows().Start(ctx, in.GetName(), in.GetId(), in.GetInput())
	if err != nil {
		return nil, wfStatus(err)
	}
	return &kernelv1.WorkflowStartReply{Started: started}, nil
}

func (s *socketServer) WorkflowSignal(ctx context.Context, in *kernelv1.WorkflowSignalRequest) (*kernelv1.Empty, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, wfStatus(s.k.Workflows().Signal(ctx, in.GetId(), in.GetSignal(), in.GetBody()))
}

func (s *socketServer) WorkflowDescribe(ctx context.Context, in *kernelv1.WorkflowRef) (*kernelv1.WorkflowDescription, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil {
		return nil, err
	}
	i, err := s.k.Workflows().Describe(ctx, in.GetId())
	if err != nil {
		return nil, wfStatus(err)
	}
	d := &kernelv1.WorkflowDescription{Id: i.ID, Name: i.Name, Status: string(i.Status), Result: i.Result, Error: i.Error}
	if !i.Start.IsZero() {
		d.StartUnixNanos = i.Start.UnixNano()
	}
	if !i.End.IsZero() {
		d.EndUnixNanos = i.End.UnixNano()
	}
	return d, nil
}

func (s *socketServer) CacheGet(ctx context.Context, in *kernelv1.CacheKey) (*kernelv1.CacheValue, error) {
	k, err := s.keyHandle(ctx, in.GetFeature(), in.GetSpace())
	if err != nil {
		return nil, err
	}
	v, ok, err := k.Get(ctx, in.GetKey())
	if err != nil {
		return nil, toStatus(err)
	}
	return &kernelv1.CacheValue{Value: v, Ok: ok}, nil
}

func (s *socketServer) CacheSet(ctx context.Context, in *kernelv1.CacheSetRequest) (*kernelv1.Empty, error) {
	k, err := s.keyHandle(ctx, in.GetFeature(), in.GetSpace())
	if err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, toStatus(k.Set(ctx, in.GetKey(), in.GetValue()))
}

func (s *socketServer) CacheDelete(ctx context.Context, in *kernelv1.CacheKey) (*kernelv1.Empty, error) {
	k, err := s.keyHandle(ctx, in.GetFeature(), in.GetSpace())
	if err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, toStatus(k.Delete(ctx, in.GetKey()))
}

// keyHandle returns the kernel's handle for a space the feature declared. The
// kernel's Key panics for an undeclared space, so that becomes an error here.
func (s *socketServer) keyHandle(ctx context.Context, feature, space string) (kh sdk.KeyHandle, err error) {
	h, err := s.hostFor(ctx, feature)
	if err != nil {
		return nil, err
	}
	defer func() {
		if p := recover(); p != nil {
			kh, err = nil, status.Errorf(codes.InvalidArgument, "%v", p)
		}
	}()
	return h.Key(space), nil
}

func (s *socketServer) Publish(ctx context.Context, in *kernelv1.PublishRequest) (*kernelv1.Empty, error) {
	h, err := s.hostFor(ctx, in.GetFeature())
	if err != nil {
		return nil, err
	}
	return &kernelv1.Empty{}, toStatus(h.Bus().Publish(ctx, sdk.Event{Topic: in.GetTopic(), Payload: in.GetPayload()}))
}
