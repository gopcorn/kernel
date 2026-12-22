// kernel/logfile_unix.go

//go:build unix

package kernel

import (
	"fmt"
	"os"
	"syscall"
)

// fileID is "<device>:<inode>" of the file, so that a caller sees a rotation.
func fileID(st os.FileInfo) string {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", s.Dev, s.Ino)
	}
	return ""
}
