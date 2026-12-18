package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
	"github.com/fried0onion/SkyFiles/internal/transfer"
)

// Handle is the public view of an open read or write session on a file.
type Handle struct {
	// ID is the unique handle identifier used by read/write/flush calls.
	ID string
	// Path is the normalized unified VFS path.
	Path string
	// AccountID identifies the account that owns Path.
	AccountID string
	// Mode is "r" for read-only handles or "w" for write handles.
	Mode string
	// Size is the current logical size in bytes, including unflushed writes.
	Size int64
	// Version is the remote version observed when the handle was opened.
	Version string
	// ETag is the provider ETag observed when the handle was opened, if any.
	ETag string
	// LeaseID is the cross-surface lease held while the handle is open.
	LeaseID string
	// Dirty reports whether the write handle has unsaved staged changes.
	Dirty bool
	// StagingID is the cache staging entry holding unflushed writes; empty for
	// read handles and after a successful flush.
	StagingID string
	// Surface identifies the originating client surface.
	Surface string
	// SessionID identifies the owning client session.
	SessionID string
	// Owner is the human-readable holder label shown in lease conflicts.
	Owner string
}

type handleState struct {
	Handle
	file        *os.File
	stagingPath string
	// writeCalls counts successful Write calls so per-write debug logging
	// can be throttled (first write, then every 128th).
	writeCalls int
}

func copyHandle(h *handleState) *Handle {
	c := h.Handle
	return &c
}

// Handle returns a copy of an open handle's public metadata.
func (e *Engine) Handle(id string) (*Handle, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[id]
	if !ok {
		return nil, fmt.Errorf("%w: handle %s", model.ErrNotFound, id)
	}
	return copyHandle(h), nil
}

// Handles returns copies of all open handles ordered by ID.
func (e *Engine) Handles() []Handle {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Handle, 0, len(e.handles))
	for _, h := range e.handles {
		out = append(out, h.Handle)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (e *Engine) stagingFileLocked(h *handleState) (*os.File, error) {
	if h.file != nil {
		return h.file, nil
	}
	if h.StagingID == "" {
		return nil, fmt.Errorf("ops: handle %s has no staging file", h.ID)
	}
	p, err := e.cache.StagingPath(h.StagingID)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	h.stagingPath = p
	h.file = f
	return f, nil
}

// hydrateStagingLocked copies the current remote content (via the cache into
// the staging file) so edits are non-destructive.
func (e *Engine) hydrateStagingLocked(ctx context.Context, h *handleState, version string, size int64) error {
	if _, err := e.stagingFileLocked(h); err != nil {
		return err
	}
	if size > 0 {
		for off := int64(0); off < size; {
			n := int64(1 << 20)
			if size-off < n {
				n = size - off
			}
			data, err := e.cache.ReadRange(ctx, h.AccountID, h.Path, version, off, n, func(o, l int64) ([]byte, error) {
				return e.vfs.ReadRange(ctx, h.Path, o, l)
			})
			if err != nil {
				return err
			}
			if len(data) == 0 {
				break
			}
			if _, err := h.file.WriteAt(data, off); err != nil {
				return err
			}
			off += int64(len(data))
		}
	}
	if err := h.file.Truncate(size); err != nil {
		return err
	}
	if err := h.file.Sync(); err != nil {
		return err
	}
	h.Size = size
	return e.cache.UpdateStagingSize(h.StagingID, size)
}

func (e *Engine) ensureStagingSpaceLocked(ctx context.Context, need int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if need < 0 {
		need = 0
	}
	limits := e.cache.Limits()
	now := time.Now()
	stats := e.cache.Stats(now)
	// A staged file eventually promotes into the content cache for hot saves;
	// reject files that cannot possibly fit the configured content budget.
	if need > limits.ContentBytes {
		_ = e.cache.EnforceBudget(now)
		stats = e.cache.Stats(now)
		if need > limits.ContentBytes {
			return fmt.Errorf("%w: file requires %d bytes but the cache limit is %d", model.ErrInsufficientStorage, need, limits.ContentBytes)
		}
	}
	if limits.MinFreeBytes > 0 && stats.FreeBytes > 0 && stats.FreeBytes-need < limits.MinFreeBytes {
		_ = e.cache.EnforceBudget(now)
		stats = e.cache.Stats(now)
		if stats.FreeBytes > 0 && stats.FreeBytes-need < limits.MinFreeBytes {
			return fmt.Errorf("%w: not enough free disk space for staging", model.ErrInsufficientStorage)
		}
	}
	return nil
}

// Open opens an existing file for reading ("r") or writing ("w"). Write
// handles hydrate a staging copy and hold a write lease until flushed/closed.
func (e *Engine) Open(ctx context.Context, path, mode, surface, session, owner string) (*Handle, error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return nil, pathError("open", p, model.ErrNotSupported)
	}
	if mode != "r" && mode != "w" {
		return nil, pathError("open", p, model.ErrInvalidPath)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, err
	}
	if acc.ID == "" {
		return nil, pathError("open", p, model.ErrNotSupported)
	}
	f, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if f.IsDir {
		return nil, pathError("open", p, model.ErrNotFile)
	}
	version := versionFor(f)
	now := time.Now()
	_ = now
	h := &handleState{Handle: Handle{
		ID:        randomID("h_"),
		Path:      p,
		AccountID: acc.ID,
		Mode:      mode,
		Size:      f.Size,
		Version:   version,
		ETag:      f.ETag,
		Surface:   surface,
		SessionID: session,
		Owner:     owner,
	}}
	if mode == "r" {
		lease, err := e.locks.AcquireRead(acc.ID, p, surface, session, owner, version)
		if err != nil {
			return nil, err
		}
		h.LeaseID = lease.ID
		e.handles[h.ID] = h
		debuglog.Logf("ops", "handle open id=%s path=%s mode=r surface=%s session=%s size=%d lease=%s", h.ID, h.Path, h.Surface, h.SessionID, h.Size, h.LeaseID)
		return copyHandle(h), nil
	}

	lease, err := e.locks.AcquireWrite(acc.ID, p, surface, session, owner, version)
	if err != nil {
		return nil, err
	}
	h.LeaseID = lease.ID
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
	if err := e.ensureStagingSpaceLocked(ctx, f.Size); err != nil {
		cleanup()
		return nil, err
	}
	sid, err := e.cache.CreateStaging(acc.ID, p, lease.ID)
	if err != nil {
		cleanup()
		return nil, err
	}
	h.StagingID = sid
	if sp, err := e.cache.StagingPath(sid); err == nil {
		h.stagingPath = sp
	} else {
		cleanup()
		return nil, err
	}
	if err := e.hydrateStagingLocked(ctx, h, version, f.Size); err != nil {
		cleanup()
		return nil, err
	}
	e.handles[h.ID] = h
	debuglog.Logf("ops", "handle open id=%s path=%s mode=w surface=%s session=%s size=%d lease=%s staging=%s", h.ID, h.Path, h.Surface, h.SessionID, h.Size, h.LeaseID, h.StagingID)
	return copyHandle(h), nil
}

// Create opens a new (or truncating) write handle with an empty staging file
// marked dirty.
func (e *Engine) Create(ctx context.Context, path, mode, surface, session, owner string) (*Handle, error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return nil, pathError("create", p, model.ErrNotSupported)
	}
	if mode != "w" {
		return nil, pathError("create", p, model.ErrInvalidPath)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, err
	}
	if acc.ID == "" {
		return nil, pathError("create", p, model.ErrNotSupported)
	}
	version := ""
	etag := ""
	if f, err := e.vfs.Stat(ctx, p); err == nil {
		if f.IsDir {
			return nil, pathError("create", p, model.ErrAlreadyExists)
		}
		version = versionFor(f)
		etag = f.ETag
	} else if !isNotExist(err) {
		return nil, err
	}
	lease, err := e.locks.AcquireWrite(acc.ID, p, surface, session, owner, version)
	if err != nil {
		return nil, err
	}
	h := &handleState{Handle: Handle{
		ID:        randomID("h_"),
		Path:      p,
		AccountID: acc.ID,
		Mode:      "w",
		Size:      0,
		Version:   version,
		ETag:      etag,
		LeaseID:   lease.ID,
		Dirty:     true,
		Surface:   surface,
		SessionID: session,
		Owner:     owner,
	}}
	cleanup := func() {
		if h.StagingID != "" {
			_ = e.cache.DiscardStaging(h.StagingID)
			h.StagingID = ""
		}
		_ = e.locks.Release(h.LeaseID)
	}
	if err := e.ensureStagingSpaceLocked(ctx, 0); err != nil {
		cleanup()
		return nil, err
	}
	sid, err := e.cache.CreateStaging(acc.ID, p, lease.ID)
	if err != nil {
		cleanup()
		return nil, err
	}
	h.StagingID = sid
	if sp, err := e.cache.StagingPath(sid); err == nil {
		h.stagingPath = sp
	} else {
		cleanup()
		return nil, err
	}
	e.handles[h.ID] = h
	debuglog.Logf("ops", "handle create id=%s path=%s mode=w surface=%s session=%s lease=%s staging=%s", h.ID, h.Path, h.Surface, h.SessionID, h.LeaseID, h.StagingID)
	return copyHandle(h), nil
}

// ensureNewStagingLocked allocates a fresh staging file after a prior Flush
// promoted the previous one, rehydrating the current content first.
func (e *Engine) ensureNewStagingLocked(ctx context.Context, h *handleState) error {
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
	sid, err := e.cache.CreateStaging(h.AccountID, h.Path, h.LeaseID)
	if err != nil {
		return err
	}
	h.StagingID = sid
	h.stagingPath = ""
	sp, err := e.cache.StagingPath(sid)
	if err != nil {
		_ = e.cache.DiscardStaging(sid)
		h.StagingID = ""
		return err
	}
	h.stagingPath = sp
	if h.Size > 0 {
		if err := e.hydrateStagingLocked(ctx, h, h.Version, h.Size); err != nil {
			if h.file != nil {
				_ = h.file.Close()
				h.file = nil
			}
			_ = e.cache.DiscardStaging(sid)
			h.StagingID = ""
			h.stagingPath = ""
			return err
		}
	}
	return nil
}

// Read reads up to length bytes at offset from a read or write handle.
func (e *Engine) Read(ctx context.Context, handleID string, offset, length int64) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return nil, fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	if offset < 0 || length < 0 {
		return nil, pathError("read", h.Path, model.ErrInvalidPath)
	}
	if length == 0 {
		return []byte{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_ = e.locks.Renew(h.LeaseID)
	if h.Mode == "r" || h.StagingID == "" {
		if h.Mode == "w" && h.StagingID == "" {
			// Reads after a successful flush serve freshly promoted hot content
			// (or transparently refetch if evicted).
		}
		return e.cache.ReadRange(ctx, h.AccountID, h.Path, h.Version, offset, length, func(o, l int64) ([]byte, error) {
			return e.vfs.ReadRange(ctx, h.Path, o, l)
		})
	}
	f, err := e.stagingFileLocked(h)
	if err != nil {
		return nil, err
	}
	if offset >= h.Size {
		return []byte{}, nil
	}
	n := length
	if offset+n > h.Size {
		n = h.Size - offset
	}
	buf := make([]byte, n)
	rn, rerr := f.ReadAt(buf, offset)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, rerr
	}
	return buf[:rn], nil
}

// Write writes data at offset into a write handle's staging file.
func (e *Engine) Write(ctx context.Context, handleID string, offset int64, data []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return 0, fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	if h.Mode != "w" {
		return 0, pathError("write", h.Path, model.ErrPermission)
	}
	if offset < 0 {
		return 0, pathError("write", h.Path, model.ErrInvalidPath)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, nil
	}
	if h.StagingID == "" {
		if err := e.ensureNewStagingLocked(ctx, h); err != nil {
			return 0, err
		}
	}
	f, err := e.stagingFileLocked(h)
	if err != nil {
		return 0, err
	}
	n, werr := f.WriteAt(data, offset)
	if n > 0 {
		if offset+int64(n) > h.Size {
			h.Size = offset + int64(n)
		}
		h.Dirty = true
		if uerr := e.cache.UpdateStagingSize(h.StagingID, h.Size); uerr != nil && werr == nil {
			werr = uerr
		}
	}
	if werr != nil {
		debuglog.Warnf("ops", "handle write failed id=%s path=%s offset=%d len=%d err=%v", h.ID, h.Path, offset, len(data), werr)
		return n, pathError("write", h.Path, werr)
	}
	h.writeCalls++
	if h.writeCalls == 1 || h.writeCalls%128 == 0 {
		debuglog.Logf("ops", "handle write id=%s path=%s offset=%d len=%d size=%d calls=%d", h.ID, h.Path, offset, n, h.Size, h.writeCalls)
	}
	return n, nil
}

// Truncate changes the size of a write handle's staging file.
func (e *Engine) Truncate(ctx context.Context, handleID string, size int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	if h.Mode != "w" {
		return pathError("truncate", h.Path, model.ErrPermission)
	}
	if size < 0 {
		return pathError("truncate", h.Path, model.ErrInvalidPath)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.StagingID == "" {
		if err := e.ensureNewStagingLocked(ctx, h); err != nil {
			return err
		}
	}
	f, err := e.stagingFileLocked(h)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		return pathError("truncate", h.Path, err)
	}
	h.Size = size
	h.Dirty = true
	if err := e.cache.UpdateStagingSize(h.StagingID, size); err != nil {
		return err
	}
	debuglog.Logf("ops", "handle truncate id=%s path=%s size=%d", h.ID, h.Path, size)
	return nil
}

// flushLocked performs an immediate remote save of a dirty handle.
func (e *Engine) flushLocked(ctx context.Context, h *handleState) (model.RemoteFile, error) {
	if !h.Dirty {
		return model.RemoteFile{}, nil
	}
	if h.StagingID == "" {
		return model.RemoteFile{}, pathError("flush", h.Path, model.ErrInvalidPath)
	}
	if h.file != nil {
		if err := h.file.Sync(); err != nil {
			return model.RemoteFile{}, pathError("flush", h.Path, err)
		}
		if err := h.file.Close(); err != nil {
			h.file = nil
			return model.RemoteFile{}, pathError("flush", h.Path, err)
		}
		h.file = nil
	}

	// Conflict check against the version we opened. Providers with ETags get a
	// direct ETag comparison; others fall back to the modified+size version.
	remote, err := e.vfs.Stat(ctx, h.Path)
	if err == nil {
		if remote.IsDir {
			return model.RemoteFile{}, pathError("flush", h.Path, model.ErrNotFile)
		}
		conflict := false
		if h.ETag != "" {
			conflict = remote.ETag != h.ETag
		} else {
			conflict = versionFor(remote) != h.Version
		}
		if conflict {
			debuglog.Warnf("ops", "handle flush conflict id=%s path=%s surface=%s session=%s", h.ID, h.Path, h.Surface, h.SessionID)
			return model.RemoteFile{}, &model.PathError{
				Op:   "flush",
				Path: h.Path,
				Err:  fmt.Errorf("%w: remote file changed since it was opened", model.ErrConflict),
			}
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}

	partPath, err := e.cache.StagingPath(h.StagingID)
	if err != nil {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}
	st, err := os.Stat(partPath)
	if err != nil {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}
	actualSize := st.Size()
	acc, remotePath, err := e.vfs.Resolve(h.Path)
	if err != nil {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}
	prov, err := e.vfs.Provider(h.AccountID)
	if err != nil {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}
	protocol := "single+verified"
	if _, ok := prov.(providers.ResumableUploader); ok {
		protocol = "multipart/resumable"
	}
	rec := e.activity.Start(model.TransferRecord{
		Kind:        "upload",
		AccountID:   h.AccountID,
		AccountName: acc.Name,
		RemotePath:  h.Path,
		Name:        model.BaseName(h.Path),
		LocalPath:   partPath,
		TotalBytes:  actualSize,
		Protocol:    protocol,
	})
	uploadRes, uploadErr := e.transfers.UploadStaged(ctx, prov, partPath, transfer.UploadStagedOptions{
		AccountID:    h.AccountID,
		RemotePath:   remotePath,
		Size:         actualSize,
		Overwrite:    true,
		ExpectedETag: h.ETag,
		OnProgress: func(done, total int64) {
			e.activity.Progress(rec.ID, done)
		},
	})
	if uploadErr != nil {
		if errors.Is(uploadErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			e.activity.Cancel(rec.ID)
		} else {
			e.activity.Fail(rec.ID, uploadErr.Error())
		}
		// Leave staging dirty and intact so the caller can retry or recover.
		return model.RemoteFile{}, pathError("flush", h.Path, uploadErr)
	}
	e.activity.Complete(rec.ID, uploadRes.Verified, uploadRes.SHA256, uploadRes.Verification, uploadRes.Resumed)
	newF, err := e.vfs.Stat(ctx, h.Path)
	if err != nil {
		return model.RemoteFile{}, pathError("flush", h.Path, err)
	}
	newVersion := versionFor(newF)
	oldVersion := h.Version
	if err := e.cache.PromoteStaging(h.StagingID, h.AccountID, h.Path, newVersion, "hot", actualSize); err != nil {
		// The remote save already succeeded; do not fail the save because the
		// local hot cache could not be updated. Clean up local staging.
		_ = e.cache.DiscardStaging(h.StagingID)
	}
	if oldVersion != "" && oldVersion != newVersion {
		_ = e.cache.DropEntry(h.AccountID, h.Path, oldVersion)
	}
	h.ETag = newF.ETag
	h.Version = newVersion
	h.Size = actualSize
	h.Dirty = false
	h.StagingID = ""
	h.stagingPath = ""
	h.file = nil
	debuglog.Logf("ops", "handle flush done id=%s path=%s size=%d protocol=%s verified=%t resumed=%t", h.ID, h.Path, actualSize, protocol, uploadRes.Verified, uploadRes.Resumed)
	return newF, nil
}

// Flush saves a dirty write handle to the provider immediately. On failure the
// handle, its lease and any dirty staging data remain intact so the save can
// be retried; a successful flush promotes the staged bytes into the hot cache
// and keeps the handle open on the new remote version.
func (e *Engine) Flush(ctx context.Context, handleID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	_, err := e.flushLocked(ctx, h)
	if err != nil {
		debuglog.Warnf("ops", "handle flush failed id=%s path=%s err=%v", h.ID, h.Path, err)
	}
	return err
}

// CloseHandle flushes a dirty write handle (keeping it open on failure so the
// caller can retry) and then releases its lease and handle. Staging is only
// discarded after a successful flush.
func (e *Engine) CloseHandle(ctx context.Context, handleID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	if h.Mode == "w" && h.Dirty {
		if _, err := e.flushLocked(ctx, h); err != nil {
			debuglog.Warnf("ops", "handle close flush failed id=%s path=%s err=%v", h.ID, h.Path, err)
			// Keep the handle and lease alive for a retry.
			return err
		}
	}
	var firstErr error
	if h.file != nil {
		if err := h.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		h.file = nil
	}
	if h.StagingID != "" {
		if err := e.cache.DiscardStaging(h.StagingID); err != nil && firstErr == nil {
			firstErr = err
		}
		h.StagingID = ""
	}
	_ = e.locks.Release(h.LeaseID)
	delete(e.handles, handleID)
	debuglog.Logf("ops", "handle close id=%s path=%s mode=%s size=%d surface=%s session=%s err=%v", h.ID, h.Path, h.Mode, h.Size, h.Surface, h.SessionID, firstErr)
	return firstErr
}

// AbortHandle discards a handle without uploading anything, discards its
// staging file and releases its lease.
func (e *Engine) AbortHandle(handleID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.handles[handleID]
	if !ok {
		return fmt.Errorf("%w: handle %s", model.ErrNotFound, handleID)
	}
	var firstErr error
	if h.file != nil {
		if err := h.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		h.file = nil
	}
	if h.StagingID != "" {
		if err := e.cache.DiscardStaging(h.StagingID); err != nil && firstErr == nil {
			firstErr = err
		}
		h.StagingID = ""
	}
	_ = e.locks.Release(h.LeaseID)
	delete(e.handles, handleID)
	debuglog.Logf("ops", "handle abort id=%s path=%s mode=%s size=%d surface=%s session=%s err=%v", h.ID, h.Path, h.Mode, h.Size, h.Surface, h.SessionID, firstErr)
	return firstErr
}
