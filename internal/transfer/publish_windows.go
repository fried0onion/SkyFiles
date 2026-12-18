//go:build windows

package transfer

import (
	"errors"
	"syscall"
)

// isCrossDevice reports whether err is the Windows ERROR_NOT_SAME_DEVICE (17)
// rename failure used to trigger the copy-through-destination publish fallback.
func isCrossDevice(err error) bool {
	// Win32 ERROR_NOT_SAME_DEVICE (17).
	return errors.Is(err, syscall.Errno(17))
}
