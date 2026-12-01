//go:build darwin

package web

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// openedPath returns the real path of an open file as the system sees it, after every link was resolved.
func openedPath(f *os.File) (string, error) {
	var buf [1024]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	i := bytes.IndexByte(buf[:], 0)
	if i < 0 {
		return "", errors.New("path too long")
	}
	return string(buf[:i]), nil
}
