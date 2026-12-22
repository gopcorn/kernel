// kernel/logfile_other.go

//go:build !unix

package kernel

import "os"

// fileID has no device and inode to give on this system.
func fileID(os.FileInfo) string { return "" }
