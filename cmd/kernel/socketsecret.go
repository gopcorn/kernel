// cmd/kernel/socketsecret.go

package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// socketSecretKey is the metadata key that carries the socket secret in a hello.
const socketSecretKey = "x-kernel-socket-secret" // #nosec G101 -- the name of a metadata key

// loadSocketSecret reads the secret from a file. A short secret is refused.
func loadSocketSecret(path string) ([]byte, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return nil, fmt.Errorf("KERNEL_SOCKET_TOKEN_FILE: %w", err)
	}
	b = []byte(strings.TrimSpace(string(b)))
	if len(b) < 16 {
		return nil, errors.New("KERNEL_SOCKET_TOKEN_FILE: the secret must have 16 characters or more")
	}
	return b, nil
}

// parseUIDs reads KERNEL_SOCKET_UIDS, a list of user IDs with commas between them.
func parseUIDs(v string) ([]uint32, error) {
	var out []uint32
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("KERNEL_SOCKET_UIDS: %q is not a user ID", p)
		}
		out = append(out, uint32(n))
	}
	return out, nil
}

// checkSecret refuses a hello that does not carry the socket secret. With no
// secret set, every hello passes.
func (s *socketServer) checkSecret(ctx context.Context) error {
	if len(s.secret) == 0 {
		return nil
	}
	var got string
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(socketSecretKey); len(v) > 0 {
			got = v[0]
		}
	}
	if subtle.ConstantTimeCompare([]byte(got), s.secret) != 1 {
		return status.Error(codes.Unauthenticated, "the features process did not send the right socket secret (KERNEL_SOCKET_TOKEN_FILE)")
	}
	return nil
}
