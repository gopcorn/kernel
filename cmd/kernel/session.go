// cmd/kernel/session.go

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/gopcorn/kernel/sdk"
)

// sessionKey is the metadata key that carries the session of a features process.
const sessionKey = "x-kernel-session"

// joinSession adds a feature to the session of the caller, or opens a new
// session for a caller that has none.
//
// A feature that another session owns is refused, except in one case: the
// kernel has started, and the new process replaces the old one. That is when it
// listens on the same socket as the old process (the same place, redeployed),
// or when the old process cannot be reached any more. The feature then moves to
// the new session.
func (s *socketServer) joinSession(ctx context.Context, feature, featuresSocket string, started bool) (string, error) {
	s.smu.Lock()
	defer s.smu.Unlock()
	if s.sessions == nil {
		s.sessions, s.owner, s.socketOf = map[string]map[string]bool{}, map[string]string{}, map[string]string{}
	}
	id := sessionFrom(ctx)
	fresh := false
	if id == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return "", status.Error(codes.Internal, "cannot make a session")
		}
		id = hex.EncodeToString(b)
		fresh = true
	} else if s.sessions[id] == nil {
		return "", status.Error(codes.Unauthenticated, "unknown session")
	}
	if o, taken := s.owner[feature]; taken && o != id {
		if !started || !(s.socketOf[feature] == featuresSocket || !reachable(s.socketOf[feature])) {
			return "", status.Errorf(codes.AlreadyExists, "feature %s is already registered by another process that is running", feature)
		}
		delete(s.sessions[o], feature) // the new process takes the feature over
	}
	if fresh {
		s.sessions[id] = map[string]bool{}
	}
	s.sessions[id][feature] = true
	s.owner[feature] = id
	s.socketOf[feature] = featuresSocket
	return id, nil
}

// reachable says whether a process listens on a Unix socket.
func reachable(path string) bool {
	c, err := net.DialTimeout("unix", path, 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func sessionFrom(ctx context.Context) string {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(sessionKey); len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// sessionOf checks that the call carries a session that the kernel issued.
func (s *socketServer) sessionOf(ctx context.Context) (string, error) {
	id := sessionFrom(ctx)
	if id == "" {
		return "", status.Error(codes.FailedPrecondition, "the features process sent no session: upgrade its client module to a version that supports sessions")
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	if s.sessions[id] == nil {
		return "", status.Error(codes.Unauthenticated, "unknown session: restart the features process")
	}
	return id, nil
}

// authorize lets a call act for a feature only if its session said hello for it.
func (s *socketServer) authorize(ctx context.Context, feature string) error {
	id, err := s.sessionOf(ctx)
	if err != nil {
		return err
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	if !s.sessions[id][feature] {
		return status.Errorf(codes.PermissionDenied, "this process did not register feature %q", feature)
	}
	return nil
}

// hostFor finds the host of a feature after authorize says that the caller owns it.
func (s *socketServer) hostFor(ctx context.Context, feature string) (sdk.Host, error) {
	if err := s.authorize(ctx, feature); err != nil {
		return nil, err
	}
	return s.host(feature)
}
