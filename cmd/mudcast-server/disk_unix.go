//go:build unix

package main

import "syscall"

// diskAvailableBytes reports free (available to an unprivileged user) and
// total bytes on the filesystem holding dir, mirroring the hub's
// availableDiskBytes semantics. ok is false when unsupported.
func diskAvailableBytes(dir string) (free, total int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), true
}
