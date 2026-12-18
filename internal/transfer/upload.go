package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const fallbackReadChunkSize = 4 << 20

// UploadStagedOptions configures upload of a staged local file.
type UploadStagedOptions struct {
	// AccountID scopes the journal key; RemotePath is provider-relative.
	AccountID  string
	RemotePath string
	// Size, when non-zero, must equal the staging file size. SHA256, when
	// non-empty, is an optional expected digest that must match the staging
	// file before any upload begins.
	Size   int64
	SHA256 string
	// Overwrite permits replacing an existing remote file. ExpectedETag, when
	// non-empty with Overwrite, requires the remote file to still exist with
	// that ETag or fail with ErrConflict.
	Overwrite    bool
	ExpectedETag string
	// OnProgress reports cumulative uploaded and total bytes; it may be nil.
	OnProgress func(done, total int64)
	// VerifyReadBack is kept for API compatibility; read-back verification is
	// enabled by default for fallback providers (the zero value means verify).
	VerifyReadBack bool
	// SkipReadBackVerify explicitly disables fallback read-back verification.
	SkipReadBackVerify bool
}

// UploadResult describes a completed staged upload.
type UploadResult struct {
	// File is the committed remote file metadata; Size is the staged byte count.
	File model.RemoteFile
	Size int64
	// SHA256, MD5 and SHA1 are lowercase hex local digests; MD5Hex mirrors MD5
	// for older callers that expect an explicit hex field.
	SHA256 string
	MD5    string
	SHA1   string
	MD5Hex string
	// Verified is true only after size and all available checks passed;
	// Verification names them. Resumed reports a reused provider checkpoint and
	// Resumable reports that the provider's multipart/resumable path was used.
	Verified     bool
	Verification string
	Resumed      bool
	Resumable    bool
}

type uploadJournal struct {
	Version            int             `json:"version"`
	Kind               string          `json:"kind"`
	Key                string          `json:"key"`
	AccountID          string          `json:"accountId"`
	RemotePath         string          `json:"remotePath"`
	StagingPath        string          `json:"stagingPath"`
	Size               int64           `json:"size"`
	SHA256             string          `json:"sha256"`
	Overwrite          bool            `json:"overwrite"`
	ExpectedETag       string          `json:"expectedEtag,omitempty"`
	ProviderCheckpoint json.RawMessage `json:"providerCheckpoint,omitempty"`
	Resumed            bool            `json:"resumed"`
	CreatedAt          time.Time       `json:"createdAt"`
	UpdatedAt          time.Time       `json:"updatedAt"`
	State              string          `json:"state"`
	Error              string          `json:"error,omitempty"`
}

func uploadKey(accountID, remotePath, sha256Hex string, size int64) string {
	return hashIdentity(accountID, remotePath, sha256Hex, fmt.Sprintf("%d", size))
}

func (j *uploadJournal) matches(key, accountID, remotePath, stagingPath, sha256Hex string, size int64, overwrite bool, expectedETag string) bool {
	return j.Version == journalVersion &&
		j.Kind == "upload" &&
		j.Key == key &&
		j.AccountID == accountID &&
		j.RemotePath == remotePath &&
		j.StagingPath == stagingPath &&
		j.SHA256 == sha256Hex &&
		j.Size == size &&
		j.Overwrite == overwrite &&
		j.ExpectedETag == expectedETag
}

// encodeCheckpoint stores JSON checkpoints verbatim in the json.RawMessage
// journal field. Arbitrary binary checkpoints are wrapped as a JSON string with
// a base64 prefix so the journal remains valid JSON.
func encodeCheckpoint(cp []byte) json.RawMessage {
	if len(cp) == 0 {
		return nil
	}
	if json.Valid(cp) {
		return append(json.RawMessage(nil), cp...)
	}
	encoded, _ := json.Marshal("b64:" + base64.StdEncoding.EncodeToString(cp))
	return json.RawMessage(encoded)
}

func decodeCheckpoint(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.HasPrefix(s, "b64:") {
			if decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "b64:")); err == nil {
				return decoded
			}
		}
	}
	return append([]byte(nil), raw...)
}

// UploadStaged uploads stagingPath to remotePath, using provider multipart
// checkpointing when available and verified whole-file upload/read-back
// otherwise. The staging file is never modified or deleted here.
//
// The staging file is hashed once to derive a journal key from account, remote
// path, SHA-256 and size. Providers implementing providers.ResumableUploader
// receive persisted opaque checkpoints after every durable remote step so a
// paused upload can resume; other providers retry transient failures, then
// verify remote size, read-back SHA-256 (unless disabled) and any exposed
// remote checksum before removing the journal. Integrity mismatches are marked
// failed, whereas transient/canceled uploads remain paused for retry. The
// caller is responsible for promoting or deleting the staging file.
func (m *Manager) UploadStaged(ctx context.Context, prov providers.Provider, stagingPath string, opts UploadStagedOptions) (*UploadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if prov == nil {
		return nil, fmt.Errorf("upload: nil provider")
	}
	if strings.TrimSpace(opts.AccountID) == "" {
		return nil, fmt.Errorf("%w: account id is required", model.ErrInvalidPath)
	}
	remotePath, err := normalizeRemotePath(opts.RemotePath)
	if err != nil {
		return nil, err
	}
	stagingAbs, err := resolveLocalPath(stagingPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(stagingAbs)
	if err != nil {
		return nil, fmt.Errorf("stat staging file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: staging path is not a regular file: %s", model.ErrNotFile, stagingAbs)
	}

	debuglog.Logf("upload", "staged upload start account=%s remote=%s staging=%s overwrite=%t expectedETagPresent=%t", opts.AccountID, remotePath, stagingAbs, opts.Overwrite, opts.ExpectedETag != "")
	sha256Hex, md5Hex, sha1Hex, size, err := ComputeFileChecksums(stagingAbs)
	if err != nil {
		return nil, fmt.Errorf("checksum staging file: %w", err)
	}
	if opts.Size != 0 && opts.Size != size {
		return nil, integrityErr("staging file size %d does not match expected size %d", size, opts.Size)
	}
	if strings.TrimSpace(opts.SHA256) != "" {
		expected, normErr := normalizeSHA256Option(opts.SHA256)
		if normErr != nil {
			return nil, fmt.Errorf("invalid expected sha256: %v: %w", normErr, model.ErrInvalidPath)
		}
		if !strings.EqualFold(expected, sha256Hex) {
			return nil, integrityErr("staging file sha256 %s does not match expected %s", sha256Hex, expected)
		}
	}

	key := uploadKey(opts.AccountID, remotePath, sha256Hex, size)
	guardKey := "upload:" + key
	if !m.tryAcquire(guardKey) {
		return nil, fmt.Errorf("%w: upload already in progress for %s", model.ErrConflict, remotePath)
	}
	defer m.release(guardKey)

	m.cleanupStaleUploadJournals(key, opts.AccountID, remotePath, stagingAbs)

	journalPath := m.uploadJournalPath(key)
	var existing *uploadJournal
	raw, readErr := os.ReadFile(journalPath)
	if readErr == nil {
		var loaded uploadJournal
		if json.Unmarshal(raw, &loaded) == nil {
			existing = &loaded
		} else {
			_ = os.Remove(journalPath)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("read upload journal: %w", readErr)
	}

	var j *uploadJournal
	if existing != nil && existing.matches(key, opts.AccountID, remotePath, stagingAbs, sha256Hex, size, opts.Overwrite, opts.ExpectedETag) {
		j = existing
	} else {
		if existing != nil {
			_ = os.Remove(journalPath)
		}
		now := m.now()
		j = &uploadJournal{
			Version:      journalVersion,
			Kind:         "upload",
			Key:          key,
			AccountID:    opts.AccountID,
			RemotePath:   remotePath,
			StagingPath:  stagingAbs,
			Size:         size,
			SHA256:       sha256Hex,
			Overwrite:    opts.Overwrite,
			ExpectedETag: opts.ExpectedETag,
			CreatedAt:    now,
			UpdatedAt:    now,
			State:        "uploading",
		}
	}
	hasCheckpoint := existing != nil && len(j.ProviderCheckpoint) > 0
	debuglog.Logf("upload", "staged upload journal remote=%s size=%d existingJournal=%t checkpointPresent=%t resumed=%t", remotePath, size, existing != nil, hasCheckpoint, j.Resumed)

	// Remote preconditions.
	rf, statErr := prov.Stat(ctx, remotePath)
	remoteExists := false
	if statErr == nil {
		if rf.IsDir {
			return nil, fmt.Errorf("%w: remote path is a directory: %s", model.ErrAlreadyExists, remotePath)
		}
		remoteExists = true
	} else if !errors.Is(statErr, model.ErrNotFound) {
		return nil, fmt.Errorf("stat %s: %w", remotePath, statErr)
	}
	uploader, isResumable := prov.(providers.ResumableUploader)
	if !opts.Overwrite && remoteExists {
		// A resumable multipart session can safely be resumed when the target
		// is either absent or the pre-existing object we already accepted.
		allowResume := isResumable && hasCheckpoint
		if !allowResume {
			debuglog.Warnf("upload", "staged upload conflict remote=%s resumable=%t checkpointPresent=%t", remotePath, isResumable, hasCheckpoint)
			return nil, fmt.Errorf("%w: %s", model.ErrAlreadyExists, remotePath)
		}
		debuglog.Logf("upload", "staged upload resuming existing remote remote=%s", remotePath)
	}
	if opts.Overwrite && opts.ExpectedETag != "" {
		if !remoteExists {
			return nil, fmt.Errorf("%w: remote file %s no longer exists", model.ErrConflict, remotePath)
		}
		if rf.ETag != opts.ExpectedETag {
			debuglog.Warnf("upload", "staged upload etag conflict remote=%s", remotePath)
			return nil, fmt.Errorf("%w: remote etag for %s changed", model.ErrConflict, remotePath)
		}
	}

	j.State = "uploading"
	j.Error = ""
	j.UpdatedAt = m.now()
	if hasCheckpoint {
		j.Resumed = true
	}
	if err := m.writeJSONAtomic(journalPath, j); err != nil {
		return nil, fmt.Errorf("write upload journal: %w", err)
	}

	if isResumable {
		debuglog.Logf("upload", "staged upload provider resumable remote=%s checkpointPresent=%t", remotePath, hasCheckpoint)
		return m.runResumableUpload(ctx, prov, uploader, stagingAbs, opts, j, journalPath, sha256Hex, md5Hex, sha1Hex)
	}
	debuglog.Logf("upload", "staged upload provider fallback remote=%s", remotePath)
	return m.runFallbackUpload(ctx, prov, stagingAbs, opts, j, journalPath, sha256Hex, md5Hex, sha1Hex)
}

func (m *Manager) runResumableUpload(ctx context.Context, prov providers.Provider, uploader providers.ResumableUploader, stagingAbs string, opts UploadStagedOptions, j *uploadJournal, journalPath, sha256Hex, md5Hex, sha1Hex string) (*UploadResult, error) {
	f, err := os.Open(stagingAbs)
	if err != nil {
		m.markUploadPaused(journalPath, j, err)
		return nil, fmt.Errorf("open staging file: %w", err)
	}
	defer f.Close()

	res, uploadErr := uploader.ResumableUpload(ctx, f, providers.ResumableUploadOptions{
		Path:       j.RemotePath,
		Size:       j.Size,
		Overwrite:  j.Overwrite,
		SHA256:     j.SHA256,
		Checkpoint: decodeCheckpoint(j.ProviderCheckpoint),
		OnCheckpoint: func(checkpoint []byte) error {
			prevRaw := j.ProviderCheckpoint
			prevState := j.State
			prevError := j.Error
			prevUpdated := j.UpdatedAt
			j.ProviderCheckpoint = encodeCheckpoint(checkpoint)
			j.State = "uploading"
			j.Error = ""
			j.UpdatedAt = m.now()
			debuglog.Logf("upload", "resumable checkpoint saved remote=%s checkpointBytes=%d", j.RemotePath, len(checkpoint))
			if err := m.writeJSONAtomic(journalPath, j); err != nil {
				j.ProviderCheckpoint = prevRaw
				j.State = prevState
				j.Error = prevError
				j.UpdatedAt = prevUpdated
				return err
			}
			return nil
		},
		OnProgress: func(done int64) {
			if opts.OnProgress == nil {
				return
			}
			if done < 0 {
				done = 0
			}
			if done > j.Size {
				done = j.Size
			}
			opts.OnProgress(done, j.Size)
		},
	})
	if uploadErr != nil {
		if errors.Is(uploadErr, model.ErrIntegrity) {
			m.markUploadFailed(journalPath, j, uploadErr)
		} else {
			m.markUploadPaused(journalPath, j, uploadErr)
		}
		return nil, uploadErr
	}
	if res == nil {
		ierr := integrityErr("resumable provider returned nil result")
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if !res.Verified {
		ierr := integrityErr("provider reported unverified upload for %s", j.RemotePath)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if res.File.IsDir {
		ierr := integrityErr("provider returned directory for uploaded file %s", j.RemotePath)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if res.File.Size != j.Size {
		ierr := integrityErr("provider reported remote size %d, expected %d", res.File.Size, j.Size)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if res.Checksum.Size != 0 && res.Checksum.Size != j.Size {
		ierr := integrityErr("provider checksum size %d does not match uploaded size %d", res.Checksum.Size, j.Size)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if _, err := matchChecksumFields(f, j.Size, sha256Hex, md5Hex, sha1Hex, res.Checksum); err != nil {
		m.markUploadFailed(journalPath, j, err)
		return nil, err
	}
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove upload journal: %w", err)
	}
	file := res.File
	if file.Path == "" {
		file.Path = j.RemotePath
	}
	if file.AccountID == "" {
		file.AccountID = j.AccountID
	}
	verification := res.Verification
	if verification == "" {
		verification = "provider"
	}
	debuglog.Logf("upload", "resumable upload done remote=%s size=%d verified=true verification=%s resumed=%t", j.RemotePath, j.Size, verification, res.Resumed)
	return &UploadResult{
		File:         file,
		Size:         j.Size,
		SHA256:       sha256Hex,
		MD5:          md5Hex,
		SHA1:         sha1Hex,
		MD5Hex:       md5Hex,
		Verified:     true,
		Verification: verification,
		Resumed:      res.Resumed,
		Resumable:    true,
	}, nil
}

func (m *Manager) runFallbackUpload(ctx context.Context, prov providers.Provider, stagingAbs string, opts UploadStagedOptions, j *uploadJournal, journalPath, sha256Hex, md5Hex, sha1Hex string) (*UploadResult, error) {
	var lastErr error
	for attempt := 0; attempt < retryAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			lastErr = err
			break
		}
		f, err := os.Open(stagingAbs)
		if err != nil {
			lastErr = err
			break
		}
		var done int64
		var reader io.Reader = f
		if opts.OnProgress != nil {
			reader = &progressReader{r: f, done: &done, total: j.Size, cb: opts.OnProgress}
		}
		uploadErr := prov.Upload(ctx, j.RemotePath, reader, j.Size, j.Overwrite)
		_ = f.Close()
		if uploadErr == nil {
			if opts.OnProgress != nil && done < j.Size {
				opts.OnProgress(j.Size, j.Size)
			}
			lastErr = nil
			break
		}
		lastErr = uploadErr
		debuglog.Logf("upload", "fallback upload attempt failed remote=%s attempt=%d err=%v", j.RemotePath, attempt+1, uploadErr)
		if !isRetryable(uploadErr, ctx) || attempt == retryAttempts-1 {
			break
		}
		if err := m.doSleep(ctx, retryDelay(attempt)); err != nil {
			lastErr = err
			break
		}
	}
	if lastErr != nil {
		if errors.Is(lastErr, model.ErrIntegrity) {
			m.markUploadFailed(journalPath, j, lastErr)
		} else {
			m.markUploadPaused(journalPath, j, lastErr)
		}
		return nil, lastErr
	}

	rf, err := m.remoteStatRetry(ctx, prov, j.RemotePath)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			ierr := integrityErr("uploaded file %s is missing on remote", j.RemotePath)
			m.markUploadFailed(journalPath, j, ierr)
			return nil, ierr
		}
		m.markUploadPaused(journalPath, j, err)
		return nil, fmt.Errorf("stat uploaded file: %w", err)
	}
	if rf.IsDir {
		ierr := integrityErr("uploaded path %s is a directory", j.RemotePath)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}
	if rf.Size != j.Size {
		ierr := integrityErr("remote size %d does not match uploaded size %d", rf.Size, j.Size)
		m.markUploadFailed(journalPath, j, ierr)
		return nil, ierr
	}

	if !opts.SkipReadBackVerify {
		remoteSHA, readErr := m.readbackSHA256(ctx, prov, j.RemotePath, j.Size)
		if readErr != nil {
			if errors.Is(readErr, model.ErrIntegrity) {
				m.markUploadFailed(journalPath, j, readErr)
			} else {
				m.markUploadPaused(journalPath, j, readErr)
			}
			return nil, readErr
		}
		if !strings.EqualFold(remoteSHA, j.SHA256) {
			ierr := integrityErr("read-back sha256 %s does not match local sha256 %s", remoteSHA, j.SHA256)
			m.markUploadFailed(journalPath, j, ierr)
			return nil, ierr
		}
		debuglog.Logf("upload", "fallback readback verified remote=%s size=%d", j.RemotePath, j.Size)
	}

	if cp, ok := prov.(providers.ChecksumProvider); ok {
		cs, csErr := cp.RemoteChecksum(ctx, j.RemotePath)
		if csErr == nil {
			f, openErr := os.Open(stagingAbs)
			if openErr == nil {
				if cs.Size != 0 && cs.Size != j.Size {
					_ = f.Close()
					ierr := integrityErr("remote checksum size %d does not match uploaded size %d", cs.Size, j.Size)
					m.markUploadFailed(journalPath, j, ierr)
					return nil, ierr
				}
				_, matchErr := matchChecksumFields(f, j.Size, sha256Hex, md5Hex, sha1Hex, cs)
				_ = f.Close()
				if matchErr != nil {
					m.markUploadFailed(journalPath, j, matchErr)
					return nil, matchErr
				}
			}
		}
	}

	verification := "sha256+readback"
	if opts.SkipReadBackVerify {
		verification = "sha256+size"
	}
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove upload journal: %w", err)
	}
	file := rf
	if file.Path == "" {
		file.Path = j.RemotePath
	}
	if file.AccountID == "" {
		file.AccountID = j.AccountID
	}
	return &UploadResult{
		File:         file,
		Size:         j.Size,
		SHA256:       sha256Hex,
		MD5:          md5Hex,
		SHA1:         sha1Hex,
		MD5Hex:       md5Hex,
		Verified:     true,
		Verification: verification,
		Resumed:      false,
		Resumable:    false,
	}, nil
}

type progressReader struct {
	r     io.Reader
	done  *int64
	total int64
	cb    func(done, total int64)
}

// Read consumes from the wrapped reader and reports cumulative progress,
// clamping the done count to total before invoking the callback.
func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		*p.done += int64(n)
		done := *p.done
		if done > p.total {
			done = p.total
		}
		if p.cb != nil {
			p.cb(done, p.total)
		}
	}
	return n, err
}

func (m *Manager) remoteStatRetry(ctx context.Context, prov providers.Provider, remotePath string) (model.RemoteFile, error) {
	var lastErr error
	for attempt := 0; attempt < retryAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return model.RemoteFile{}, err
		}
		rf, err := prov.Stat(ctx, remotePath)
		if err == nil {
			return rf, nil
		}
		lastErr = err
		if !isRetryable(err, ctx) || attempt == retryAttempts-1 {
			break
		}
		if err := m.doSleep(ctx, retryDelay(attempt)); err != nil {
			return model.RemoteFile{}, err
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return model.RemoteFile{}, lastErr
}

func (m *Manager) readbackSHA256(ctx context.Context, prov providers.Provider, remotePath string, size int64) (string, error) {
	var lastErr error
	for attempt := 0; attempt < retryAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		h := sha256.New()
		var offset int64
		var attemptErr error
		for offset < size {
			n := int64(fallbackReadChunkSize)
			if remaining := size - offset; remaining < n {
				n = remaining
			}
			data, err := prov.ReadRange(ctx, remotePath, offset, n)
			if err != nil {
				attemptErr = err
				break
			}
			if int64(len(data)) != n {
				// A short read is an actual read/integrity failure, not a
				// transport error we should hide by retrying.
				return "", integrityErr("read-back short read at offset %d: got %d bytes, want %d", offset, len(data), n)
			}
			_, _ = h.Write(data)
			offset += int64(len(data))
		}
		if attemptErr == nil {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		lastErr = attemptErr
		if !isRetryable(attemptErr, ctx) || attempt == retryAttempts-1 {
			break
		}
		if err := m.doSleep(ctx, retryDelay(attempt)); err != nil {
			return "", err
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return "", fmt.Errorf("read back %s: %w", remotePath, lastErr)
}

func (m *Manager) markUploadPaused(journalPath string, j *uploadJournal, cause error) {
	if j == nil {
		return
	}
	debuglog.Logf("upload", "staged upload paused remote=%s size=%d err=%v", j.RemotePath, j.Size, cause)
	j.State = "paused"
	if cause != nil {
		j.Error = cause.Error()
	}
	j.UpdatedAt = m.now()
	_ = m.writeJSONAtomic(journalPath, j)
}

func (m *Manager) markUploadFailed(journalPath string, j *uploadJournal, cause error) {
	if j == nil {
		return
	}
	debuglog.Warnf("upload", "staged upload integrity failure remote=%s size=%d err=%v", j.RemotePath, j.Size, cause)
	j.State = "failed"
	if cause != nil {
		j.Error = cause.Error()
	}
	j.UpdatedAt = m.now()
	_ = m.writeJSONAtomic(journalPath, j)
}

// DiscardUploadJournal removes a staged-upload journal (if present) and is
// useful when callers abandon a staging file without uploading it. The journal
// is located by account, normalized remote path, lowercase sha256Hex and size;
// stagingPath is accepted for API compatibility. It returns ErrConflict when
// the matching upload is currently in flight.
func (m *Manager) DiscardUploadJournal(accountID, remotePath, stagingPath, sha256Hex string, size int64) error {
	if strings.TrimSpace(accountID) == "" {
		return fmt.Errorf("%w: account id is required", model.ErrInvalidPath)
	}
	rp, err := normalizeRemotePath(remotePath)
	if err != nil {
		return err
	}
	_ = stagingPath
	key := uploadKey(accountID, rp, strings.ToLower(strings.TrimSpace(sha256Hex)), size)
	guardKey := "upload:" + key
	if !m.tryAcquire(guardKey) {
		return fmt.Errorf("%w: upload already in progress for %s", model.ErrConflict, rp)
	}
	defer m.release(guardKey)
	if err := os.Remove(m.uploadJournalPath(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// cleanupStaleUploadJournals discards upload journals for the same staging
// file/remote produced by an older content version (different key).
func (m *Manager) cleanupStaleUploadJournals(currentKey, accountID, remotePath, stagingPath string) {
	entries, err := os.ReadDir(m.uploadJournalDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		key := strings.TrimSuffix(e.Name(), ".json")
		if key == currentKey {
			continue
		}
		jp := filepath.Join(m.uploadJournalDir(), e.Name())
		raw, err := os.ReadFile(jp)
		if err != nil {
			continue
		}
		var j uploadJournal
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if j.AccountID != accountID || j.RemotePath != remotePath || j.StagingPath != stagingPath {
			continue
		}
		if m.isInFlight("upload:" + key) {
			continue
		}
		_ = os.Remove(jp)
	}
}
