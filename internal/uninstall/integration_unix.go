//go:build !windows

package uninstall

// removeRegistry is a no-op on non-Windows platforms.
func removeRegistry(_, _ string) error { return nil }

// removeCredential is a no-op because the credential vault lives inside the
// SkyFiles data root on Unix (no external keychain entries are created).
func removeCredential(_ string) error { return nil }
