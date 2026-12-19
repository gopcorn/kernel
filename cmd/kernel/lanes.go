// cmd/kernel/lanes.go

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
)

// lanesPerProcess is how many streams the kernel keeps to one features process.
// More than one spreads the load over more HTTP/2 flow-control windows.
const lanesPerProcess = 4

// invoker sends Invoke calls to one features process. It uses long-lived
// streams (InvokeStream), so that a call does not pay for a new stream. If the
// process does not have InvokeStream (an older client), it uses unary Invoke.
type invoker struct {
	client kernelv1.FeaturesClient
	conn   *grpc.ClientConn // for the readiness check

	lanes    [lanesPerProcess]atomic.Pointer[lane]
	next     atomic.Uint32
	ids      atomic.Uint64
	unary    atomic.Bool // set when the process has no InvokeStream
	openLock sync.Mutex
}

func newInvoker(conn *grpc.ClientConn) *invoker {
	return &invoker{client: kernelv1.NewFeaturesClient(conn), conn: conn}
}

// lane is one stream and the calls that wait on it.
type lane struct {
	stream kernelv1.Features_InvokeStreamClient
	cancel context.CancelFunc

	sendMu  sync.Mutex
	mu      sync.Mutex
	pending map[uint64]chan *kernelv1.InvokeStreamReply
	dead    error
}

func (l *lane) fail(err error) {
	l.mu.Lock()
	if l.dead == nil {
		l.dead = err
	}
	for id, ch := range l.pending {
		close(ch) // the waiting call sees a closed channel and reads l.dead
		delete(l.pending, id)
	}
	l.mu.Unlock()
	l.cancel()
}

func (l *lane) read() {
	for {
		out, err := l.stream.Recv()
		if err != nil {
			l.fail(err)
			return
		}
		l.mu.Lock()
		ch := l.pending[out.GetId()]
		delete(l.pending, out.GetId())
		l.mu.Unlock()
		if ch != nil {
			ch <- out // the channel holds one value, so this does not block
		}
	}
}

// open makes a new lane, or says that the process has no InvokeStream.
func (iv *invoker) open(slot int) (*lane, error) {
	iv.openLock.Lock()
	defer iv.openLock.Unlock()
	if l := iv.lanes[slot].Load(); l != nil && l.dead == nil {
		return l, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := iv.client.InvokeStream(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	l := &lane{stream: st, cancel: cancel, pending: map[uint64]chan *kernelv1.InvokeStreamReply{}}
	go l.read()
	iv.lanes[slot].Store(l)
	return l, nil
}

func (l *lane) alive() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dead == nil
}

// Invoke makes one call and waits for its reply.
func (iv *invoker) Invoke(ctx context.Context, in *kernelv1.InvokeRequest) (*kernelv1.Reply, error) {
	if iv.unary.Load() {
		return iv.client.Invoke(ctx, in)
	}
	slot := int(iv.next.Add(1) % lanesPerProcess)
	l := iv.lanes[slot].Load()
	if l == nil || !l.alive() {
		var err error
		if l, err = iv.open(slot); err != nil {
			return nil, err
		}
	}
	id := iv.ids.Add(1)
	ch := make(chan *kernelv1.InvokeStreamReply, 1)
	l.mu.Lock()
	if l.dead != nil {
		err := l.dead
		l.mu.Unlock()
		return nil, err
	}
	l.pending[id] = ch
	l.mu.Unlock()

	l.sendMu.Lock()
	err := l.stream.Send(&kernelv1.InvokeStreamRequest{Id: id, Call: in})
	l.sendMu.Unlock()
	if err != nil {
		l.fail(err)
		return nil, err
	}
	select {
	case out, ok := <-ch:
		if !ok {
			l.mu.Lock()
			err := l.dead
			l.mu.Unlock()
			if status.Code(err) == codes.Unimplemented { // an older client: use unary Invoke from now on
				iv.unary.Store(true)
				return iv.client.Invoke(ctx, in)
			}
			if err == nil {
				err = errors.New("the stream to the features process closed")
			}
			return nil, err
		}
		if out.GetErrorCode() != 0 {
			return nil, status.Error(codes.Code(out.GetErrorCode()), out.GetError())
		}
		return out.GetReply(), nil
	case <-ctx.Done():
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		l.sendMu.Lock()
		_ = l.stream.Send(&kernelv1.InvokeStreamRequest{Id: id, Cancel: true}) // the handler stops too
		l.sendMu.Unlock()
		return nil, ctx.Err()
	}
}

// reachable reports whether the features process answers on its socket. It
// starts a connection if there is none, and waits for it until ctx ends.
func (iv *invoker) reachable(ctx context.Context) error {
	if iv.conn == nil {
		return nil
	}
	iv.conn.Connect()
	for {
		switch st := iv.conn.GetState(); st {
		case connectivity.Ready:
			return nil
		case connectivity.TransientFailure, connectivity.Shutdown:
			return fmt.Errorf("the features process is not reachable (%s)", st)
		default: // Idle or Connecting: wait for the next change
			if !iv.conn.WaitForStateChange(ctx, st) {
				return fmt.Errorf("the features process did not answer in time (%s)", st)
			}
		}
	}
}
