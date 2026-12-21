package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/transfer"
)

func surfaceOr(s string) string {
	if s == "" {
		return "ui"
	}
	return s
}

func sessionOr(s string) string {
	if s == "" {
		return "default"
	}
	return s
}

// DownloadToFile performs a verified, resumable range download of a unified
// file to a local destination while holding a read lease. Partial data and
// journals live inside the SkyFiles data root so reruns can resume; only a
// fully verified file is atomically published to destination. Progress and
// verification outcomes are recorded in the activity tracker.
func (e *Engine) DownloadToFile(ctx context.Context, path, destination, surface, session string) (*transfer.DownloadResult, error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return nil, pathError("download", p, model.ErrInvalidPath)
	}
	acc, remote, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, err
	}
	if acc.ID == "" {
		return nil, pathError("download", p, model.ErrNotSupported)
	}
	info, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if info.IsDir {
		return nil, pathError("download", p, model.ErrNotFile)
	}
	prov, err := e.vfs.Provider(acc.ID)
	if err != nil {
		return nil, err
	}
	debuglog.Logf("transfer", "downloadToFile start path=%s destination=%s size=%d surface=%s session=%s", p, destination, info.Size, surfaceOr(surface), sessionOr(session))
	lease, err := e.locks.AcquireRead(acc.ID, p, surfaceOr(surface), sessionOr(session), "SkyFiles download", versionFor(info))
	if err != nil {
		return nil, err
	}
	defer e.locks.Release(lease.ID)

	rec := e.activity.Start(model.TransferRecord{
		Kind:        "download",
		AccountID:   acc.ID,
		AccountName: acc.Name,
		RemotePath:  p,
		Name:        model.BaseName(p),
		LocalPath:   destination,
		TotalBytes:  info.Size,
		Protocol:    "resumable-range",
	})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctl := e.registerTransferControl(rec.ID, cancel)
	defer e.unregisterTransferControl(rec.ID)
	res, derr := e.transfers.Download(ctx, prov, transfer.DownloadOptions{
		AccountID:   acc.ID,
		RemotePath:  remote,
		Destination: destination,
		ETag:        info.ETag,
		Size:        info.Size,
		OnProgress: func(done, total int64) {
			if waitWhilePaused(ctx, ctl) != nil {
				return
			}
			e.activity.Progress(rec.ID, done)
		},
	})
	if derr != nil {
		debuglog.Warnf("transfer", "downloadToFile failed path=%s destination=%s err=%v", p, destination, derr)
		if errors.Is(derr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			e.activity.Cancel(rec.ID)
		} else {
			e.activity.Fail(rec.ID, derr.Error())
		}
		return nil, pathError("download", p, derr)
	}
	e.activity.Complete(rec.ID, res.Verified, res.SHA256, res.Verification, res.Resumed)
	debuglog.Logf("transfer", "downloadToFile done path=%s destination=%s size=%d verified=%t resumed=%t bytesFetched=%d verification=%s", p, res.Destination, res.Size, res.Verified, res.Resumed, res.BytesFetched, res.Verification)
	return res, nil
}

// verifyUploadStaging validates the staging file's size/checksum before an
// upload starts (used by callers that already know the expected hash).
func verifyUploadStaging(stagingPath string, expectedSize int64, expectedSHA256 string) (string, string, string, int64, error) {
	sha, md5h, sha1h, size, err := transfer.ComputeFileChecksums(stagingPath)
	if err != nil {
		return "", "", "", 0, err
	}
	if expectedSize > 0 && size != expectedSize {
		return "", "", "", 0, &model.PathError{Op: "upload", Path: stagingPath, Err: model.ErrIntegrity}
	}
	if expectedSHA256 != "" && sha != expectedSHA256 {
		return "", "", "", 0, &model.PathError{Op: "upload", Path: stagingPath, Err: model.ErrIntegrity}
	}
	return sha, md5h, sha1h, size, nil
}

// removeStagingFile deletes a staging artifact after a successful resumable
// upload when the caller does not want to promote it into the hot cache.
func removeStagingFile(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(filepath.Dir(path) + string(os.PathSeparator) + filepath.Base(path) + ".json")
}
