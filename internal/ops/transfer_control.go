package ops

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

// transferControl is the cooperative pause/cancel handle for one running
// transfer operation. Pause is honored between chunks (progress callbacks
// and upload loop iterations wait here); cancel aborts the operation's
// context, which the transfer loops already handle by marking the activity
// record canceled and keeping resumable partial data.
type transferControl struct {
	cancel context.CancelFunc
	paused atomic.Bool
}

func (e *Engine) registerTransferControl(id string, cancel context.CancelFunc) *transferControl {
	ctl := &transferControl{cancel: cancel}
	e.ctlMu.Lock()
	if e.controls == nil {
		e.controls = map[string]*transferControl{}
	}
	e.controls[id] = ctl
	e.ctlMu.Unlock()
	return ctl
}

func (e *Engine) unregisterTransferControl(id string) {
	e.ctlMu.Lock()
	delete(e.controls, id)
	e.ctlMu.Unlock()
}

func (e *Engine) transferControlByID(id string) *transferControl {
	e.ctlMu.Lock()
	defer e.ctlMu.Unlock()
	return e.controls[id]
}

// waitWhilePaused blocks while the transfer is paused, returning ctx.Err()
// if the context is canceled meanwhile.
func waitWhilePaused(ctx context.Context, ctl *transferControl) error {
	if ctl == nil {
		return nil
	}
	for ctl.paused.Load() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	return nil
}

// PauseTransfer pauses a running transfer between chunks.
func (e *Engine) PauseTransfer(id string) error {
	ctl := e.transferControlByID(id)
	if ctl == nil {
		return fmt.Errorf("%w: transfer %q is not running", model.ErrNotFound, id)
	}
	ctl.paused.Store(true)
	e.activity.SetStatus(id, "paused", "")
	debuglog.Logf("transfer", "pause requested id=%s", id)
	return nil
}

// ResumeTransfer resumes a paused transfer.
func (e *Engine) ResumeTransfer(id string) error {
	ctl := e.transferControlByID(id)
	if ctl == nil {
		return fmt.Errorf("%w: transfer %q is not running", model.ErrNotFound, id)
	}
	ctl.paused.Store(false)
	e.activity.SetStatus(id, "running", "")
	debuglog.Logf("transfer", "resume requested id=%s", id)
	return nil
}

// CancelTransfer stops a running transfer. The operation's context is
// canceled, so it marks its activity record canceled and keeps resumable
// partial data. Chunked-session uploads without a live control are aborted
// through their upload session instead.
func (e *Engine) CancelTransfer(id string) error {
	if ctl := e.transferControlByID(id); ctl != nil {
		ctl.paused.Store(false)
		ctl.cancel()
		debuglog.Logf("transfer", "cancel requested id=%s", id)
		return nil
	}
	e.uploadMu.Lock()
	var sessionID string
	for sid, actID := range e.uploadActivity {
		if actID == id {
			sessionID = sid
			break
		}
	}
	e.uploadMu.Unlock()
	if sessionID != "" {
		return e.UploadSessionAbort(sessionID)
	}
	return fmt.Errorf("%w: transfer %q is not running", model.ErrNotFound, id)
}

// uploadSessionForActivity returns the upload session behind an activity
// record, if the record came from a chunked upload session.
func (e *Engine) uploadSessionForActivity(activityID string) (string, bool) {
	e.uploadMu.Lock()
	defer e.uploadMu.Unlock()
	for sid, actID := range e.uploadActivity {
		if actID == activityID {
			return sid, true
		}
	}
	return "", false
}

// TransferResumable reports whether a failed/canceled transfer still has
// partial data a retry can resume from (instead of restarting).
func (e *Engine) TransferResumable(rec model.TransferRecord) bool {
	switch rec.Kind {
	case "download":
		if rec.LocalPath == "" || rec.RemotePath == "" {
			return false
		}
		_, remote, err := e.vfs.Resolve(rec.RemotePath)
		if err != nil {
			return false
		}
		return e.transfers.DownloadResumable(rec.AccountID, remote, rec.LocalPath)
	case "upload":
		sid, ok := e.uploadSessionForActivity(rec.ID)
		if !ok {
			return false
		}
		sess, err := e.transfers.GetUpload(sid)
		if err != nil {
			return false
		}
		return sess.SourcePath != "" && sess.Received > 0 && sess.Received < sess.Size &&
			(sess.State == "staging" || sess.State == "paused")
	default:
		return false
	}
}

// RetryTransfer restarts or resumes a failed/canceled transfer in the
// background. Resume reuses partial data (download journal / staged upload
// bytes); restart discards it and starts over. The retry runs as a fresh
// operation with its own activity record, so pause/cancel apply to that.
func (e *Engine) RetryTransfer(id string, restart bool) error {
	rec, ok := e.activity.Get(id)
	if !ok {
		return fmt.Errorf("%w: transfer %q not found", model.ErrNotFound, id)
	}
	switch rec.Status {
	case "failed", "canceled":
	default:
		return fmt.Errorf("%w: transfer %q is %s, not failed or canceled", model.ErrConflict, id, rec.Status)
	}

	switch rec.Kind {
	case "download":
		go func() {
			ctx := context.Background()
			if restart {
				if _, remote, err := e.vfs.Resolve(rec.RemotePath); err == nil {
					_ = e.transfers.CancelDownload(rec.AccountID, remote, rec.LocalPath)
				}
			}
			if _, err := e.DownloadToFile(ctx, rec.RemotePath, rec.LocalPath, "ui", "default"); err != nil {
				debuglog.Warnf("transfer", "retry download failed id=%s err=%v", id, err)
			}
		}()
		return nil
	case "upload":
		sid, hasSession := e.uploadSessionForActivity(id)
		var source string
		if hasSession {
			if sess, err := e.transfers.GetUpload(sid); err == nil {
				source = sess.SourcePath
			}
		}
		if source == "" {
			return fmt.Errorf("%w: the source file for this upload is no longer known; re-upload it from the files view", model.ErrInvalidPath)
		}
		go func() {
			ctx := context.Background()
			if restart && hasSession {
				_ = e.UploadSessionAbort(sid)
			}
			if _, _, err := e.UploadLocalPath(ctx, source, rec.RemotePath, true, "ui", "default", ""); err != nil {
				debuglog.Warnf("transfer", "retry upload failed id=%s err=%v", id, err)
			}
		}()
		return nil
	default:
		return fmt.Errorf("%w: cannot retry a %q transfer", model.ErrNotSupported, rec.Kind)
	}
}
