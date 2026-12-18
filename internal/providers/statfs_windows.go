//go:build windows

package providers

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type fsStat struct {
	Free  int64
	Total int64
	Used  int64
}

func statFS(dir string) (fsStat, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return fsStat{}, err
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil {
		return fsStat{}, err
	}
	_ = unsafe.Sizeof(p)
	return fsStat{Free: int64(freeAvail), Total: int64(total), Used: int64(total - totalFree)}, nil
}
