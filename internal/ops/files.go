package ops

import (
	"context"
	"io"
	"os"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 64*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		rn, rerr := src.Read(buf)
		if rn > 0 {
			wn, werr := dst.Write(buf[:rn])
			total += int64(wn)
			if werr != nil {
				return total, werr
			}
			if wn != rn {
				return total, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// Upload writes r to a unified path. It acquires a write lease, stages bytes
// under the data root, verifies/uploading through the transfer manager, and
// promotes the saved file into the hot cache. Put is an alias for Upload.
func (e *Engine) Upload(ctx context.Context, path string, r io.Reader, size int64, overwrite bool, surface, session, owner string) (model.RemoteFile, error) {
	return e.uploadInternal(ctx, path, r, size, overwrite, surface, session, owner)
}

// Put is an alias for Upload.
func (e *Engine) Put(ctx context.Context, path string, r io.Reader, size int64, overwrite bool, surface, session, owner string) (model.RemoteFile, error) {
	return e.uploadInternal(ctx, path, r, size, overwrite, surface, session, owner)
}

func (e *Engine) uploadInternal(ctx context.Context, path string, r io.Reader, size int64, overwrite bool, surface, session, owner string) (model.RemoteFile, error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return model.RemoteFile{}, pathError("upload", p, model.ErrInvalidPath)
	}
	if r == nil {
		return model.RemoteFile{}, pathError("upload", p, model.ErrInvalidPath)
	}
	if err := ctx.Err(); err != nil {
		return model.RemoteFile{}, err
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return model.RemoteFile{}, err
	}
	if acc.ID == "" {
		return model.RemoteFile{}, pathError("upload", p, model.ErrNotSupported)
	}
	version := ""
	etag := ""
	if f, statErr := e.vfs.Stat(ctx, p); statErr == nil {
		if f.IsDir {
			return model.RemoteFile{}, pathError("upload", p, model.ErrAlreadyExists)
		}
		if !overwrite {
			return model.RemoteFile{}, pathError("upload", p, model.ErrAlreadyExists)
		}
		version = versionFor(f)
		etag = f.ETag
	} else if !isNotExist(statErr) {
		return model.RemoteFile{}, statErr
	}

	debuglog.Logf("ops", "upload start path=%s size=%d overwrite=%t surface=%s session=%s", p, size, overwrite, surface, session)
	lease, err := e.locks.AcquireWrite(acc.ID, p, surface, session, owner, version)
	if err != nil {
		return model.RemoteFile{}, err
	}
	h := &handleState{Handle: Handle{
		ID:        randomID("h_"),
		Path:      p,
		AccountID: acc.ID,
		Mode:      "w",
		Version:   version,
		ETag:      etag,
		LeaseID:   lease.ID,
		Surface:   surface,
		SessionID: session,
		Owner:     owner,
	}}
	cleanup := func() {
		if h.file != nil {
			_ = h.file.Close()
			h.file = nil
		}
		if h.StagingID != "" {
			_ = e.cache.DiscardStaging(h.StagingID)
			h.StagingID = ""
		}
		_ = e.locks.Release(h.LeaseID)
	}
	need := size
	if need < 0 {
		need = 0
	}
	if err := e.ensureStagingSpaceLocked(ctx, need); err != nil {
		cleanup()
		return model.RemoteFile{}, err
	}
	sid, err := e.cache.CreateStaging(acc.ID, p, lease.ID)
	if err != nil {
		cleanup()
		return model.RemoteFile{}, err
	}
	h.StagingID = sid
	sp, err := e.cache.StagingPath(sid)
	if err != nil {
		cleanup()
		return model.RemoteFile{}, err
	}
	h.stagingPath = sp
	f, err := os.OpenFile(sp, os.O_RDWR, 0o600)
	if err != nil {
		cleanup()
		return model.RemoteFile{}, err
	}
	h.file = f
	n, copyErr := copyWithContext(ctx, f, r)
	if copyErr != nil {
		cleanup()
		return model.RemoteFile{}, pathError("upload", p, copyErr)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return model.RemoteFile{}, pathError("upload", p, err)
	}
	if err := f.Close(); err != nil {
		h.file = nil
		cleanup()
		return model.RemoteFile{}, pathError("upload", p, err)
	}
	h.file = nil
	h.Size = n
	h.Dirty = true
	if err := e.cache.UpdateStagingSize(sid, n); err != nil {
		cleanup()
		return model.RemoteFile{}, err
	}
	newF, err := e.flushLocked(ctx, h)
	if err != nil {
		debuglog.Warnf("ops", "upload failed path=%s err=%v", p, err)
		cleanup()
		return model.RemoteFile{}, err
	}
	debuglog.Logf("ops", "upload done path=%s size=%d handle=%s", p, newF.Size, h.ID)
	_ = e.locks.Release(h.LeaseID)
	return newF, nil
}

// Mkdir creates a directory at a unified path.
func (e *Engine) Mkdir(ctx context.Context, path, surface, session string) error {
	p := model.NormalizePath(path)
	if p == "/" {
		return pathError("mkdir", p, model.ErrAlreadyExists)
	}
	if err := model.ValidateName(model.BaseName(p)); err != nil {
		return pathError("mkdir", p, err)
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return err
	}
	if acc.ID == "" {
		return pathError("mkdir", p, model.ErrNotSupported)
	}
	if err := e.locks.CheckMutation(acc.ID, p, surface, session, false); err != nil {
		return err
	}
	err = e.vfs.Mkdir(ctx, p)
	if err != nil {
		debuglog.Warnf("ops", "mkdir failed path=%s err=%v", p, err)
	} else {
		debuglog.Logf("ops", "mkdir path=%s surface=%s session=%s", p, surface, session)
	}
	return err
}

// Delete removes a file or directory recursively if no foreign session holds
// a lease on it or its descendants.
func (e *Engine) Delete(ctx context.Context, path, surface, session string) error {
	p := model.NormalizePath(path)
	if p == "/" {
		return pathError("delete", p, model.ErrNotSupported)
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return err
	}
	if acc.ID == "" {
		return pathError("delete", p, model.ErrNotSupported)
	}
	if err := e.locks.CheckMutation(acc.ID, p, surface, session, true); err != nil {
		return err
	}
	if err := e.vfs.Delete(ctx, p); err != nil {
		debuglog.Warnf("ops", "delete failed path=%s err=%v", p, err)
		return err
	}
	debuglog.Logf("ops", "delete path=%s surface=%s session=%s", p, surface, session)
	_ = e.cache.InvalidatePath(acc.ID, p, true)
	return nil
}

func validateMovePath(p string) error {
	if err := model.ValidateName(model.BaseName(p)); err != nil {
		return &model.PathError{Op: "rename", Path: p, Err: err}
	}
	return nil
}

// Move renames/moves a file or directory. Same-account moves use the provider
// natively; cross-account moves stream a copy then delete the source.
func (e *Engine) Move(ctx context.Context, src, dst, surface, session string) error {
	srcP := model.NormalizePath(src)
	dstP := model.NormalizePath(dst)
	if srcP == "/" || dstP == "/" {
		return pathError("move", dstP, model.ErrNotSupported)
	}
	if err := validateMovePath(srcP); err != nil {
		return err
	}
	if err := validateMovePath(dstP); err != nil {
		return err
	}
	accSrc, _, err := e.vfs.Resolve(srcP)
	if err != nil {
		return err
	}
	accDst, _, err := e.vfs.Resolve(dstP)
	if err != nil {
		return err
	}
	if accSrc.ID == "" || accDst.ID == "" {
		return pathError("move", dstP, model.ErrNotSupported)
	}
	if accSrc.ID == accDst.ID {
		if err := e.locks.CheckRename(accSrc.ID, srcP, dstP, surface, session); err != nil {
			return err
		}
		if err := e.vfs.Move(ctx, srcP, dstP); err != nil {
			debuglog.Warnf("ops", "move failed src=%s dst=%s err=%v", srcP, dstP, err)
			return err
		}
		debuglog.Logf("ops", "move src=%s dst=%s crossAccount=false surface=%s session=%s", srcP, dstP, surface, session)
		_ = e.cache.InvalidatePath(accSrc.ID, srcP, true)
		_ = e.cache.InvalidatePath(accSrc.ID, dstP, true)
		return nil
	}

	// Cross-account: check source/destination locks, verify destination is new,
	// stream copy recursively, then delete the source.
	if err := e.locks.CheckMutation(accSrc.ID, srcP, surface, session, true); err != nil {
		return err
	}
	if err := e.locks.CheckMutation(accDst.ID, dstP, surface, session, true); err != nil {
		return err
	}
	if _, err := e.vfs.Stat(ctx, dstP); err == nil {
		return pathError("move", dstP, model.ErrAlreadyExists)
	} else if !isNotExist(err) {
		return err
	}
	if err := e.copyTree(ctx, srcP, dstP, surface, session); err != nil {
		return err
	}
	if err := e.locks.CheckMutation(accSrc.ID, srcP, surface, session, true); err != nil {
		return err
	}
	if err := e.vfs.Delete(ctx, srcP); err != nil {
		return err
	}
	_ = e.cache.InvalidatePath(accSrc.ID, srcP, true)
	_ = e.cache.InvalidatePath(accDst.ID, dstP, true)
	debuglog.Logf("ops", "move src=%s dst=%s crossAccount=true surface=%s session=%s", srcP, dstP, surface, session)
	return nil
}

// Copy duplicates a file or directory. Same-account copies use the provider
// natively; cross-account copies stream recursively.
func (e *Engine) Copy(ctx context.Context, src, dst, surface, session string) error {
	srcP := model.NormalizePath(src)
	dstP := model.NormalizePath(dst)
	if srcP == "/" || dstP == "/" {
		return pathError("copy", dstP, model.ErrNotSupported)
	}
	if err := validateMovePath(dstP); err != nil {
		return err
	}
	accSrc, _, err := e.vfs.Resolve(srcP)
	if err != nil {
		return err
	}
	accDst, _, err := e.vfs.Resolve(dstP)
	if err != nil {
		return err
	}
	if accSrc.ID == "" || accDst.ID == "" {
		return pathError("copy", dstP, model.ErrNotSupported)
	}
	if err := e.locks.CheckMutation(accDst.ID, dstP, surface, session, true); err != nil {
		return err
	}
	if accSrc.ID == accDst.ID {
		if err := e.vfs.Copy(ctx, srcP, dstP); err != nil {
			debuglog.Warnf("ops", "copy failed src=%s dst=%s err=%v", srcP, dstP, err)
			return err
		}
		debuglog.Logf("ops", "copy src=%s dst=%s crossAccount=false surface=%s session=%s", srcP, dstP, surface, session)
		_ = e.cache.InvalidatePath(accDst.ID, dstP, true)
		return nil
	}
	if _, err := e.vfs.Stat(ctx, dstP); err == nil {
		return pathError("copy", dstP, model.ErrAlreadyExists)
	} else if !isNotExist(err) {
		return err
	}
	if err := e.copyTree(ctx, srcP, dstP, surface, session); err != nil {
		debuglog.Warnf("ops", "copy failed src=%s dst=%s err=%v", srcP, dstP, err)
		return err
	}
	debuglog.Logf("ops", "copy src=%s dst=%s crossAccount=true surface=%s session=%s", srcP, dstP, surface, session)
	_ = e.cache.InvalidatePath(accDst.ID, dstP, true)
	return nil
}

func (e *Engine) copyTree(ctx context.Context, src, dst, surface, session string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := e.vfs.Stat(ctx, src)
	if err != nil {
		return err
	}
	if info.IsDir {
		if err := e.vfs.Mkdir(ctx, dst); err != nil {
			return err
		}
		entries, err := e.vfs.List(ctx, src)
		if err != nil {
			return err
		}
		for _, child := range entries {
			childSrc := model.JoinRemote(src, child.Name)
			childDst := model.JoinRemote(dst, child.Name)
			if err := e.copyTree(ctx, childSrc, childDst, surface, session); err != nil {
				return err
			}
		}
		return nil
	}
	acc, _, err := e.vfs.Resolve(src)
	if err != nil {
		return err
	}
	version := versionFor(info)
	rr := &cacheRangeReader{
		ctx:       ctx,
		e:         e,
		accountID: acc.ID,
		path:      src,
		version:   version,
		remaining: info.Size,
	}
	_, err = e.uploadInternal(ctx, dst, rr, info.Size, false, surface, session, "")
	return err
}

type cacheRangeReader struct {
	ctx       context.Context
	e         *Engine
	accountID string
	path      string
	version   string
	off       int64
	remaining int64
}

// Read streams the next chunk of the source file through the cache so
// cross-account copies reuse cached blocks and can resume range reads.
func (r *cacheRangeReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	data, err := r.e.cache.ReadRange(r.ctx, r.accountID, r.path, r.version, r.off, n, func(o, l int64) ([]byte, error) {
		return r.e.vfs.ReadRange(r.ctx, r.path, o, l)
	})
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		r.remaining = 0
		return 0, io.EOF
	}
	if int64(len(data)) > n {
		data = data[:n]
	}
	copy(p, data)
	r.off += int64(len(data))
	r.remaining -= int64(len(data))
	if r.remaining <= 0 {
		return len(data), nil
	}
	return len(data), nil
}

// Download streams an entire file to w through the cache, holding a read
// lease for the duration.
func (e *Engine) Download(ctx context.Context, path string, w io.Writer, surface, session string) (int64, error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return 0, pathError("download", p, model.ErrNotFile)
	}
	if w == nil {
		return 0, pathError("download", p, model.ErrInvalidPath)
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return 0, err
	}
	if acc.ID == "" {
		return 0, pathError("download", p, model.ErrNotSupported)
	}
	f, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return 0, err
	}
	if f.IsDir {
		return 0, pathError("download", p, model.ErrNotFile)
	}
	version := versionFor(f)
	debuglog.Logf("ops", "download start path=%s size=%d surface=%s session=%s", p, f.Size, surface, session)
	lease, err := e.locks.AcquireRead(acc.ID, p, surface, session, "", version)
	if err != nil {
		return 0, err
	}
	defer e.locks.Release(lease.ID)

	var total int64
	for off := int64(0); off < f.Size; {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n := int64(1 << 20)
		if f.Size-off < n {
			n = f.Size - off
		}
		data, err := e.cache.ReadRange(ctx, acc.ID, p, version, off, n, func(o, l int64) ([]byte, error) {
			return e.vfs.ReadRange(ctx, p, o, l)
		})
		if err != nil {
			return total, err
		}
		if len(data) == 0 {
			break
		}
		wn, werr := w.Write(data)
		total += int64(wn)
		if werr != nil {
			return total, werr
		}
		if wn != len(data) {
			return total, io.ErrShortWrite
		}
		off += int64(len(data))
		if int64(len(data)) < n {
			break
		}
	}
	debuglog.Logf("ops", "download done path=%s bytes=%d size=%d", p, total, f.Size)
	return total, nil
}
