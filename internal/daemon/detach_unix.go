//go:build !windows

package daemon

import "syscall"

// detachedProcAttr starts the daemon in its own session so it survives the
// parent process exiting and does not receive terminal signals.
func detachedProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
