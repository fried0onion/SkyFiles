package paths

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
)

// WriteFileAtomic writes data to target by creating a temporary file inside
// the SkyFiles data root (never the OS temp dir), syncing and renaming it.
func WriteFileAtomic(l Layout, target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(l.Tmp, 0o700); err != nil {
		return err
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(l.Tmp, "."+filepath.Base(target)+"-"+hex.EncodeToString(rnd[:])+".tmp")
	f, err := OpenPrivate(tmp)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil && os.PathSeparator != '\\' {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		// Windows cannot replace an existing file with os.Rename.
		if removeErr := os.Remove(target); removeErr == nil {
			if err2 := os.Rename(tmp, target); err2 == nil {
				cleanup = false
				return nil
			}
		}
		return err
	}
	cleanup = false
	return nil
}

// OpenPrivate creates a new file with owner-only permissions.
func OpenPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
}
