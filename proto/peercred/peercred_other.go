// proto/peercred/peercred_other.go

//go:build !linux

package peercred

import (
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// New has no peer check off Linux. Only the socket file's permissions (0600)
// and its folder protect you, so use this for development only.
func New() credentials.TransportCredentials { return insecure.NewCredentials() }

// NewAllowing has no peer check off Linux, like New.
func NewAllowing(...uint32) credentials.TransportCredentials { return insecure.NewCredentials() }
