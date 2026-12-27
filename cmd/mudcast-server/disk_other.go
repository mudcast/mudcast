//go:build !unix

package main

// diskAvailableBytes reports free and total bytes on the filesystem holding
// dir. On platforms without statfs support the operator metrics omit disk
// headroom.
func diskAvailableBytes(dir string) (free, total int64, ok bool) {
	return 0, 0, false
}
