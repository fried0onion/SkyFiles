package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const uploadSessionVersion = 1

// UploadSession is a resumable client-side (browser/CLI) upload session whose
// bytes are assembled in the SkyFiles staging area.
type UploadSession struct {
	// ID is the generated session identifier; AccountID and RemotePath locate
	// the upload destination and LocalPath is the staging part file.
	ID         string `json:"id"`
	AccountID  string `json:"accountId"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
	// SourcePath is the original local source file (set by UploadLocalPath)
	// so a failed/canceled upload can be resumed or restarted later.
	SourcePath string `json:"sourcePath,omitempty"`
	// Size is the declared total byte count (-1 when unknown at creation) and
	// Received is the contiguous prefix already written to staging.
	Size     int64 `json:"size"`
	Received int64 `json:"received"`
	// Overwrite and SHA256 carry the destination conflict policy and optional
	// expected whole-file digest checked by FinishUpload.
	Overwrite bool   `json:"overwrite"`
	SHA256    string `json:"sha256"`
	// CreatedAt and UpdatedAt are UTC timestamps used for ordering; State is
	// staging, uploading, paused, done or failed.
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	State     string    `json:"state"`
}

// OffsetError reports an AppendUpload offset mismatch. It wraps
// model.ErrConflict so clients can resync from Expected.
type OffsetError struct {
	// Expected is the server-side next offset and Actual is the rejected offset
	// supplied by the client.
	Expected int64
	Actual   int64
}

// Error implements the error interface and includes both offsets.
func (e *OffsetError) Error() string {
	return fmt.Sprintf("upload offset mismatch: expected %d, got %d: %v", e.Expected, e.Actual, model.ErrConflict)
}

// Unwrap returns model.ErrConflict so errors.Is matches.
func (e *OffsetError) Unwrap() error { return model.ErrConflict }

type uploadSessionJournal struct {
	Version        int       `json:"version"`
	ID             string    `json:"id"`
	AccountID      string    `json:"accountId"`
	RemotePath     string    `json:"remotePath"`
	LocalPath      string    `json:"localPath"`
	SourcePath     string    `json:"sourcePath,omitempty"`
	Size           int64     `json:"size"`
	Overwrite      bool      `json:"overwrite"`
	ExpectedSHA256 string    `json:"expectedSha256,omitempty"`
	Received       int64     `json:"received"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	State          string    `json:"state"`
	Error          string    `json:"error,omitempty"`
}

func (j *uploadSessionJournal) session() UploadSession {
	return UploadSession{
		ID:         j.ID,
		AccountID:  j.AccountID,
		RemotePath: j.RemotePath,
		LocalPath:  j.LocalPath,
		SourcePath: j.SourcePath,
		Size:       j.Size,
		Received:   j.Received,
		Overwrite:  j.Overwrite,
		SHA256:     j.ExpectedSHA256,
		CreatedAt:  j.CreatedAt,
		UpdatedAt:  j.UpdatedAt,
		State:      j.State,
	}
}

func validSessionID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// CreateUpload creates a chunked upload session with an empty staging part
// file under layout.Staging/uploads. size may be -1 when the client does not
// know the total length up front; expectedSHA256, when non-empty, is validated
// and later enforced by FinishUpload. The journal is written atomically after
// the part file is synced.
func (m *Manager) CreateUpload(accountID, remotePath string, size int64, overwrite bool, expectedSHA256 string) (*UploadSession, error) {
	if strings.TrimSpace(accountID) == "" {
		return nil, fmt.Errorf("%w: account id is required", model.ErrInvalidPath)
	}
	rp, err := normalizeRemotePath(remotePath)
	if err != nil {
		return nil, err
	}
	if size < -1 {
		return nil, fmt.Errorf("%w: upload size must be >= 0 (or -1 when unknown)", model.ErrInvalidPath)
	}
	expected, err := normalizeSHA256Option(expectedSHA256)
	if err != nil {
		return nil, fmt.Errorf("invalid expected sha256: %v: %w", err, model.ErrInvalidPath)
	}

	var id string
	for attempt := 0; attempt < 8; attempt++ {
		var rnd [12]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, fmt.Errorf("generate upload id: %w", err)
		}
		candidate := "upl_" + hex.EncodeToString(rnd[:])
		if _, err := os.Stat(m.uploadSessionJSONPath(candidate)); errors.Is(err, os.ErrNotExist) {
			id = candidate
			break
		}
	}
	if id == "" {
		return nil, fmt.Errorf("generate upload id: exhausted attempts")
	}

	partPath := m.uploadSessionPartPath(id)
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create upload staging part: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(partPath)
		return nil, fmt.Errorf("sync upload staging part: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(partPath)
		return nil, err
	}

	now := m.now()
	j := &uploadSessionJournal{
		Version:        uploadSessionVersion,
		ID:             id,
		AccountID:      accountID,
		RemotePath:     rp,
		LocalPath:      partPath,
		Size:           size,
		Overwrite:      overwrite,
		ExpectedSHA256: expected,
		Received:       0,
		CreatedAt:      now,
		UpdatedAt:      now,
		State:          "staging",
	}
	if err := m.writeJSONAtomic(m.uploadSessionJSONPath(id), j); err != nil {
		_ = os.Remove(partPath)
		return nil, fmt.Errorf("write upload session: %w", err)
	}
	s := j.session()
	debuglog.Logf("upload", "chunked session created id=%s remote=%s size=%d overwrite=%t", s.ID, s.RemotePath, s.Size, s.Overwrite)
	return &s, nil
}

// GetUpload loads one upload session.
// SetUploadSourcePath records the original local source file for a session
// so the upload can be resumed or restarted after a failure.
func (m *Manager) SetUploadSourcePath(id, sourcePath string) error {
	j, err := m.readSessionJournal(id)
	if err != nil {
		return err
	}
	j.SourcePath = sourcePath
	j.UpdatedAt = m.now()
	return m.writeJSONAtomic(m.uploadSessionJSONPath(id), j)
}

func (m *Manager) GetUpload(id string) (*UploadSession, error) {
	j, err := m.readSessionJournal(id)
	if err != nil {
		return nil, err
	}
	s := j.session()
	return &s, nil
}

// AppendUpload appends chunk at exactly offset (the session's current
// Received). Out-of-order offsets return *OffsetError wrapping ErrConflict.
func (m *Manager) AppendUpload(id string, offset int64, chunk []byte, chunkSHA256 string) (*UploadSession, error) {
	if !validSessionID(id) {
		return nil, fmt.Errorf("%w: upload session %q", model.ErrNotFound, id)
	}
	unlock := m.sessionLock(id)
	defer unlock()

	j, err := m.readSessionJournal(id)
	if err != nil {
		return nil, err
	}
	if j.State != "staging" {
		return nil, fmt.Errorf("%w: upload session %s is %s, not staging", model.ErrConflict, id, j.State)
	}
	if offset < 0 || offset != j.Received {
		debuglog.Warnf("upload", "chunked append offset mismatch id=%s expected=%d actual=%d", id, j.Received, offset)
		return nil, &OffsetError{Expected: j.Received, Actual: offset}
	}
	if chunkSHA256 != "" {
		want, normErr := normalizeSHA256Option(chunkSHA256)
		if normErr != nil {
			return nil, fmt.Errorf("%w: invalid chunk sha256: %v", model.ErrIntegrity, normErr)
		}
		if got := sha256HexBytes(chunk); !strings.EqualFold(want, got) {
			return nil, integrityErr("chunk sha256 mismatch at offset %d: got %s want %s", offset, got, want)
		}
	}
	if j.Size >= 0 {
		if offset > j.Size || int64(len(chunk)) > j.Size-offset {
			return nil, integrityErr("chunk at offset %d of length %d exceeds declared upload size %d", offset, len(chunk), j.Size)
		}
	}

	f, err := os.OpenFile(j.LocalPath, os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: staging part missing for upload %s", model.ErrNotFound, id)
		}
		return nil, fmt.Errorf("open upload staging part: %w", err)
	}
	if len(chunk) > 0 {
		written, writeErr := f.WriteAt(chunk, offset)
		if writeErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("write upload chunk at %d: %w", offset, writeErr)
		}
		if written != len(chunk) {
			_ = f.Close()
			return nil, fmt.Errorf("short write to upload staging part: %d of %d bytes", written, len(chunk))
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("sync upload staging part: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	j.Received = offset + int64(len(chunk))
	j.UpdatedAt = m.now()
	j.State = "staging"
	j.Error = ""
	if err := m.writeJSONAtomic(m.uploadSessionJSONPath(id), j); err != nil {
		return nil, fmt.Errorf("write upload session: %w", err)
	}
	s := j.session()
	debuglog.Logf("upload", "chunked append id=%s offset=%d chunkBytes=%d received=%d size=%d", s.ID, offset, len(chunk), s.Received, s.Size)
	return &s, nil
}

// FinishUpload finalizes a chunked upload session and uploads the staged file
// through UploadStaged. On success the session journal is deleted while the
// staged LocalPath file is kept for the caller to promote or remove. On failure
// the session returns to state "staging" so FinishUpload can be retried (the
// staged-upload journal keeps any provider checkpoint).
func (m *Manager) FinishUpload(ctx context.Context, id string, prov providers.Provider, expectedETag string, onProgress func(done, total int64)) (*UploadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if prov == nil {
		return nil, fmt.Errorf("finish upload: nil provider")
	}
	if !validSessionID(id) {
		return nil, fmt.Errorf("%w: upload session %q", model.ErrNotFound, id)
	}
	unlock := m.sessionLock(id)
	defer unlock()

	j, err := m.readSessionJournal(id)
	if err != nil {
		return nil, err
	}
	switch j.State {
	case "staging", "uploading", "paused":
		// "uploading" can be left behind by a crash during FinishUpload.
	default:
		return nil, fmt.Errorf("%w: upload session %s is %s", model.ErrConflict, id, j.State)
	}

	if j.Size >= 0 && j.Received != j.Size {
		return nil, fmt.Errorf("%w: incomplete upload: received %d of %d bytes", model.ErrConflict, j.Received, j.Size)
	}
	size := j.Received
	if size < 0 {
		return nil, integrityErr("upload session %s has negative size", id)
	}

	info, err := os.Stat(j.LocalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: staging part missing for upload %s", model.ErrIntegrity, id)
		}
		return nil, fmt.Errorf("stat upload staging part: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, integrityErr("upload staging path is not a regular file")
	}
	if info.Size() < size {
		return nil, integrityErr("upload staging part is truncated: %d of %d bytes", info.Size(), size)
	}
	if info.Size() > size {
		if err := os.Truncate(j.LocalPath, size); err != nil {
			return nil, fmt.Errorf("truncate upload staging part: %w", err)
		}
	}

	actualSHA256, actualSize, err := SHA256File(j.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("checksum upload staging part: %w", err)
	}
	if actualSize != size {
		return nil, integrityErr("upload staging part size %d does not match received %d", actualSize, size)
	}
	if j.ExpectedSHA256 != "" && !strings.EqualFold(j.ExpectedSHA256, actualSHA256) {
		ierr := integrityErr("upload sha256 %s does not match expected %s", actualSHA256, j.ExpectedSHA256)
		j.State = "failed"
		j.Error = ierr.Error()
		j.UpdatedAt = m.now()
		_ = m.writeJSONAtomic(m.uploadSessionJSONPath(id), j)
		return nil, ierr
	}

	j.State = "uploading"
	j.Error = ""
	j.UpdatedAt = m.now()
	if err := m.writeJSONAtomic(m.uploadSessionJSONPath(id), j); err != nil {
		return nil, fmt.Errorf("write upload session: %w", err)
	}

	debuglog.Logf("upload", "chunked finish start id=%s remote=%s received=%d size=%d", id, j.RemotePath, j.Received, size)
	res, upErr := m.UploadStaged(ctx, prov, j.LocalPath, UploadStagedOptions{
		AccountID:    j.AccountID,
		RemotePath:   j.RemotePath,
		Size:         size,
		SHA256:       actualSHA256,
		Overwrite:    j.Overwrite,
		ExpectedETag: expectedETag,
		OnProgress:   onProgress,
	})
	if upErr != nil {
		debuglog.Warnf("upload", "chunked finish failed id=%s remote=%s err=%v", id, j.RemotePath, upErr)
		j.State = "staging"
		j.Error = upErr.Error()
		j.UpdatedAt = m.now()
		_ = m.writeJSONAtomic(m.uploadSessionJSONPath(id), j)
		return nil, upErr
	}
	if err := os.Remove(m.uploadSessionJSONPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove upload session: %w", err)
	}
	debuglog.Logf("upload", "chunked finish done id=%s remote=%s size=%d verified=%t verification=%s resumed=%t resumable=%t", id, j.RemotePath, res.Size, res.Verified, res.Verification, res.Resumed, res.Resumable)
	return res, nil
}

// AbortUpload removes a session's staging part and journal. Aborting an
// unknown session is a no-op.
func (m *Manager) AbortUpload(id string) error {
	if !validSessionID(id) {
		return fmt.Errorf("%w: upload session %q", model.ErrNotFound, id)
	}
	unlock := m.sessionLock(id)
	defer unlock()

	j, err := m.readSessionJournal(id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		// Corrupt journal: remove it and the deterministic part path.
		_ = os.Remove(m.uploadSessionJSONPath(id))
		_ = os.Remove(m.uploadSessionPartPath(id))
		return nil
	}
	localPath := j.LocalPath
	if err := os.Remove(m.uploadSessionJSONPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove upload session: %w", err)
	}
	if err := os.Remove(localPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove upload staging part: %w", err)
	}
	m.removeUploadJournalsForStaging(localPath)
	debuglog.Logf("upload", "chunked session aborted id=%s remote=%s received=%d", id, j.RemotePath, j.Received)
	return nil
}

// ListUploadSessions returns all pending (not done) chunked upload sessions,
// newest first.
func (m *Manager) ListUploadSessions() []UploadSession {
	out := make([]UploadSession, 0)
	entries, err := os.ReadDir(m.uploadSessionDir())
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		j, err := m.readSessionJournal(id)
		if err != nil || j.State == "done" {
			continue
		}
		out = append(out, j.session())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Manager) readSessionJournal(id string) (*uploadSessionJournal, error) {
	if !validSessionID(id) {
		return nil, fmt.Errorf("%w: upload session %q", model.ErrNotFound, id)
	}
	raw, err := os.ReadFile(m.uploadSessionJSONPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: upload session %s", model.ErrNotFound, id)
		}
		return nil, fmt.Errorf("read upload session: %w", err)
	}
	var j uploadSessionJournal
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("parse upload session %s: %w", id, err)
	}
	if j.Version != uploadSessionVersion || j.ID != id {
		return nil, integrityErr("upload session journal %s is invalid", id)
	}
	if j.LocalPath != m.uploadSessionPartPath(id) {
		return nil, integrityErr("upload session %s staging path mismatch", id)
	}
	if j.State == "" {
		j.State = "staging"
	}
	return &j, nil
}

func (m *Manager) removeUploadJournalsForStaging(stagingPath string) {
	entries, err := os.ReadDir(m.uploadJournalDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		key := strings.TrimSuffix(e.Name(), ".json")
		jp := m.uploadJournalPath(key)
		raw, err := os.ReadFile(jp)
		if err != nil {
			continue
		}
		var j uploadJournal
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if j.StagingPath == stagingPath && !m.isInFlight("upload:"+key) {
			_ = os.Remove(jp)
		}
	}
}
