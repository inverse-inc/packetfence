//go:build linux

package uiplugins

import (
	"io/fs"
	"syscall"
)

// fileIdentity is the inode and the change time of a file: what tells a file
// moved in place of another one, or written in place, even with the same
// size and modification time (FileState)
func fileIdentity(info fs.FileInfo) (inode uint64, ctime int64) {
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		return sys.Ino, sys.Ctim.Nano()
	}
	return 0, 0
}
