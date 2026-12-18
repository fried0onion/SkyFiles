//go:build !windows

package transfer

import (
	"errors"
	"syscall"
)

// isCrossDevice reports whether err is the Unix EXDEV rename failure used to
// trigger the copy-through-destination publish fallback.
func isCrossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}
