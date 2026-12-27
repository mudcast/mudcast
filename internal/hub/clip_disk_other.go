//go:build !unix

package hub

// availableDiskBytes reports free bytes on the filesystem holding dir. On
// platforms without statfs support the low-disk guard is skipped.
func availableDiskBytes(dir string) (int64, bool) {
	return 0, false
}
