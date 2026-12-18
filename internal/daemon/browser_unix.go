//go:build !windows

package daemon

import (
	"os/exec"
	"runtime"
)

// openSystemBrowser opens a URL in the user's default browser. It is only used
// to hand an OAuth authorization URL to the system browser; failures are
// non-fatal because the UI can also display the URL.
func openSystemBrowser(rawURL string) error {
	cmdName := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmdName = "open"
	}
	if _, err := exec.LookPath(cmdName); err != nil {
		return err
	}
	cmd := exec.Command(cmdName, rawURL)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
