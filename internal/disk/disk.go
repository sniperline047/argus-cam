// Package disk reports free space on the drive holding a folder.
package disk

import (
	"fmt"
	"syscall"
)

// Free returns how many bytes the app may still write on the drive holding path.
func Free(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("checking free space at %s: %w", path, err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// Total returns the size of the drive holding path.
func Total(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("checking the drive size at %s: %w", path, err)
	}
	return uint64(st.Blocks) * uint64(st.Bsize), nil
}
