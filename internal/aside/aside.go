// Package aside keeps damaged files out of the way: it moves one aside under a dated name and keeps only the
// newest few such copies, so they cannot pile up on an unattended phone.
package aside

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Keep is how many kept-aside copies of one file are left.
const Keep = 3

// Move renames path to <path>.damaged-<UTC time> and removes all but the newest Keep such copies. It returns the
// new name.
func Move(path string) (string, error) {
	to := path + ".damaged-" + time.Now().UTC().Format("20060102T150405.000Z")
	if err := os.Rename(path, to); err != nil {
		return "", fmt.Errorf("keeping the damaged file aside: %w", err)
	}
	Tidy(path)
	return to, nil
}

// Tidy removes all but the newest Keep copies of path kept aside.
func Tidy(path string) {
	copies, _ := filepath.Glob(path + ".damaged-*")
	if len(copies) <= Keep {
		return
	}
	slices.Sort(copies)
	for _, old := range copies[:len(copies)-Keep] {
		if info, err := os.Lstat(old); err == nil && info.Mode().IsRegular() {
			_ = os.Remove(old)
		}
	}
}
