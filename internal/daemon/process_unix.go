//go:build !windows

package daemon

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// processAlive reports whether pid refers to a live, non-zombie process.
// A daemon auto-spawned by this process becomes a zombie when it exits
// (nobody waits for it), and a bare signal-0 probe still succeeds on a
// zombie — so first try to reap it with wait4 WNOHANG, then fall back to
// /proc state (Linux) and a signal-0 probe for processes that are not our
// children (e.g. a daemon started from a terminal).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	var ws syscall.WaitStatus
	if wpid, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); err == nil {
		// wpid == pid: reaped, it has exited. wpid == 0: still running.
		return wpid == 0
	}
	// Not our child (ECHILD) or already reaped elsewhere: consult /proc.
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// Format: pid (comm) state ... — comm may contain spaces/parens,
		// so take the field after the last ')'.
		s := string(data)
		if i := strings.LastIndex(s, ")"); i >= 0 && i+2 < len(s) {
			return s[i+2] != 'Z'
		}
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
