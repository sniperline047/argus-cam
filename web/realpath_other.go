//go:build !darwin && !linux

package web

import (
	"errors"
	"os"
)

// openedPath is not available here, so the development folder serves nothing on this system.
func openedPath(*os.File) (string, error) {
	return "", errors.New("cannot check where an opened file lives on this system")
}
