// cmd/kernel/listen_unix_test.go

//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The socket file is made with mode 0600 from the start, whatever the umask of
// the process, and the umask is put back afterwards.
func TestListenPrivateMakesAPrivateSocket(t *testing.T) {
	dir := shortDir(t)
	old := syscall.Umask(0) // the widest case: a process that would make files 0777
	defer syscall.Umask(old)

	path := filepath.Join(dir, "k.sock")
	lis, err := listenPrivate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("the socket was made with mode %o before any chmod; want 600", perm)
	}
	if got := syscall.Umask(0); got != 0 {
		t.Fatalf("the umask was left at %o; want 0", got)
	}
}
