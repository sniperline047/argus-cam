//go:build !linux

package engine

import "syscall"

// childAttrs has nothing to add where the kernel cannot stop a child when its parent dies; StopOrphan covers that.
func childAttrs() *syscall.SysProcAttr { return nil }
