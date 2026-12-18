//go:build windows

package uninstall

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// removeRegistry removes HKCU registry values/keys recorded in the manifest.
// location is either "HKCU\\Software\\..." (key) or "HKCU\\Software\\...\\Run"
// with detail set to the value name to delete.
func removeRegistry(location, detail string) error {
	const prefix = `HKCU\`
	if !strings.HasPrefix(location, prefix) {
		return nil
	}
	path := strings.TrimPrefix(location, prefix)
	if detail != "" {
		k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return err
		}
		defer k.Close()
		if err := k.DeleteValue(detail); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// removeCredential removes a Windows Credential Manager entry if one was used.
func removeCredential(target string) error {
	if target == "" {
		return nil
	}
	// The current implementation stores credentials only inside the data root
	// (%LOCALAPPDATA%\SkyFiles\secrets), so there are no WinCred entries to
	// remove. Keep this hook for future keychain-backed builds.
	return nil
}
