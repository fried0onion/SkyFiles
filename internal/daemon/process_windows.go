//go:build windows

package daemon

import "golang.org/x/sys/windows"

// processAlive reports whether pid refers to a live process, using a
// zero-timeout wait on a SYNCHRONIZE handle (WAIT_TIMEOUT means running).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	r, err := windows.WaitForSingleObject(h, 0)
	return err == nil && r == uint32(windows.WAIT_TIMEOUT)
}
