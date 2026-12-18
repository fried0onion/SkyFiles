package ops

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

// Pin hydrates a file into the cache as a pinned full blob that is never
// auto-evicted. The read lease is held only for the duration of hydration; the
// staged copy is promoted atomically only after reaching the remote size.
func (e *Engine) Pin(ctx context.Context, path, surface, session string) error {
	p := model.NormalizePath(path)
	if p == "/" {
		return pathError("pin", p, model.ErrNotFile)
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return err
	}
	if acc.ID == "" {
		return pathError("pin", p, model.ErrNotSupported)
	}
	info, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return err
	}
	if info.IsDir {
		return pathError("pin", p, model.ErrNotFile)
	}
	version := versionFor(info)
	lease, err := e.locks.AcquireRead(acc.ID, p, surface, session, "", version)
	if err != nil {
		return err
	}
	defer e.locks.Release(lease.ID)

	debuglog.Logf("ops", "pin start path=%s size=%d surface=%s session=%s", p, info.Size, surface, session)
	if e.cache.IsFull(acc.ID, p, version) {
		err := e.cache.Pin(acc.ID, p, version, info.Size)
		if err == nil {
			debuglog.Logf("ops", "pin done (already full) path=%s size=%d", p, info.Size)
		}
		return err
	}
	limits := e.cache.Limits()
	if info.Size > limits.ContentBytes {
		return fmt.Errorf("%w: file is too large to pin (%d bytes)", model.ErrInsufficientStorage, info.Size)
	}
	sid, err := e.cache.CreateStaging(acc.ID, p, "")
	if err != nil {
		return err
	}
	sp, err := e.cache.StagingPath(sid)
	if err != nil {
		_ = e.cache.DiscardStaging(sid)
		return err
	}
	fh, err := os.OpenFile(sp, os.O_RDWR, 0o600)
	if err != nil {
		_ = e.cache.DiscardStaging(sid)
		return err
	}
	closed := false
	closeFile := func() {
		if fh != nil && !closed {
			_ = fh.Close()
			closed = true
		}
	}
	fail := func(err error) error {
		closeFile()
		_ = e.cache.DiscardStaging(sid)
		return err
	}
	for off := int64(0); off < info.Size; {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		n := int64(1 << 20)
		if info.Size-off < n {
			n = info.Size - off
		}
		data, err := e.cache.ReadRange(ctx, acc.ID, p, version, off, n, func(o, l int64) ([]byte, error) {
			return e.vfs.ReadRange(ctx, p, o, l)
		})
		if err != nil {
			return fail(err)
		}
		if len(data) == 0 {
			break
		}
		if _, err := fh.WriteAt(data, off); err != nil {
			return fail(err)
		}
		off += int64(len(data))
		if int64(len(data)) < n {
			break
		}
	}
	if err := fh.Truncate(info.Size); err != nil {
		return fail(err)
	}
	if err := fh.Sync(); err != nil {
		return fail(err)
	}
	if err := fh.Close(); err != nil {
		closed = true
		return fail(err)
	}
	closed = true
	if err := e.cache.UpdateStagingSize(sid, info.Size); err != nil {
		return fail(err)
	}
	if err := e.cache.PromoteStaging(sid, acc.ID, p, version, "pinned", info.Size); err != nil {
		_ = e.cache.DiscardStaging(sid)
		return err
	}
	debuglog.Logf("ops", "pin done path=%s size=%d", p, info.Size)
	return nil
}

// Unpin demotes a pinned file back to hot/stream retention.
func (e *Engine) Unpin(ctx context.Context, path string) error {
	p := model.NormalizePath(path)
	if p == "/" {
		return pathError("unpin", p, model.ErrNotFile)
	}
	acc, _, err := e.vfs.Resolve(p)
	if err != nil {
		return err
	}
	if acc.ID == "" {
		return pathError("unpin", p, model.ErrNotSupported)
	}
	info, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return err
	}
	if info.IsDir {
		return pathError("unpin", p, model.ErrNotFile)
	}
	err = e.cache.Unpin(acc.ID, p, versionFor(info))
	if err == nil {
		debuglog.Logf("ops", "unpin path=%s size=%d", p, info.Size)
	}
	return err
}

// Pinned reports whether a path is currently pinned in the cache.
func (e *Engine) Pinned(path string) bool {
	p := model.NormalizePath(path)
	for _, info := range e.cache.ListPinned() {
		if info.Path == p {
			return true
		}
	}
	return false
}

// ListPinned returns pinned unified paths sorted alphabetically.
func (e *Engine) ListPinned() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, info := range e.cache.ListPinned() {
		if seen[info.Path] {
			continue
		}
		seen[info.Path] = true
		out = append(out, info.Path)
	}
	sort.Strings(out)
	return out
}
