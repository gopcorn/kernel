// client/client.go

// Package client runs sdk features in their own process and connects them to
// a kernel over a Unix socket.
package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/proto/limits"
	"github.com/gopcorn/kernel/proto/peercred"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// Config says where the two sockets are.
type Config struct {
	KernelSocket string // the kernel's socket: where to say hello and make calls
	OwnSocket    string // this process's socket: where the kernel sends Invoke
	Name         string // a name for this process in the admin API; the default is host:pid
	// SocketSecretFile is a file with the secret that the kernel asks for
	// (KERNEL_SOCKET_TOKEN_FILE on the kernel). Empty means no secret.
	SocketSecretFile string
	Log              *slog.Logger
	// FeatureConfig decodes a feature's own config section into into. Pass
	// cfg.Feature from kernel/config.Config (it takes the feature's name and
	// returns this function's shape), or nil when no feature reads config.
	FeatureConfig func(feature string) func(into any) error
	// Runners says how the features' Runners are restarted and stopped. The
	// zero value uses the defaults (restart on failure, 1s to 1m pause, 30s stop timeout).
	Runners runner.Config
	// Locker is the lock that exclusive runners (RunnerSpec.Exclusive) use across
	// several features processes: adapters/postgres.NewLocker or adapters/redis.NewLocker.
	// Nil means an exclusive runner fails at start, unless every instance is one process.
	Locker sdk.Locker
	// Workflows is the engine that runs the workflows that the features of
	// this process declare (adapters/temporal). Workflow code runs in the
	// process that declares it, so a process whose features call Host.Workflow
	// needs one. Without it, the features can still start and signal the
	// workflows of the kernel's own engine through Host.Workflows.
	Workflows sdk.WorkflowEngine
}

// Run starts the features, serves Invoke, says hello for each feature, and
// blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config, features ...sdk.Feature) error {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	sess := &session{}
	if cfg.SocketSecretFile != "" {
		b, err := os.ReadFile(cfg.SocketSecretFile)
		if err != nil {
			return fmt.Errorf("socket secret: %w", err)
		}
		sess.secret = strings.TrimSpace(string(b))
	}
	if cfg.Name == "" {
		host, _ := os.Hostname()
		cfg.Name = fmt.Sprintf("%s:%d", host, os.Getpid())
	}
	conn, err := grpc.NewClient("unix://"+cfg.KernelSocket, append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials()),
		// A kernel that restarts is back within seconds. Do not wait for the long default pause.
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.Config{BaseDelay: 100 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: 2 * time.Second}, MinConnectTimeout: time.Second}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(limits.MaxMessageBytes), grpc.MaxCallSendMsgSize(limits.MaxMessageBytes))}, sess.dialOptions()...)...)
	if err != nil {
		return err
	}
	defer conn.Close()
	kernel := kernelv1.NewKernelClient(conn)

	// 1. Run each feature's Init against a remote host, so we learn its operations.
	hosts := map[string]*host{}
	typed := newTypedRegistry(kernel)
	pipe := &atomic.Bool{}
	kernelWF := &atomic.Bool{}
	kernelLocks := &atomic.Bool{}
	for _, f := range features {
		h := &host{name: f.Name(), cfg: cfg.FeatureConfig, kernel: kernel, log: cfg.Log, ops: map[string]sdk.Op{}, typed: typed, pipe: pipe,
			declared: map[string]bool{}, subs: map[string][]sdk.EventHandler{}, engine: cfg.Workflows, kernelWorkflows: kernelWF}
		if v, ok := f.(sdk.Versioned); ok {
			h.version = v.Version()
		}
		hosts[f.Name()] = h
	}
	// Provide runs for every feature before any Init, as in the kernel.
	if err := provideAll(features, hosts); err != nil {
		return err
	}
	for _, f := range features {
		if err := initFeature(f, hosts[f.Name()]); err != nil {
			return err
		}
	}
	typed.sealed = true
	if err := typed.checkCycles(); err != nil {
		return err
	}
	wfUsed, err := declareWorkflows(cfg, features, hosts)
	if err != nil {
		return err
	}

	// 2. Serve Invoke on our own socket before anyone can send one.
	_ = os.Remove(cfg.OwnSocket)
	lis, err := net.Listen("unix", cfg.OwnSocket)
	if err != nil {
		return err
	}
	if err := os.Chmod(cfg.OwnSocket, 0o600); err != nil {
		lis.Close()
		return err
	}
	gs := grpc.NewServer(grpc.Creds(peercred.New()), grpc.MaxRecvMsgSize(limits.MaxMessageBytes), grpc.MaxSendMsgSize(limits.MaxMessageBytes))
	inv := &invoker{hosts: hosts, engine: cfg.Workflows}
	kernelv1.RegisterFeaturesServer(gs, inv)
	go func() {
		if err := gs.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			cfg.Log.Error("the features socket stopped; the kernel cannot call this process", "socket", cfg.OwnSocket, "err", err)
		}
	}()
	defer func() {
		// Let the calls that run finish, then stop. The kernel keeps long-lived
		// streams open, so GracefulStop would wait for them for ever.
		for deadline := time.Now().Add(5 * time.Second); inv.inflight.Load() > 0 && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
		gs.Stop()
	}()

	// 3. Say hello for each feature. WaitForReady waits until the kernel is up.
	hello := func(wait time.Duration) error {
		helloCtx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		for _, h := range hosts {
			req := &kernelv1.HelloRequest{
				Feature: h.name, FeaturesSocket: cfg.OwnSocket, Process: cfg.Name,
				KeySpaces: h.spaces, Migrations: h.migrations, ProcessFeatures: int32(len(hosts)), WorkflowEngine: cfg.Workflows != nil,
			}
			setHelloVersion(req, h.version)
			for topic := range h.subs {
				req.Subscriptions = append(req.Subscriptions, topic)
			}
			for _, op := range h.ops {
				req.Ops = append(req.Ops, &kernelv1.OpInfo{Name: op.Name, Access: int32(op.Access), Requires: op.Requires,
					Headers: op.Headers, Guards: guardSpecs(op.Guards)})
			}
			reply, err := kernel.Hello(helloCtx, req, grpc.WaitForReady(true))
			if err != nil {
				return fmt.Errorf("hello for %s: %w", h.name, err)
			}
			sess.set(reply.GetSession()) // the next hello and every later call carry it
			pipe.Store(slices.Contains(reply.GetEnforces(), "txpipe"))
			kernelWF.Store(slices.Contains(reply.GetEnforces(), "workflows"))
			kernelLocks.Store(slices.Contains(reply.GetEnforces(), "locks"))
			if err := checkEnforced(h.name, h.ops, reply.GetEnforces()); err != nil {
				return err
			}
			if typed.used() && !slices.Contains(reply.GetEnforces(), "enabled") {
				return fmt.Errorf("feature %s: typed calls need a kernel that reports which features are on; upgrade the kernel", h.name)
			}
			cfg.Log.Info("feature joined the kernel", "feature", h.name, "ops", len(h.ops))
		}
		return nil
	}

	// 4. If the kernel goes away and comes back, it knows nothing about us:
	// say hello again, with no session, until it accepts.
	// The watcher starts before the first hello, so it sees every change of the
	// connection, also one that happens at once after the hello.
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	go func() {
		state := conn.GetState()
		lost := false // the connection left Ready since the last hello
		for {
			if state == connectivity.Idle {
				conn.Connect()
			}
			if !conn.WaitForStateChange(wctx, state) {
				return
			}
			next := conn.GetState()
			if state == connectivity.Ready {
				// The connection left Ready. A fast kernel restart can bring it back to
				// Ready before this goroutine runs, so next can be Ready again. The new
				// kernel knows nothing about us in any case.
				cfg.Log.Warn("the kernel went away; waiting for it")
				sess.reset()
				lost = true
			}
			if lost && next == connectivity.Ready {
				for wctx.Err() == nil {
					if err := hello(10 * time.Second); err != nil {
						cfg.Log.Warn("could not join the kernel again", "err", err)
						sess.reset() // the session may belong to a kernel that is gone: start again without it
						select {
						case <-wctx.Done():
						case <-time.After(500 * time.Millisecond):
						}
						continue
					}
					lost = false
					break
				}
				next = conn.GetState()
				if next != connectivity.Ready { // went away again during the hello
					sess.reset()
					lost = true
				}
			}
			state = next
		}
	}()

	if err := hello(30 * time.Second); err != nil {
		return err
	}

	// 5. Start the runners of the features, now that every feature has joined.
	// They run in this process and stop when ctx is cancelled. The kernel shows
	// their state (see ReportRunners).
	sup := startRunners(ctx, cfg, kernel, features, wfUsed, kernelLocks.Load())
	<-ctx.Done()
	if sup != nil {
		stopCtx, stop := context.WithTimeout(context.Background(), 2*cfg.Runners.Defaults().StopTimeout)
		defer stop()
		if err := sup.Stop(stopCtx); err != nil {
			cfg.Log.Error("shutdown", "err", err)
		}
	}
	return nil
}

// initFeature runs Init and turns a panic (a feature using something that is
// not available yet, say) into an error that names the feature.
func initFeature(f sdk.Feature, h *host) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("feature %s: %v", f.Name(), p)
		}
	}()
	return f.Init(h)
}

// invoker answers the kernel's Invoke calls.
type invoker struct {
	kernelv1.UnimplementedFeaturesServer
	hosts    map[string]*host
	inflight atomic.Int64       // calls that run now, so a stop can wait for them
	engine   sdk.WorkflowEngine // the workflow engine of this process, or nil
}

func (s *invoker) Invoke(ctx context.Context, in *kernelv1.InvokeRequest) (*kernelv1.Reply, error) {
	s.inflight.Add(1)
	defer s.inflight.Add(-1)
	h, ok := s.hosts[in.GetFeature()]
	if !ok {
		return nil, status.Error(codes.NotFound, "no such feature in this process")
	}
	op, ok := h.ops[in.GetOp()]
	if !ok {
		return nil, status.Error(codes.NotFound, "no such operation")
	}
	r := sdk.Request{
		Feature: in.GetFeature(), Op: in.GetOp(), Key: in.GetKey(), Body: in.GetBody(),
		Caller: sdk.Caller{Kind: sdk.CallerKind(in.GetCallerKind()), Subject: in.GetCallerSubject(), Feature: in.GetCallerFeature(), Tenant: in.GetCallerTenant(),
			Scopes: sdk.Scopes(in.GetCallerScopes()...)},
	}
	forwarded := sdk.Headers(in.GetHeaders())
	for _, name := range op.Headers { // the handler sees only what the op listed
		if v, ok := forwarded[name]; ok {
			if r.Headers == nil {
				r.Headers = sdk.Headers{}
			}
			r.Headers[name] = v
		}
	}
	ctx = withTrace(ctx, in.GetTraceparent(), in.GetTracestate())
	res := guarded(ctx, op, r, forwarded, in.GetRemoteAddr())
	return &kernelv1.Reply{Status: int32(res.Status), Body: res.Body}, nil
}

// InvokeStream serves many Invoke calls on one stream. Each call runs on its own
// goroutine. The kernel can cancel a call by its id.
func (s *invoker) InvokeStream(stream kernelv1.Features_InvokeStreamServer) error {
	var sendMu, cancelMu sync.Mutex
	cancels := map[uint64]context.CancelFunc{}
	defer func() {
		cancelMu.Lock()
		for _, c := range cancels {
			c()
		}
		cancelMu.Unlock()
	}()
	for {
		in, err := stream.Recv()
		if err != nil {
			return nil // the kernel closed the stream, or it broke: the calls are cancelled above
		}
		id := in.GetId()
		if in.GetCancel() {
			cancelMu.Lock()
			if c := cancels[id]; c != nil {
				c()
			}
			cancelMu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(stream.Context())
		cancelMu.Lock()
		cancels[id] = cancel
		cancelMu.Unlock()
		go func() {
			defer func() {
				cancelMu.Lock()
				delete(cancels, id)
				cancelMu.Unlock()
				cancel()
			}()
			out := &kernelv1.InvokeStreamReply{Id: id}
			reply, err := s.Invoke(ctx, in.GetCall())
			if err != nil {
				st, _ := status.FromError(err)
				out.ErrorCode, out.Error = int32(st.Code()), st.Message()
			} else {
				out.Reply = reply
			}
			sendMu.Lock()
			_ = stream.Send(out)
			sendMu.Unlock()
		}()
	}
}

// Event delivers a bus event to the feature's handlers for that topic. Any
// handler error is returned, so the kernel's bus can retry.
func (s *invoker) Event(ctx context.Context, in *kernelv1.EventRequest) (*kernelv1.Empty, error) {
	h, ok := s.hosts[in.GetFeature()]
	if !ok {
		return nil, status.Error(codes.NotFound, "no such feature in this process")
	}
	for _, fn := range h.subs[in.GetTopic()] {
		if err := fn(ctx, sdk.Event{Topic: in.GetTopic(), Payload: in.GetPayload()}); err != nil {
			return nil, status.Error(codes.Unknown, err.Error())
		}
	}
	return &kernelv1.Empty{}, nil
}

// safely runs a handler and turns a panic into a 500, as the kernel does.
// guarded runs the op's custom guards, then the handler. Built-in guards ran
// in the kernel, which holds their secrets. Calls from other features skip
// guards, as they do in the kernel.
func guarded(ctx context.Context, op sdk.Op, r sdk.Request, headers sdk.Headers, remote string) (res sdk.Response) {
	if r.Caller.Kind != sdk.FromFeature {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("guard panicked", "feature", r.Feature, "op", r.Op, "panic", p)
				res = sdk.Fail(500, "internal", "internal error")
			}
		}()
		now := time.Now()
		for i, g := range op.Guards {
			if g.Builtin() {
				continue
			}
			// A custom guard sees only its own and the op's listed headers.
			gr := sdk.GuardRequest{Feature: r.Feature, Op: r.Op, Headers: pick(headers, op.GuardSees(i)), Body: r.Body,
				RemoteAddr: remote, Caller: r.Caller, Time: now}
			check, err := g.Prepare(nil) // a custom guard reads no secret through the host
			if err == nil {
				err = check(ctx, gr)
			}
			if err != nil {
				slog.Debug("guard refused the request", "feature", r.Feature, "op", r.Op, "reason", err.Error())
				return sdk.Fail(401, "guard_failed", "the request could not be verified")
			}
		}
	}
	return safely(ctx, op, r)
}

// pick copies the named headers that have a value.
func pick(h sdk.Headers, names []string) sdk.Headers {
	var out sdk.Headers
	for _, n := range names {
		if v, ok := h[n]; ok {
			if out == nil {
				out = sdk.Headers{}
			}
			out[n] = v
		}
	}
	return out
}

// checkEnforced refuses to run a feature whose ops declare Requires, Headers
// or Guards on a kernel that does not say it enforces them. An older kernel
// ignores those fields, which would leave the ops without their checks.
func checkEnforced(feature string, ops map[string]sdk.Op, enforces []string) error {
	has := map[string]bool{}
	for _, e := range enforces {
		has[e] = true
	}
	for _, op := range ops {
		for need, used := range map[string]bool{"requires": len(op.Requires) > 0, "headers": len(op.Headers) > 0, "guards": len(op.Guards) > 0,
			"signed_url": usesSignedURL(op)} {
			if used && !has[need] {
				return fmt.Errorf("feature %s: operation %s uses %s, but the kernel does not enforce it; upgrade the kernel", feature, op.Name, need)
			}
		}
	}
	return nil
}

// usesSignedURL reports whether an op has a SignedURL guard. A kernel that does
// not know the guard would refuse the hello, or worse, not check the URL.
func usesSignedURL(op sdk.Op) bool {
	for _, g := range op.Guards {
		if g.Spec().Kind == "signed_url" {
			return true
		}
	}
	return false
}

// guardSpecs turns an op's guards into data for the hello.
func guardSpecs(gs []sdk.Guard) []*kernelv1.GuardSpec {
	var out []*kernelv1.GuardSpec
	for _, g := range gs {
		s := g.Spec()
		out = append(out, &kernelv1.GuardSpec{Kind: s.Kind, Header: s.Header, Secret: string(s.Secret),
			TimestampHeader: s.TimestampHeader, WindowMillis: s.Window.Milliseconds(), Prefix: s.Prefix,
			Encoding: s.Encoding, Cidrs: s.CIDRs, Headers: s.Headers})
	}
	return out
}

func safely(ctx context.Context, op sdk.Op, r sdk.Request) (res sdk.Response) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("handler panicked", "feature", r.Feature, "op", r.Op, "panic", p)
			res = sdk.Fail(500, "internal", "internal error")
		}
	}()
	return op.Handle(ctx, r)
}
