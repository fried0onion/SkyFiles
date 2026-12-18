//go:build windows

package daemon

import "os/exec"

// openSystemBrowser opens a URL in the user's default browser via rundll32.
// Failures are non-fatal because the UI can also display the authorization URL.
func openSystemBrowser(rawURL string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
