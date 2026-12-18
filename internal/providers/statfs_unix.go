//go:build !windows

package providers

import "syscall"

type fsStat struct {
	Free  int64
	Total int64
	Used  int64
}

func statFS(dir string) (fsStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return fsStat{}, err
	}
	total := int64(st.Blocks) * int64(st.Bsize)
	free := int64(st.Bavail) * int64(st.Bsize)
	return fsStat{Free: free, Total: total, Used: total - free}, nil
}
