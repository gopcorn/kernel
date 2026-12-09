// cmd/kernel/session.go

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/gopcorn/kernel/sdk"
)

// sessionKey is the metadata key that carries the session of a features process.
const sessionKey = "x-kernel-session"

// joinSession adds a feature to the session of the caller, or opens a new
// session for a caller that has none. A feature that another session already
// owns is refused: two processes cannot claim the same feature name.
func (s *socketServer) joinSession(ctx context.Context, feature string) (string, error) {
	s.smu.Lock()
	defer s.smu.Unlock()
	if s.sessions == nil {
		s.sessions, s.owner = map[string]map[string]bool{}, map[string]string{}
	}
	id := sessionFrom(ctx)
	if id == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return "", status.Error(codes.Internal, "cannot make a session")
		}
		id = hex.EncodeToString(b)
		s.sessions[id] = map[string]bool{}
	} else if s.sessions[id] == nil {
		return "", status.Error(codes.Unauthenticated, "unknown session")
	}
	if o, taken := s.owner[feature]; taken && o != id {
		return "", status.Errorf(codes.AlreadyExists, "feature %s is already registered by another process", feature)
	}
	s.sessions[id][feature] = true
	s.owner[feature] = id
	return id, nil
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
