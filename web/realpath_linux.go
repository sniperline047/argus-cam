//go:build linux

package web

import (
	"os"
	"strconv"
)

// openedPath returns the real path of an open file as the system sees it, after every link was resolved.
func openedPath(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(f.Fd()), 10))
}
