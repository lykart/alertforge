//go:build !js

package storage

import (
	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

// Leave space for operational writes. This is a soft floor, not a filesystem quota.
func hasBufferSpace(dir string, size int64) bool {
	const reserve = 16 << 20
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return false
	}
	return uint64(stat.Bavail)*uint64(stat.Bsize) >= uint64(size)+reserve
}
