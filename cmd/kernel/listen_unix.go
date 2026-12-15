// cmd/kernel/listen_unix.go

//go:build !windows

package main

import (
	"net"
	"syscall"
)

// listenPrivate listens on a Unix socket that is never visible with wider
// permissions than 0600. net.Listen makes the file with the process umask, and
// a chmod afterwards leaves a short time when another user could connect. The
// umask is set only for the Listen call, at startup, before the kernel serves.
func listenPrivate(path string) (net.Listener, error) {
	old := syscall.Umask(0o177) // 0777 &^ 0177 = 0600
	defer syscall.Umask(old)
	return net.Listen("unix", path)
}
