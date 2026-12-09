// proto/peercred/peercred_linux.go

//go:build linux

// Package peercred checks who is on the other end of a Unix socket.
package peercred

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/credentials"
)

// New returns server credentials that accept a connection only from a process
// run by the same user as this one.
func New() credentials.TransportCredentials { return creds{} }

// NewAllowing is like New, and also accepts processes of these user IDs.
func NewAllowing(uids ...uint32) credentials.TransportCredentials {
	allow := map[uint32]bool{}
	for _, u := range uids {
		allow[u] = true
	}
	return creds{allow: allow}
}

type creds struct{ allow map[uint32]bool }

func (c creds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, nil, errors.New("peercred: not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	var cred *unix.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) {
		cred, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, nil, err
	}
	if serr != nil {
		return nil, nil, serr
	}
	if int(cred.Uid) != os.Getuid() && !c.allow[cred.Uid] {
		return nil, nil, fmt.Errorf("peercred: peer user %d is not allowed", cred.Uid)
	}
	return conn, info{}, nil
}

// The server never dials, so the client side is an error.
func (creds) ClientHandshake(context.Context, string, net.Conn) (net.Conn, credentials.AuthInfo, error) {
	return nil, nil, errors.New("peercred: server side only")
}

func (creds) Info() credentials.ProtocolInfo {
	return credentials.ProtocolInfo{SecurityProtocol: "peercred"}
}
func (c creds) Clone() credentials.TransportCredentials { return c }
func (creds) OverrideServerName(string) error           { return nil }

type info struct{}

func (info) AuthType() string { return "peercred" }
