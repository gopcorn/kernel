// cmd/kernel/socket.go

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/gopcorn/kernel/kernel"
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/proto/limits"
	"github.com/gopcorn/kernel/proto/peercred"
	"github.com/gopcorn/kernel/sdk"
)

// socketServer is the kernel's side of the socket.
type socketServer struct {
	kernelv1.UnimplementedKernelServer
	k       *kernel.Kernel
	hellos  chan remoteFeature
	started atomic.Bool // true once Start has run; later hellos are refused
	secret  []byte      // the socket secret; empty means none (KERNEL_SOCKET_TOKEN_FILE)

	mu    sync.RWMutex
	hosts map[string]sdk.Host // feature name -> the kernel's host for it, set in Init

	smu      sync.Mutex
	sessions map[string]map[string]bool // session -> the features it said hello for
	owner    map[string]string          // feature -> its session

	locksOnce sync.Once
	locks     *lockTable        // locks held for the exclusive runners of features processes
	socketOf  map[string]string // feature -> the socket of its process

	imu      sync.Mutex
	invokers map[string]*invoker // feature -> the calls to its process, for the readiness check
}

// Hello records a feature that wants to join. Start has not run yet, so main
// adds it with k.Use after enough hellos have arrived.
func (s *socketServer) Hello(ctx context.Context, in *kernelv1.HelloRequest) (*kernelv1.HelloReply, error) {
	if err := s.checkSecret(ctx); err != nil {
		return nil, err
	}
	started := s.started.Load()
	session, err := s.joinSession(ctx, in.GetFeature(), in.GetFeaturesSocket(), started)
	if err != nil {
		return nil, err
	}
	// NewClient does not connect yet; the first Invoke does.
	conn, err := grpc.NewClient("unix://"+in.GetFeaturesSocket(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(limits.MaxMessageBytes), grpc.MaxCallSendMsgSize(limits.MaxMessageBytes)))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	iv := newInvoker(conn)
	s.imu.Lock()
	if s.invokers == nil {
		s.invokers = map[string]*invoker{}
	}
	s.invokers[in.GetFeature()] = iv
	s.imu.Unlock()
	rf := remoteFeature{
		name: in.GetFeature(), version: helloVersion(in), inProcess: int(in.GetProcessFeatures()), process: in.GetProcess(), since: time.Now(),
		ops: in.GetOps(), features: iv,
		spaces: in.GetKeySpaces(), migrations: in.GetMigrations(), topics: in.GetSubscriptions(), owner: s,
	}
	register := func() {
		if in.GetWorkflowEngine() { // the process runs a workflow engine: the admin API reaches it through the socket
			name := in.GetProcess()
			if name == "" {
				name = in.GetFeaturesSocket()
			}
			s.k.SetRemoteWorkflows(name, newRemoteEngine(conn))
		}
	}
	// Tell the features process which checks this kernel enforces, so it can
	// refuse to run its ops unprotected on a kernel that does not.
	reply := &kernelv1.HelloReply{Enforces: []string{"requires", "headers", "guards", "sql", "enabled", "txpipe", "signed_url", "locks"}, Session: session}
	if s.k.HasWorkflows() {
		reply.Enforces = append(reply.Enforces, "workflows")
	}

	if started {
		// The kernel runs already: the feature joins it in place of the one of the same name.
		prev := s.currentHost(rf.name)
		if err := s.k.Replace(rf); err != nil {
			conn.Close()
			if prev != nil {
				s.setHost(rf.name, prev)
			}
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		register()
		return reply, nil
	}
	// Start has not run yet, so main adds it with k.Use after enough hellos have arrived.
	select {
	case s.hellos <- rf:
		register()
		return reply, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Call runs an operation for a remote feature, through Dispatch, so a call from
// another process gets exactly the checks a call from inside the kernel gets.
func (s *socketServer) Call(ctx context.Context, in *kernelv1.CallRequest) (*kernelv1.Reply, error) {
	if err := s.authorize(ctx, in.GetFromFeature()); err != nil { // a process may call only as its own features
		return nil, err
	}
	if in.GetTraceparent() != "" { // the call keeps the trace of the handler that made it
		h := http.Header{}
		h.Set("Traceparent", in.GetTraceparent())
		if in.GetTracestate() != "" {
			h.Set("Tracestate", in.GetTracestate())
		}
		ctx = s.k.Bridge().ExtractTrace(ctx, h)
	}
	res := s.k.Dispatch(ctx, sdk.Request{
		Feature: in.GetFeature(), Op: in.GetOp(), Key: in.GetKey(), Body: in.GetBody(),
		Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: in.GetFromFeature()},
	})
	return &kernelv1.Reply{Status: int32(res.Status), Body: res.Body}, nil
}

// remoteFeature is a feature that lives in another process. To the kernel it is
// an ordinary sdk.Feature whose operations forward to that process.
type remoteFeature struct {
	name      string
	version   string    // from sdk.Versioned in the features process, or ""
	inProcess int       // how many features the sending process has (0 from an older client)
	process   string    // the name of the features process, for the admin API
	since     time.Time // when it said hello
	ops       []*kernelv1.OpInfo
	features  *invoker // calls to the features process, on streams

	spaces     []*kernelv1.KeySpaceInfo
	migrations []*kernelv1.MigrationFile
	topics     []string
	owner      *socketServer
}

func (f remoteFeature) Name() string { return f.name }

// Meta tells the kernel which process runs the feature. The admin API shows it.
func (f remoteFeature) Meta() map[string]string {
	if f.process == "" {
		return nil
	}
	return map[string]string{"process": f.process, "since": f.since.UTC().Format(time.RFC3339)}
}

// Version makes the kernel show the version that the features process sent.
func (f remoteFeature) Version() string { return f.version }

func (f remoteFeature) Init(h sdk.Host) error {
	// Declare what the other process asked for, on the kernel's own scoped
	// host, so a remote feature gets exactly the limits an in-process one gets.
	if f.owner != nil {
		f.owner.setHost(f.name, h)
	}
	for _, ks := range f.spaces {
		h.Keys(sdk.KeySpace{Name: ks.GetName(), TTL: time.Duration(ks.GetTtlNanos()), Persistent: ks.GetPersistent()})
	}
	if len(f.migrations) > 0 {
		files := fstest.MapFS{}
		for _, m := range f.migrations {
			files[m.GetName()] = &fstest.MapFile{Data: m.GetContent()}
		}
		h.Schema(sdk.Schema{Migrations: files})
	}
	for _, topic := range f.topics {
		topic := topic
		h.Bus().Subscribe(topic, func(ctx context.Context, e sdk.Event) error {
			_, err := f.features.client.Event(ctx, &kernelv1.EventRequest{Feature: f.name, Topic: e.Topic, Payload: e.Payload})
			return err
		})
	}
	for _, o := range f.ops {
		h.Handle(sdk.Op{
			Name:     o.GetName(),
			Access:   sdk.Access(o.GetAccess()),
			Requires: o.GetRequires(), // checked by Handle like any in-process op
			Headers:  o.GetHeaders(),
			Guards:   guardsFrom(o.GetGuards()), // built-ins run here with the kernel's secrets
			Handle:   f.forward(o.GetName()),
		})
	}
	return nil
}

func (f remoteFeature) forward(op string) sdk.Handler {
	return func(ctx context.Context, r sdk.Request) sdk.Response {
		headers, remote := f.owner.k.Bridge().ForwardedRequest(ctx)
		if r.Caller.Kind == sdk.FromFeature { // a call from a feature carries no HTTP request
			headers, remote = nil, ""
		}
		var trace http.Header
		if f.owner.k.Bridge().TracingOn() {
			trace = http.Header{}
			f.owner.k.Bridge().InjectTrace(ctx, trace)
		}
		reply, err := f.features.Invoke(ctx, &kernelv1.InvokeRequest{
			Feature: f.name, Op: op, Key: r.Key, Body: r.Body,
			CallerKind: int32(r.Caller.Kind), CallerSubject: r.Caller.Subject, CallerFeature: r.Caller.Feature, CallerTenant: r.Caller.Tenant,
			CallerScopes: r.Caller.Scopes.List(),
			Headers:      headers, RemoteAddr: remote, // for guards that run in the features process
			Traceparent: trace.Get("Traceparent"), Tracestate: trace.Get("Tracestate"),
		})
		if err != nil {
			// The other process is down, or the connection broke. Say so plainly.
			return sdk.Fail(503, "unavailable", "the feature process is not reachable")
		}
		return sdk.Response{Status: int(reply.GetStatus()), Body: reply.GetBody()}
	}
}

// listenSocket starts the kernel's gRPC server on a Unix socket.
func listenSocket(path string, s *socketServer, log *slog.Logger, allowUIDs ...uint32) (*grpc.Server, error) {
	_ = os.Remove(path)             // a leftover file from a run that crashed
	lis, err := listenPrivate(path) // made 0600 from the start, so there is no moment with wider rights
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		lis.Close()
		return nil, err
	}
	gs := grpc.NewServer(grpc.Creds(peercred.NewAllowing(allowUIDs...)), grpc.MaxRecvMsgSize(limits.MaxMessageBytes), grpc.MaxSendMsgSize(limits.MaxMessageBytes))
	kernelv1.RegisterKernelServer(gs, s)
	go func() {
		if err := gs.Serve(lis); err != nil {
			log.Error("socket server", "err", err)
		}
	}()
	return gs, nil
}

// awaitFeatures waits until n features have said hello, adds each to the
// kernel, and then refuses further hellos.
//
// With n == 0 the kernel waits for one features process: the first hello says
// how many features that process has, and the kernel waits for all of them.
func awaitFeatures(ctx context.Context, k *kernel.Kernel, s *socketServer, n int, wait time.Duration) error {
	timeout := time.After(wait)
	for i := 0; n == 0 || i < n; i++ {
		select {
		case rf := <-s.hellos:
			if n == 0 {
				n = max(rf.inProcess, 1) // an older client does not say: expect one
			}
			if err := k.Use(rf); err != nil {
				return err
			}
		case <-timeout:
			if n == 0 {
				return fmt.Errorf("no features process said hello within %s", wait)
			}
			return fmt.Errorf("only %d of %d features said hello within %s", i, n, wait)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.started.Store(true)
	return nil
}

// guardsFrom rebuilds guards sent in a hello. A "custom" guard has no
// function here: the kernel passes it, and the features process runs it.
func guardsFrom(specs []*kernelv1.GuardSpec) []sdk.Guard {
	var out []sdk.Guard
	for _, s := range specs {
		out = append(out, sdk.GuardFromSpec(sdk.GuardSpec{Kind: s.GetKind(), Header: s.GetHeader(),
			Secret: sdk.Secret(s.GetSecret()), TimestampHeader: s.GetTimestampHeader(),
			Window: time.Duration(s.GetWindowMillis()) * time.Millisecond, Prefix: s.GetPrefix(),
			Encoding: s.GetEncoding(), CIDRs: s.GetCidrs(), Headers: s.GetHeaders()}))
	}
	return out
}

// checkReachable is the readiness check "features": every features process that
// has said hello must answer on its socket. A kernel whose features process has
// died cannot serve its calls, so a load balancer should send the traffic to
// another instance.
func (s *socketServer) checkReachable(ctx context.Context) error {
	s.imu.Lock()
	ivs := make(map[string]*invoker, len(s.invokers))
	for name, iv := range s.invokers {
		ivs[name] = iv
	}
	s.imu.Unlock()
	if len(ivs) == 0 {
		return errors.New("no features process has joined")
	}
	var bad []string
	for name, iv := range ivs {
		if err := iv.reachable(ctx); err != nil {
			bad = append(bad, name)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("features not reachable: %s", strings.Join(bad, ", "))
	}
	return nil
}
