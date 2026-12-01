//go:build linux

package engine

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// commandLine returns the program and arguments a process was started with.
func commandLine(pid int) ([]string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, fmt.Errorf("reading the command line of process %d: %w", pid, err)
	}
	return strings.Split(strings.TrimRight(string(data), "\x00"), "\x00"), nil
}
