// cmd/kernel/listen_windows.go

//go:build windows

package main

import "net"

// listenPrivate has no umask to set on Windows; the caller still sets the mode.
func listenPrivate(path string) (net.Listener, error) { return net.Listen("unix", path) }
