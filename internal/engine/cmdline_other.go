//go:build !linux

package engine

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// commandLine returns the program and arguments a process was started with, as split by spaces.
func commandLine(pid int) ([]string, error) {
	out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, fmt.Errorf("reading the command line of process %d: %w", pid, err)
	}
	return strings.Fields(string(out)), nil
}
