// client/session.go

package client

import (
	"context"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// sessionKey is the metadata key that carries the session that the kernel
// gave in its first hello reply.
const sessionKey = "x-kernel-session"

// secretKey carries the socket secret.
const secretKey = "x-kernel-socket-secret" // #nosec G101 -- the name of a metadata key

// session holds the session of this process. It is empty until the first hello
// is answered.
type session struct {
	id     atomic.Pointer[string]
	secret string // the socket secret, sent with every call; the kernel checks it in hello
}

func (s *session) set(id string) {
	if id != "" {
		s.id.Store(&id)
	}
}

// reset forgets the session: the kernel that issued it is gone.
func (s *session) reset() { s.id.Store(nil) }

func (s *session) with(ctx context.Context) context.Context {
	if s.secret != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, secretKey, s.secret)
	}
	if p := s.id.Load(); p != nil {
		return metadata.AppendToOutgoingContext(ctx, sessionKey, *p)
	}
	return ctx
}

// dialOptions makes every call to the kernel carry the session.
func (s *session) dialOptions() []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoker(s.with(ctx), method, req, reply, cc, opts...)
		}),
		grpc.WithChainStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return streamer(s.with(ctx), desc, cc, method, opts...)
		}),
	}
}
