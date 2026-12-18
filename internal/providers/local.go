package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

func init() {
	Register(Registration{
		Spec: model.ProviderSpec{
			ID:          "local",
			Name:        "Local or NAS folder",
			Description: "Bring a folder from this computer, an external drive, or a mounted network share into SkyFiles.",
			Color:       "#64748B",
			Glyph:       "folder",
			Fields: []model.FieldSpec{
				{Key: "root", Label: "Folder path", Type: "path", Required: true, Placeholder: "/Users/you/Documents or D:\\Files", Help: "The folder SkyFiles will expose in your unified files view."},
			},
		},
		New: newLocalProvider,
	})
}

// LocalProvider exposes a directory on the local machine or a mounted
// network share as a SkyFiles provider rooted at an absolute path.
type LocalProvider struct {
	root string
}

func newLocalProvider(account model.Account, secrets map[string]string) (Provider, error) {
	root := strings.TrimSpace(account.Config["root"])
	if root == "" {
		return nil, errors.New("folder path is required")
	}
	root = expandHome(root)
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("open local folder: %w", err)
	}
	return &LocalProvider{root: abs}, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func (p *LocalProvider) resolve(remote string) (string, error) {
	remote = model.NormalizePath(remote)
	if model.HasDotDot(remote) {
		return "", model.ErrInvalidPath
	}
	full := filepath.Join(p.root, filepath.FromSlash(strings.TrimPrefix(remote, "/")))
	rel, err := filepath.Rel(p.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", model.ErrInvalidPath
	}
	// Symlink-aware containment: lexical checks alone let a symlink inside
	// the root (or a symlinked parent directory) escape to anywhere on
	// disk, and Stat/ReadRange/Upload/Delete would follow it. Resolve the
	// longest existing ancestor (including full itself) and require the
	// fully evaluated path to stay within the evaluated root. Nonexistent
	// trailing segments (a new upload target) are appended after the
	// evaluated ancestor. A dangling/unresolvable symlink is rejected.
	rootEval, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		rootEval = p.root
	}
	cur := full
	var suffix []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
	}
	evalCur, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", model.ErrInvalidPath
	}
	resolved := evalCur
	for _, seg := range suffix {
		resolved = filepath.Join(resolved, seg)
	}
	rel, err = filepath.Rel(rootEval, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", model.ErrInvalidPath
	}
	return resolved, nil
}

// renameOverWithBackup moves src over dst where os.Rename cannot replace
// an existing file (Windows): dst is first moved aside and restored if the
// rename fails, so the existing file is never lost to a failed overwrite.
func renameOverWithBackup(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	backup := dst + ".skyfiles-backup"
	_ = os.Remove(backup)
	if err := os.Rename(dst, backup); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Rename(backup, dst)
		return err
	}
	_ = os.Remove(backup)
	return nil
}

func fileFromInfo(remote string, info os.FileInfo) model.RemoteFile {
	mod := info.ModTime().UTC()
	size := info.Size()
	f := model.RemoteFile{
		Name:       info.Name(),
		Path:       model.NormalizePath(remote),
		IsDir:      info.IsDir(),
		Size:       size,
		ModifiedAt: &mod,
		MimeType:   mime.TypeByExtension(strings.ToLower(filepath.Ext(info.Name()))),
	}
	if f.IsDir {
		f.Size = 0
		f.MimeType = ""
	}
	f.Kind = model.KindFor(f.Name, f.MimeType, f.IsDir)
	if f.MimeType == "" && !f.IsDir {
		f.MimeType = "application/octet-stream"
	}
	return f
}

// Test verifies that the configured root directory exists and returns its
// absolute path as the account label.
func (p *LocalProvider) Test(ctx context.Context) (string, error) {
	if _, err := os.Stat(p.root); err != nil {
		return "", err
	}
	return p.root, nil
}

// List returns direct children of remote, skipping symlinks so listings
// cannot escape the configured root. It fails with ErrNotDir for files and
// honors context cancellation between entries.
func (p *LocalProvider) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	full, err := p.resolve(remote)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, mapOSError(err)
	}
	if !info.IsDir() {
		return nil, model.ErrNotDir
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, mapOSError(err)
	}
	out := make([]model.RemoteFile, 0, len(entries))
	for _, e := range entries {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		// Do not follow symlinks out of the provider root.
		if e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, fileFromInfo(model.JoinRemote(remote, e.Name()), info))
	}
	return out, nil
}

// Stat returns metadata for remote within the local root. The root itself is
// reported as a directory with an empty name.
func (p *LocalProvider) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	full, err := p.resolve(remote)
	if err != nil {
		return model.RemoteFile{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return model.RemoteFile{}, mapOSError(err)
	}
	f := fileFromInfo(remote, info)
	if model.NormalizePath(remote) == "/" {
		f.Name = ""
	}
	return f, nil
}

// ReadRange returns up to length bytes from offset, clamping the range to the
// file size and returning an empty slice at or beyond EOF.
func (p *LocalProvider) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, model.ErrInvalidPath
	}
	full, err := p.resolve(remote)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, mapOSError(err)
	}
	if info.IsDir() {
		return nil, model.ErrNotFile
	}
	if offset >= info.Size() || length == 0 {
		return []byte{}, nil
	}
	if offset+length > info.Size() {
		length = info.Size() - offset
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, mapOSError(err)
	}
	defer f.Close()
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, mapOSError(err)
	}
	return buf[:n], nil
}

// Upload streams r into a temporary file beside the destination and renames
// it into place after syncing, so readers never observe partial content. It
// rejects existing destinations unless overwrite is true, requires the parent
// directory to exist, and maps OS errors to model sentinels.
func (p *LocalProvider) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	debuglog.Logf("provider", "local upload start remote=%s size=%d overwrite=%t", remote, size, overwrite)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	full, err := p.resolve(remote)
	if err != nil {
		return err
	}
	parent := filepath.Dir(full)
	if st, err := os.Stat(parent); err != nil || !st.IsDir() {
		return model.ErrNotFound
	}
	if st, err := os.Stat(full); err == nil {
		if st.IsDir() {
			return model.ErrAlreadyExists
		}
		if !overwrite {
			return model.ErrAlreadyExists
		}
	}
	tmp, err := os.CreateTemp(parent, ".skyfiles-upload-*.part")
	if err != nil {
		return mapOSError(err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o644)
	debuglog.Logf("provider", "local upload staged remote=%s size=%d", remote, size)
	if err := os.Rename(tmpName, full); err != nil {
		if overwrite && renameOverWithBackup(tmpName, full) == nil {
			cleanup = false
			return nil
		}
		return mapOSError(err)
	}
	cleanup = false
	return nil
}

// Mkdir creates a single directory below root; the root itself and existing
// paths report ErrAlreadyExists.
func (p *LocalProvider) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrAlreadyExists
	}
	full, err := p.resolve(remote)
	if err != nil {
		return err
	}
	if err := os.Mkdir(full, 0o755); err != nil {
		return mapOSError(err)
	}
	return nil
}

// Delete removes a file or directory recursively. The provider root cannot be
// deleted and reports ErrNotSupported.
func (p *LocalProvider) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrNotSupported
	}
	full, err := p.resolve(remote)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(full); err != nil {
		return mapOSError(err)
	}
	if err := os.RemoveAll(full); err != nil {
		return mapOSError(err)
	}
	return nil
}

// Move renames src to dst within the local root, returning ErrAlreadyExists
// when dst already exists and refusing to move the root.
func (p *LocalProvider) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	srcPath, err := p.resolve(src)
	if err != nil {
		return err
	}
	dstPath, err := p.resolve(dst)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(srcPath); err != nil {
		return mapOSError(err)
	}
	if _, err := os.Lstat(dstPath); err == nil {
		return model.ErrAlreadyExists
	}
	if err := os.Rename(srcPath, dstPath); err != nil {
		return mapOSError(err)
	}
	return nil
}

// Copy duplicates a file or directory tree within the local root without
// overwriting an existing destination. Source symlinks report
// ErrNotSupported; symlinks inside copied trees are skipped to avoid leaving
// the root boundary.
func (p *LocalProvider) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	srcPath, err := p.resolve(src)
	if err != nil {
		return err
	}
	dstPath, err := p.resolve(dst)
	if err != nil {
		return err
	}
	info, err := os.Lstat(srcPath)
	if err != nil {
		return mapOSError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return model.ErrNotSupported
	}
	if _, err := os.Lstat(dstPath); err == nil {
		return model.ErrAlreadyExists
	}
	if !info.IsDir() {
		return p.copyFile(ctx, srcPath, dstPath, info.Mode())
	}
	return p.copyDir(ctx, srcPath, dstPath)
}

func (p *LocalProvider) copyFile(ctx context.Context, src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return mapOSError(err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return mapOSError(err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm())
	if err != nil {
		return mapOSError(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func (p *LocalProvider) copyDir(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if rel == "." {
				return os.MkdirAll(target, 0o755)
			}
			return os.Mkdir(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return p.copyFile(ctx, path, target, info.Mode())
	})
}

// Quota reports filesystem usage for the volume containing root. When statfs
// is unavailable it returns -1 used/total with a nil error.
func (p *LocalProvider) Quota(ctx context.Context) (model.Quota, error) {
	st, err := statFS(p.root)
	if err != nil {
		return model.Quota{Used: -1, Total: -1}, nil
	}
	return model.Quota{Used: st.Used, Total: st.Total}, nil
}

// Search performs a case-insensitive name search below remote, skipping
// symlinks and stopping after limit matches (default 200). Cancellation stops
// the walk and returns the context error.
func (p *LocalProvider) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	base, err := p.resolve(remote)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 200
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := []model.RemoteFile{}
	if q == "" {
		return out, nil
	}
	err = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if path == base || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if strings.Contains(strings.ToLower(d.Name()), q) {
			info, err := d.Info()
			if err == nil {
				// Rel against the resolved search base (not p.root): base
				// is symlink-evaluated while p.root may use a symlinked
				// or short-name form (/var vs /private/var, RUNNER~1 vs
				// runneradmin), which would otherwise leak `../..` paths.
				if rel, rerr := filepath.Rel(base, path); rerr == nil {
					out = append(out, fileFromInfo(model.JoinRemote(remote, filepath.ToSlash(rel)), info))
				}
			}
			if len(out) >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return nil, mapOSError(err)
	}
	return out, nil
}

// Close implements Provider; local providers hold no persistent resources.
func (p *LocalProvider) Close() error { return nil }

func mapOSError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%w: %v", model.ErrNotFound, err)
	case errors.Is(err, os.ErrExist):
		return fmt.Errorf("%w: %v", model.ErrAlreadyExists, err)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("%w: %v", model.ErrPermission, err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		return err
	}
}
