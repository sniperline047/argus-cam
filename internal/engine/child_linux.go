//go:build linux

package engine

import "syscall"

// childAttrs asks the kernel to stop the engine when the app dies, even by kill -9. The kernel ties this to the
// thread that started the child, so Start starts and waits for it on one locked OS thread that lives as long as it.
func childAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
