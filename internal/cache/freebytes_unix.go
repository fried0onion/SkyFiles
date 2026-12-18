//go:build !windows

package cache

import "syscall"

func freeBytes(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	// Values may exceed int64 on some filesystems; clamp defensively.
	bsize := uint64(st.Bsize)
	blocks := uint64(st.Bavail)
	if bsize != 0 && blocks > (1<<63-1)/bsize {
		return 1<<63 - 1, nil
	}
	return int64(blocks * bsize), nil
}
