package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/transfer"
	"github.com/fried0onion/SkyFiles/internal/vfs"
)

func ownerOr(owner string) string {
	if owner == "" {
		return "SkyFiles"
	}
	return owner
}

func (e *Engine) unifiedForSession(sess *transfer.UploadSession) (model.Account, string, error) {
	acc, err := e.store.Account(sess.AccountID)
	if err != nil {
		return model.Account{}, "", err
	}
	return acc, vfs.UnifiedPath(acc.Alias, sess.RemotePath), nil
}

// ensureUploadActivity returns the active activity record for a chunked upload
// session, starting one if the daemon restarted or the previous attempt ended.
func (e *Engine) ensureUploadActivity(sess *transfer.UploadSession) string {
	acc, unified, _ := e.unifiedForSession(sess)
	e.uploadMu.Lock()
	id := e.uploadActivity[sess.ID]
	e.uploadMu.Unlock()
	if id != "" {
		if rec, ok := e.activity.Get(id); ok && (rec.Status == "running" || rec.Status == "queued" || rec.Status == "verifying" || rec.Status == "paused") {
			return id
		}
	}
	rec := e.activity.Start(model.TransferRecord{
		Kind:        "upload",
		AccountID:   sess.AccountID,
		AccountName: acc.Name,
		RemotePath:  unified,
		Name:        model.BaseName(unified),
		LocalPath:   sess.LocalPath,
		TotalBytes:  sess.Size,
		Protocol:    "chunked-resumable",
	})
	e.activity.Progress(rec.ID, sess.Received)
	e.uploadMu.Lock()
	e.uploadActivity[sess.ID] = rec.ID
	e.uploadMu.Unlock()
	return rec.ID
}

// UploadSessionCreate starts a resumable client-side upload session and holds
// a write lease for its lifetime. Bytes are staged under the SkyFiles staging
// directory via UploadSessionAppend, verified on Finish, and then sent to the
// provider with multipart/resumable upload. If a destination exists, overwrite
// must be true and the existing version/ETag is recorded for conflict checks.
func (e *Engine) UploadSessionCreate(ctx context.Context, unifiedPath string, size int64, overwrite bool, expectedSHA256, surface, session, owner string) (*transfer.UploadSession, error) {
	p := model.NormalizePath(unifiedPath)
	if p == "/" {
		return nil, pathError("upload", p, model.ErrInvalidPath)
	}
	if size < 0 {
		return nil, pathError("upload", p, model.ErrInvalidPath)
	}
	if err := model.ValidateName(model.BaseName(p)); err != nil {
		return nil, pathError("upload", p, err)
	}
	acc, remotePath, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, err
	}
	if acc.ID == "" {
		return nil, pathError("upload", p, model.ErrNotSupported)
	}
	version := ""
	expectedETag := ""
	if f, statErr := e.vfs.Stat(ctx, p); statErr == nil {
		if f.IsDir {
			return nil, pathError("upload", p, model.ErrAlreadyExists)
		}
		if !overwrite {
			return nil, pathError("upload", p, model.ErrAlreadyExists)
		}
		version = versionFor(f)
		expectedETag = f.ETag
	} else if !isNotExist(statErr) {
		return nil, statErr
	}
	lease, err := e.locks.AcquireWrite(acc.ID, p, surfaceOr(surface), sessionOr(session), ownerOr(owner), version)
	if err != nil {
		return nil, err
	}
	sess, err := e.transfers.CreateUpload(acc.ID, remotePath, size, overwrite, expectedSHA256)
	if err != nil {
		_ = e.locks.Release(lease.ID)
		return nil, err
	}
	e.uploadMu.Lock()
	e.uploadLeases[sess.ID] = lease.ID
	e.uploadExpectedETag[sess.ID] = expectedETag
	e.uploadMu.Unlock()
	e.ensureUploadActivity(sess)
	debuglog.Logf("upload", "session create id=%s path=%s size=%d overwrite=%t surface=%s session=%s", sess.ID, p, sess.Size, sess.Overwrite, surfaceOr(surface), sessionOr(session))
	return sess, nil
}

// UploadSessionAppend appends one verified chunk at offset. The offset must
// match the current received size; clients can resync using the returned
// session on conflict.
func (e *Engine) UploadSessionAppend(id string, offset int64, chunk []byte, chunkSHA256 string) (*transfer.UploadSession, error) {
	sess, err := e.transfers.AppendUpload(id, offset, chunk, chunkSHA256)
	if err != nil {
		debuglog.Warnf("upload", "session append failed id=%s offset=%d chunkBytes=%d err=%v", id, offset, len(chunk), err)
		return nil, err
	}
	actID := e.ensureUploadActivity(sess)
	e.activity.Progress(actID, sess.Received)
	debuglog.Logf("upload", "session append id=%s offset=%d chunkBytes=%d received=%d size=%d", sess.ID, offset, len(chunk), sess.Received, sess.Size)
	return sess, nil
}

// UploadSessionFinish verifies the staged bytes and uploads them with the
// provider's multipart/resumable API (or verified fallback). The session must
// already contain all declared bytes. If the daemon restarted after the bytes
// were staged, a fresh write lease is acquired before uploading; on failure
// the lease is released and the session journal remains available for retry or
// abort.
func (e *Engine) UploadSessionFinish(ctx context.Context, id, surface, session, owner string) (*transfer.UploadResult, model.RemoteFile, error) {
	existing, err := e.transfers.GetUpload(id)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	if existing.Received != existing.Size {
		return nil, model.RemoteFile{}, pathError("upload", existing.RemotePath, model.ErrConflict)
	}
	acc, unified, err := e.unifiedForSession(existing)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	actID := e.ensureUploadActivity(existing)
	e.activity.SetStatus(actID, "verifying", "")

	// Acquire a write lease if this finish follows a daemon restart (or retry).
	e.uploadMu.Lock()
	leaseID := e.uploadLeases[id]
	expectedETag := e.uploadExpectedETag[id]
	e.uploadMu.Unlock()
	if leaseID == "" {
		version := ""
		if f, statErr := e.vfs.Stat(ctx, unified); statErr == nil {
			if f.IsDir {
				return nil, model.RemoteFile{}, e.failUploadActivity(actID, unified, existing.RemotePath, model.ErrAlreadyExists)
			}
			if !existing.Overwrite {
				return nil, model.RemoteFile{}, e.failUploadActivity(actID, unified, existing.RemotePath, model.ErrAlreadyExists)
			}
			version = versionFor(f)
			if expectedETag == "" {
				expectedETag = f.ETag
			}
		} else if !isNotExist(statErr) {
			return nil, model.RemoteFile{}, statErr
		}
		lease, lerr := e.locks.AcquireWrite(acc.ID, unified, surfaceOr(surface), sessionOr(session)+":"+id, ownerOr(owner), version)
		if lerr != nil {
			e.activity.Fail(actID, lerr.Error())
			e.clearUploadMaps(id)
			return nil, model.RemoteFile{}, lerr
		}
		leaseID = lease.ID
		e.uploadMu.Lock()
		e.uploadLeases[id] = leaseID
		e.uploadExpectedETag[id] = expectedETag
		e.uploadMu.Unlock()
	}
	prov, err := e.vfs.Provider(acc.ID)
	if err != nil {
		e.activity.Fail(actID, err.Error())
		e.releaseUploadLease(id)
		e.clearUploadMaps(id)
		return nil, model.RemoteFile{}, err
	}
	res, uerr := e.transfers.FinishUpload(ctx, id, prov, expectedETag, func(done, total int64) {
		// During provider upload, keep the bar at verifying progress based on
		// the bytes acknowledged (received bytes are already fully staged).
		e.activity.SetStatus(actID, "verifying", "")
	})
	if uerr != nil {
		debuglog.Warnf("upload", "session finish failed id=%s path=%s err=%v", id, unified, uerr)
		if errors.Is(uerr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			e.activity.Cancel(actID)
		} else {
			e.activity.Fail(actID, uerr.Error())
		}
		e.releaseUploadLease(id)
		e.clearUploadMaps(id)
		return nil, model.RemoteFile{}, uerr
	}
	newF, serr := e.vfs.Stat(ctx, unified)
	if serr != nil {
		e.activity.Fail(actID, serr.Error())
		e.releaseUploadLease(id)
		e.clearUploadMaps(id)
		return res, model.RemoteFile{}, serr
	}
	e.activity.Complete(actID, res.Verified, res.SHA256, res.Verification, res.Resumed)
	debuglog.Logf("upload", "session finish done id=%s path=%s size=%d verified=%t verification=%s resumed=%t resumable=%t", id, unified, res.Size, res.Verified, res.Verification, res.Resumed, res.Resumable)
	e.releaseUploadLease(id)
	e.clearUploadMaps(id)
	// The provider now holds the verified bytes. The client staging copy is no
	// longer needed; delete it and its session journal.
	_ = os.Remove(existing.LocalPath)
	_ = e.transfers.AbortUpload(id)
	return res, newF, nil
}

func (e *Engine) failUploadActivity(actID, unified, remote string, err error) error {
	e.activity.Fail(actID, err.Error())
	return pathError("upload", unified, err)
}

func (e *Engine) releaseUploadLease(id string) {
	e.uploadMu.Lock()
	leaseID := e.uploadLeases[id]
	delete(e.uploadLeases, id)
	e.uploadMu.Unlock()
	if leaseID != "" {
		_ = e.locks.Release(leaseID)
	}
}

func (e *Engine) clearUploadMaps(id string) {
	e.uploadMu.Lock()
	delete(e.uploadExpectedETag, id)
	delete(e.uploadActivity, id)
	e.uploadMu.Unlock()
}

// UploadSessionAbort discards a staged upload session, cancels its activity
// record and releases its write lease. Aborting an unknown session is a no-op
// that returns nil.
func (e *Engine) UploadSessionAbort(id string) error {
	e.uploadMu.Lock()
	actID := e.uploadActivity[id]
	e.uploadMu.Unlock()
	if actID != "" {
		e.activity.Cancel(actID)
	}
	e.releaseUploadLease(id)
	e.clearUploadMaps(id)
	err := e.transfers.AbortUpload(id)
	if errors.Is(err, model.ErrNotFound) {
		return nil
	}
	if err == nil {
		debuglog.Logf("upload", "session abort id=%s", id)
	}
	return err
}

// UploadSessions lists pending resumable upload sessions (staging state).
func (e *Engine) UploadSessions() []transfer.UploadSession {
	return e.transfers.ListUploadSessions()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

const localUploadChunkSize = 8 << 20

// UploadLocalPath uploads a file that already exists on this machine into the
// unified filesystem using a resumable chunked staging session. It hashes the
// source first and, if a matching incomplete session exists (same destination,
// size, overwrite flag and SHA-256), resumes from that session's received
// offset instead of re-sending staged chunks.
func (e *Engine) UploadLocalPath(ctx context.Context, localPath, unifiedPath string, overwrite bool, surface, session, owner string) (*transfer.UploadResult, model.RemoteFile, error) {
	src, err := filepath.Abs(localPath)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	st, err := os.Stat(src)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	if st.IsDir() {
		return nil, model.RemoteFile{}, pathError("upload", src, model.ErrNotFile)
	}
	sha, _, _, size, err := transfer.ComputeFileChecksums(src)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	p := model.NormalizePath(unifiedPath)
	acc, remotePath, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	if acc.ID == "" {
		return nil, model.RemoteFile{}, pathError("upload", p, model.ErrNotSupported)
	}
	debuglog.Logf("upload", "localPath upload start localPath=%s path=%s size=%d overwrite=%t surface=%s session=%s", src, p, size, surfaceOr(surface), sessionOr(session))
	// Try to resume a matching pending session.
	var sess *transfer.UploadSession
	for _, pending := range e.transfers.ListUploadSessions() {
		if pending.State != "staging" || pending.AccountID != acc.ID || pending.RemotePath != remotePath ||
			pending.Size != size || pending.Overwrite != overwrite || pending.SHA256 != sha {
			continue
		}
		if pending.Received > size {
			continue
		}
		if _, statErr := os.Stat(pending.LocalPath); statErr != nil {
			continue
		}
		cp := pending
		sess = &cp
		break
	}
	if sess == nil {
		sess, err = e.UploadSessionCreate(ctx, p, size, overwrite, sha, surface, session, owner)
		if err != nil {
			return nil, model.RemoteFile{}, err
		}
		debuglog.Logf("upload", "localPath upload fresh session id=%s received=%d size=%d", sess.ID, sess.Received, size)
	} else {
		debuglog.Logf("upload", "localPath upload resume checkpoint id=%s received=%d size=%d", sess.ID, sess.Received, size)
		e.ensureUploadActivity(sess)
	}
	f, err := os.Open(src)
	if err != nil {
		return nil, model.RemoteFile{}, err
	}
	actID := e.ensureUploadActivity(sess)
	if err := e.transfers.SetUploadSourcePath(sess.ID, src); err != nil {
		debuglog.Warnf("upload", "record source path failed id=%s err=%v", sess.ID, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctl := e.registerTransferControl(actID, cancel)
	defer e.unregisterTransferControl(actID)
	offset := sess.Received
	buf := make([]byte, localUploadChunkSize)
	for offset < size {
		if err := waitWhilePaused(ctx, ctl); err != nil {
			_ = f.Close()
			e.activity.Cancel(actID)
			return nil, model.RemoteFile{}, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			e.activity.Cancel(actID)
			return nil, model.RemoteFile{}, ctx.Err()
		default:
		}
		n, rerr := f.ReadAt(buf, offset)
		if n > 0 {
			if _, aerr := e.UploadSessionAppend(sess.ID, offset, buf[:n], sha256Hex(buf[:n])); aerr != nil {
				_ = f.Close()
				return nil, model.RemoteFile{}, aerr
			}
			offset += int64(n)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			_ = f.Close()
			return nil, model.RemoteFile{}, rerr
		}
	}
	_ = f.Close()
	res, file, ferr := e.UploadSessionFinish(ctx, sess.ID, surface, session, owner)
	if ferr != nil {
		debuglog.Warnf("upload", "localPath upload failed id=%s path=%s err=%v", sess.ID, p, ferr)
		return nil, model.RemoteFile{}, ferr
	}
	debuglog.Logf("upload", "localPath upload done id=%s path=%s size=%d verified=%t resumed=%t", sess.ID, p, res.Size, res.Verified, res.Resumed)
	return res, file, nil
}
