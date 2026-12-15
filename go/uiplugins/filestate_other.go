//go:build !linux

package uiplugins

import "io/fs"

// fileIdentity is only known on Linux, where PacketFence runs: elsewhere
// (the tests of a developer) a file is told by its size and modification
// time only
func fileIdentity(info fs.FileInfo) (inode uint64, ctime int64) {
	return 0, 0
}
