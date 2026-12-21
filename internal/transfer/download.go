package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

// DefaultDownloadChunkSize is the default sequential fetch size for downloads.
const DefaultDownloadChunkSize int64 = 8 << 20

// DownloadOptions configures a resumable download to a local destination.
type DownloadOptions struct {
	// AccountID scopes the journal key; RemotePath is provider-relative
	// (for example "/Docs/a.bin").
	AccountID  string
	RemotePath string
	// Destination is the final local path; a leading ~ is expanded and missing
	// parent directories are created when the file is published.
	Destination string
	// ETag and Size are optional preconditions from the caller. If ETag is
	// non-empty and the provider reports a different one, the download fails
	// with ErrConflict; if Size is positive it must match the remote size.
	ETag string
	Size int64
	// ChunkSize is the sequential fetch size; values <=0 use
	// DefaultDownloadChunkSize (8 MiB).
	ChunkSize int64
	// VerifyChecksum defaults to true (the zero value verifies). Use
	// DisableChecksumVerify to explicitly opt out of remote checksum checks.
	VerifyChecksum        bool
	DisableChecksumVerify bool
	// OnProgress reports cumulative downloaded and total bytes; it may be nil.
	OnProgress func(done, total int64)
}

// DownloadResult describes a completed download.
type DownloadResult struct {
	// Destination is the published absolute local path and Size is its byte
	// count.
	Destination string `json:"destination"`
	Size        int64  `json:"size"`
	// SHA256, MD5 and SHA1 are the lowercase hex digests of the complete file.
	SHA256 string `json:"sha256"`
	MD5    string `json:"md5"`
	SHA1   string `json:"sha1"`
	// Verified is true when local prefix/full-file checks and any provider
	// exposed remote checksums matched; Verification names the checks used.
	Verified     bool   `json:"verified"`
	Verification string `json:"verification"`
	// Resumed reports that a verified partial part file was reused, and
	// BytesFetched counts bytes downloaded during this call.
	Resumed      bool  `json:"resumed"`
	BytesFetched int64 `json:"bytesFetched"`
}

type downloadJournal struct {
	Version      int       `json:"version"`
	Kind         string    `json:"kind"`
	Key          string    `json:"key"`
	AccountID    string    `json:"accountId"`
	RemotePath   string    `json:"remotePath"`
	Destination  string    `json:"destination"`
	ETag         string    `json:"etag"`
	Size         int64     `json:"size"`
	ChunkSize    int64     `json:"chunkSize"`
	Done         int64     `json:"done"`
	PrefixSHA256 string    `json:"prefixSha256"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	State        string    `json:"state"`
	Error        string    `json:"error,omitempty"`
}

func downloadKey(accountID, remotePath, destination string) string {
	return hashIdentity(accountID, remotePath, destination)
}

func (j *downloadJournal) validFor(key, accountID, remotePath, destination string) bool {
	return j.Version == journalVersion &&
		j.Kind == "download" &&
		j.Key == key &&
		j.AccountID == accountID &&
		j.RemotePath == remotePath &&
		j.Destination == destination
}

// Download fetches remotePath into opts.Destination sequentially with
// resumable journaling and integrity verification.
//
// The part file is kept under layout.Tmp and a JSON journal under layout.State,
// so interrupted transfers resume from a verified prefix hash rather than
// mixing bytes from different remote versions; an ETag/size change discards
// the partial data. A download is guarded against concurrent duplicates for
// the same account/remote/destination. Checksums are fetched from the provider
// when available and compared against the locally hashed part file before the
// part is atomically published to opts.Destination; publishing failures leave
// the journal paused for a later retry. Transient provider errors are retried
// with exponential backoff, while cancellation and permanent sentinel errors
// stop immediately.
func (m *Manager) Download(ctx context.Context, prov providers.Provider, opts DownloadOptions) (*DownloadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if prov == nil {
		return nil, fmt.Errorf("download: nil provider")
	}
	if strings.TrimSpace(opts.AccountID) == "" {
		return nil, fmt.Errorf("%w: account id is required", model.ErrInvalidPath)
	}
	remotePath, err := normalizeRemotePath(opts.RemotePath)
	if err != nil {
		return nil, err
	}
	dest, err := resolveLocalPath(opts.Destination)
	if err != nil {
		return nil, err
	}
	chunkSize := opts.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultDownloadChunkSize
	}
	debuglog.Logf("transfer", "download start account=%s remote=%s dest=%s chunkSize=%d expectedSize=%d etagPresent=%t", opts.AccountID, remotePath, dest, chunkSize, opts.Size, opts.ETag != "")

	stat, err := prov.Stat(ctx, remotePath)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", remotePath, err)
	}
	if stat.IsDir {
		return nil, fmt.Errorf("%w: %s is a directory", model.ErrNotFile, remotePath)
	}
	if stat.Size < 0 {
		return nil, fmt.Errorf("%w: remote file %s has invalid size %d", model.ErrIntegrity, remotePath, stat.Size)
	}
	size := stat.Size
	if opts.Size > 0 && opts.Size != size {
		debuglog.Warnf("transfer", "download size mismatch remote=%s expected=%d actual=%d", remotePath, opts.Size, size)
		return nil, fmt.Errorf("%w: expected remote size %d, actual %d", model.ErrConflict, opts.Size, size)
	}
	effectiveETag := stat.ETag
	if opts.ETag != "" {
		if stat.ETag != "" && stat.ETag != opts.ETag {
			debuglog.Warnf("transfer", "download etag mismatch remote=%s", remotePath)
			return nil, fmt.Errorf("%w: remote etag changed for %s", model.ErrConflict, remotePath)
		}
		if effectiveETag == "" {
			effectiveETag = opts.ETag
		}
	}

	key := downloadKey(opts.AccountID, remotePath, dest)
	guardKey := "download:" + key
	if !m.tryAcquire(guardKey) {
		return nil, fmt.Errorf("%w: download already in progress for %s", model.ErrConflict, remotePath)
	}
	defer m.release(guardKey)

	// Replace stale journals targeting the same destination from another remote.
	m.cleanupStaleDownloadJournals(key, opts.AccountID, dest)

	journalPath := m.downloadJournalPath(key)
	partPath := m.downloadPartPath(key)

	var journal *downloadJournal
	raw, readErr := os.ReadFile(journalPath)
	if readErr == nil {
		var existing downloadJournal
		if json.Unmarshal(raw, &existing) == nil {
			journal = &existing
		} else {
			_ = os.Remove(journalPath)
			_ = os.Remove(partPath)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("read download journal: %w", readErr)
	}

	if journal != nil {
		valid := journal.validFor(key, opts.AccountID, remotePath, dest)
		sameVersion := journal.ETag == effectiveETag && journal.Size == size
		if !valid || !sameVersion || journal.Done < 0 || journal.Done > size {
			debuglog.Logf("transfer", "download resume discarded remote=%s journalValid=%t sameVersion=%t journalDone=%d journalSize=%d etagChanged=%t", remotePath, valid, sameVersion, journal.Done, journal.Size, journal.ETag != effectiveETag)
			// Remote changed or journal is not usable: discard partial data so
			// bytes from different versions are never mixed.
			_ = os.Remove(journalPath)
			_ = os.Remove(partPath)
			journal = nil
		}
	}

	var h hash.Hash
	var startOffset int64
	resumed := false

	if journal != nil {
		hResume, ok := m.tryResumeDownloadPart(partPath, journal.Done, journal.PrefixSHA256, size)
		if ok {
			h = hResume
			startOffset = journal.Done
			resumed = startOffset > 0
			debuglog.Logf("transfer", "download resume remote=%s done=%d size=%d prefixHashValid=true resumed=%t", remotePath, journal.Done, size, resumed)
			journal.ChunkSize = chunkSize
			journal.State = "downloading"
			journal.Error = ""
			journal.UpdatedAt = m.now()
			if err := m.writeJSONAtomic(journalPath, journal); err != nil {
				return nil, fmt.Errorf("write download journal: %w", err)
			}
		} else {
			debuglog.Logf("transfer", "download resume prefix invalid remote=%s done=%d size=%d prefixHashValid=false", remotePath, journal.Done, size)
			_ = os.Remove(journalPath)
			_ = os.Remove(partPath)
			journal = nil
		}
	}

	if journal == nil {
		if err := createFreshPart(partPath); err != nil {
			return nil, err
		}
		h = sha256.New()
		now := m.now()
		journal = &downloadJournal{
			Version:      journalVersion,
			Kind:         "download",
			Key:          key,
			AccountID:    opts.AccountID,
			RemotePath:   remotePath,
			Destination:  dest,
			ETag:         effectiveETag,
			Size:         size,
			ChunkSize:    chunkSize,
			Done:         0,
			PrefixSHA256: hex.EncodeToString(h.Sum(nil)), // sha256("")
			CreatedAt:    now,
			UpdatedAt:    now,
			State:        "downloading",
		}
		if err := m.writeJSONAtomic(journalPath, journal); err != nil {
			_ = os.Remove(partPath)
			return nil, fmt.Errorf("write download journal: %w", err)
		}
		startOffset = 0
		resumed = false
		debuglog.Logf("transfer", "download fresh start remote=%s size=%d", remotePath, size)
	}

	partFile, err := os.OpenFile(partPath, os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open download part: %w", err)
	}

	offset := startOffset
	var bytesFetched int64
	for offset < size {
		if err := ctx.Err(); err != nil {
			m.markDownloadPaused(journalPath, journal, err)
			_ = partFile.Close()
			return nil, err
		}
		n := chunkSize
		if remaining := size - offset; remaining < n {
			n = remaining
		}
		data, err := m.readRangeRetry(ctx, prov, remotePath, offset, n)
		if err != nil {
			m.markDownloadPaused(journalPath, journal, err)
			_ = partFile.Close()
			return nil, fmt.Errorf("read range %s at %d: %w", remotePath, offset, err)
		}
		if int64(len(data)) != n {
			ierr := integrityErr("short read at offset %d: got %d bytes, want %d", offset, len(data), n)
			m.markDownloadFailed(journalPath, journal, ierr)
			_ = partFile.Close()
			return nil, ierr
		}
		if written, err := partFile.WriteAt(data, offset); err != nil {
			m.markDownloadPaused(journalPath, journal, err)
			_ = partFile.Close()
			return nil, fmt.Errorf("write download part at %d: %w", offset, err)
		} else if written != len(data) {
			werr := fmt.Errorf("short write to download part at %d: %d of %d bytes", offset, written, len(data))
			m.markDownloadPaused(journalPath, journal, werr)
			_ = partFile.Close()
			return nil, werr
		}
		// Flush before advancing the journal so a crash can only leave extra
		// bytes beyond journal.Done, which resume truncates away.
		if err := partFile.Sync(); err != nil {
			m.markDownloadPaused(journalPath, journal, err)
			_ = partFile.Close()
			return nil, fmt.Errorf("sync download part: %w", err)
		}
		if _, err := h.Write(data); err != nil {
			_ = partFile.Close()
			return nil, err
		}
		offset += int64(len(data))
		bytesFetched += int64(len(data))
		journal.Done = offset
		journal.PrefixSHA256 = hex.EncodeToString(h.Sum(nil))
		journal.ChunkSize = chunkSize
		journal.State = "downloading"
		journal.Error = ""
		journal.UpdatedAt = m.now()
		if err := m.writeJSONAtomic(journalPath, journal); err != nil {
			_ = partFile.Close()
			return nil, fmt.Errorf("write download journal: %w", err)
		}
		if opts.OnProgress != nil {
			opts.OnProgress(offset, size)
		}
	}
	if err := partFile.Sync(); err != nil {
		m.markDownloadPaused(journalPath, journal, err)
		_ = partFile.Close()
		return nil, fmt.Errorf("sync download part: %w", err)
	}
	if err := partFile.Close(); err != nil {
		m.markDownloadPaused(journalPath, journal, err)
		return nil, fmt.Errorf("close download part: %w", err)
	}

	if journal.Done != size {
		ierr := integrityErr("download incomplete: journal done %d of %d bytes", journal.Done, size)
		m.markDownloadFailed(journalPath, journal, ierr)
		return nil, ierr
	}

	sha256Hex, md5Hex, sha1Hex, actualSize, err := ComputeFileChecksums(partPath)
	if err != nil {
		m.markDownloadPaused(journalPath, journal, err)
		return nil, fmt.Errorf("hash download part: %w", err)
	}
	if actualSize != size {
		ierr := integrityErr("download part size %d does not match expected %d", actualSize, size)
		m.markDownloadFailed(journalPath, journal, ierr)
		return nil, ierr
	}
	if !strings.EqualFold(sha256Hex, hex.EncodeToString(h.Sum(nil))) {
		ierr := integrityErr("download sha256 mismatch between incremental and final hashing")
		m.markDownloadFailed(journalPath, journal, ierr)
		return nil, ierr
	}

	verification, verifyErr := m.verifyDownloadChecksums(ctx, prov, remotePath, partPath, size, sha256Hex, md5Hex, sha1Hex, opts)
	if verifyErr != nil {
		debuglog.Warnf("transfer", "download verification failed remote=%s err=%v", remotePath, verifyErr)
	} else {
		debuglog.Logf("transfer", "download verified remote=%s verification=%s size=%d", remotePath, verification, size)
	}
	if verifyErr != nil {
		if errors.Is(verifyErr, model.ErrIntegrity) {
			m.markDownloadFailed(journalPath, journal, verifyErr)
		} else {
			m.markDownloadPaused(journalPath, journal, verifyErr)
		}
		return nil, verifyErr
	}

	debuglog.Logf("transfer", "download publishing remote=%s dest=%s bytesFetched=%d resumed=%t", remotePath, dest, bytesFetched, resumed)
	if err := publishPart(partPath, dest, key); err != nil {
		m.markDownloadPaused(journalPath, journal, err)
		return nil, fmt.Errorf("publish download to %s: %w", dest, err)
	}
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove download journal: %w", err)
	}

	debuglog.Logf("transfer", "download done remote=%s dest=%s size=%d verified=true verification=%s resumed=%t bytesFetched=%d", remotePath, dest, size, verification, resumed, bytesFetched)
	return &DownloadResult{
		Destination:  dest,
		Size:         size,
		SHA256:       sha256Hex,
		MD5:          md5Hex,
		SHA1:         sha1Hex,
		Verified:     true,
		Verification: verification,
		Resumed:      resumed,
		BytesFetched: bytesFetched,
	}, nil
}

// CancelDownload removes the temporary part file and journal for a download.
// It returns ErrConflict if the same download is currently in flight and treats
// missing part/journal files as already canceled.
func (m *Manager) CancelDownload(accountID, remotePath, destination string) error {
	if strings.TrimSpace(accountID) == "" {
		return fmt.Errorf("%w: account id is required", model.ErrInvalidPath)
	}
	rp, err := normalizeRemotePath(remotePath)
	if err != nil {
		return err
	}
	dest, err := resolveLocalPath(destination)
	if err != nil {
		return err
	}
	key := downloadKey(accountID, rp, dest)
	guardKey := "download:" + key
	if !m.tryAcquire(guardKey) {
		return fmt.Errorf("%w: download already in progress for %s", model.ErrConflict, rp)
	}
	defer m.release(guardKey)
	if err := os.Remove(m.downloadPartPath(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove download part: %w", err)
	}
	if err := os.Remove(m.downloadJournalPath(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove download journal: %w", err)
	}
	return nil
}

// DownloadResumable reports whether a previous attempt left a usable
// journal + partial file that a fresh Download call would resume from.
func (m *Manager) DownloadResumable(accountID, remotePath, destination string) bool {
	rp, err := normalizeRemotePath(remotePath)
	if err != nil {
		return false
	}
	dest, err := resolveLocalPath(destination)
	if err != nil {
		return false
	}
	key := downloadKey(accountID, rp, dest)
	raw, err := os.ReadFile(m.downloadJournalPath(key))
	if err != nil {
		return false
	}
	var j downloadJournal
	if json.Unmarshal(raw, &j) != nil {
		return false
	}
	if !j.validFor(key, accountID, rp, dest) || j.Done <= 0 {
		return false
	}
	st, err := os.Stat(m.downloadPartPath(key))
	return err == nil && st.Size() > 0
}

func (m *Manager) verifyDownloadChecksums(ctx context.Context, prov providers.Provider, remotePath, partPath string, size int64, sha256Hex, md5Hex, sha1Hex string, opts DownloadOptions) (string, error) {
	if opts.DisableChecksumVerify {
		// Local prefix/chunk SHA-256 integrity was verified incrementally and
		// against the complete file above; no remote metadata was consulted.
		return "sha256", nil
	}
	cp, ok := prov.(providers.ChecksumProvider)
	if !ok {
		return "sha256+size", nil
	}
	cs, err := cp.RemoteChecksum(ctx, remotePath)
	if err != nil {
		if errors.Is(err, model.ErrNotSupported) || errors.Is(err, model.ErrNotFound) {
			return "sha256+size", nil
		}
		return "", fmt.Errorf("remote checksum %s: %w", remotePath, err)
	}
	if cs.Size != size {
		return "", integrityErr("remote size %d does not match local size %d", cs.Size, size)
	}
	f, err := os.Open(partPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	matched, err := matchChecksumFields(f, size, sha256Hex, md5Hex, sha1Hex, cs)
	if err != nil {
		return "", err
	}
	if len(matched) == 0 {
		return "sha256+size", nil
	}
	return "sha256+" + strings.Join(matched, "+"), nil
}

// matchChecksumFields compares every non-empty checksum exposed by cs against
// the local digests and returns the list of matched fields.
func matchChecksumFields(f io.ReaderAt, size int64, localSHA256, localMD5, localSHA1 string, cs providers.RemoteChecksum) ([]string, error) {
	matched := make([]string, 0, 4)
	if v := normalizeChecksumHex(cs.MD5); v != "" {
		if !strings.EqualFold(v, localMD5) {
			return nil, integrityErr("remote md5 %s does not match local md5 %s", v, localMD5)
		}
		matched = append(matched, "md5")
	}
	if v := normalizeChecksumHex(cs.SHA1); v != "" {
		if !strings.EqualFold(v, localSHA1) {
			return nil, integrityErr("remote sha1 %s does not match local sha1 %s", v, localSHA1)
		}
		matched = append(matched, "sha1")
	}
	if v := normalizeChecksumHex(cs.SHA256); v != "" {
		if !strings.EqualFold(v, localSHA256) {
			return nil, integrityErr("remote sha256 %s does not match local sha256 %s", v, localSHA256)
		}
		matched = append(matched, "sha256")
	}
	if v := normalizeChecksumHex(cs.ContentHash); v != "" {
		got, err := DropboxContentHash(f, size)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(v, got) {
			return nil, integrityErr("remote content hash %s does not match local content hash %s", v, got)
		}
		matched = append(matched, "content_hash")
	}
	return matched, nil
}

func (m *Manager) readRangeRetry(ctx context.Context, prov providers.Provider, remotePath string, offset, n int64) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < retryAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := prov.ReadRange(ctx, remotePath, offset, n)
		if err == nil {
			return data, nil
		}
		lastErr = err
		debuglog.Logf("transfer", "download readRange retry remote=%s offset=%d attempt=%d err=%v", remotePath, offset, attempt+1, err)
		if !isRetryable(err, ctx) {
			break
		}
		if attempt == retryAttempts-1 {
			break
		}
		if err := m.doSleep(ctx, retryDelay(attempt)); err != nil {
			return nil, err
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	if ctxErr := ctx.Err(); ctxErr != nil && lastErr != nil && !errors.Is(lastErr, ctxErr) {
		return nil, fmt.Errorf("%w: %v", ctxErr, lastErr)
	}
	return nil, lastErr
}

func createFreshPart(partPath string) error {
	if err := os.MkdirAll(filepath.Dir(partPath), 0o700); err != nil {
		return fmt.Errorf("create download part dir: %w", err)
	}
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("create download part: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync download part: %w", err)
	}
	return f.Close()
}

// tryResumeDownloadPart validates the existing prefix hash, truncates bytes
// beyond done and returns the incremental SHA-256 state plus the resume offset.
func (m *Manager) tryResumeDownloadPart(partPath string, done int64, prefix string, size int64) (hash.Hash, bool) {
	if done < 0 || done > size || prefix == "" {
		return nil, false
	}
	f, err := os.OpenFile(partPath, os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < done {
		return nil, false
	}
	h := sha256.New()
	if done > 0 {
		if err := hashFilePrefix(f, h, done); err != nil {
			return nil, false
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, prefix) {
		return nil, false
	}
	if info.Size() > done {
		if err := f.Truncate(done); err != nil {
			return nil, false
		}
		if err := f.Sync(); err != nil {
			return nil, false
		}
	}
	return h, true
}

func (m *Manager) markDownloadPaused(journalPath string, journal *downloadJournal, cause error) {
	if journal == nil {
		return
	}
	debuglog.Logf("transfer", "download paused remote=%s done=%d size=%d err=%v", journal.RemotePath, journal.Done, journal.Size, cause)
	journal.State = "paused"
	if cause != nil {
		journal.Error = cause.Error()
	}
	journal.UpdatedAt = m.now()
	_ = m.writeJSONAtomic(journalPath, journal)
}

func (m *Manager) markDownloadFailed(journalPath string, journal *downloadJournal, cause error) {
	if journal == nil {
		return
	}
	debuglog.Warnf("transfer", "download failed remote=%s done=%d size=%d err=%v", journal.RemotePath, journal.Done, journal.Size, cause)
	journal.State = "failed"
	if cause != nil {
		journal.Error = cause.Error()
	}
	journal.UpdatedAt = m.now()
	_ = m.writeJSONAtomic(journalPath, journal)
}

// cleanupStaleDownloadJournals removes download journals for the same
// destination and account that belong to a different remote key.
func (m *Manager) cleanupStaleDownloadJournals(currentKey, accountID, destination string) {
	entries, err := os.ReadDir(m.downloadJournalDir())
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
		jp := filepath.Join(m.downloadJournalDir(), e.Name())
		raw, err := os.ReadFile(jp)
		if err != nil {
			continue
		}
		var j downloadJournal
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if j.AccountID != accountID || j.Destination != destination {
			continue
		}
		if m.isInFlight("download:" + key) {
			continue
		}
		if err := os.Remove(jp); err == nil || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(m.downloadPartPath(key))
		}
	}
}

// publishPart atomically moves partPath over destPath. On cross-device
// publish it copies through a hidden file in the destination directory and
// renames that over the destination, then removes the source part.
func publishPart(partPath, destPath, key string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	err := os.Rename(partPath, destPath)
	if err == nil {
		return nil
	}
	if isCrossDevice(err) {
		return publishPartCrossDevice(partPath, destPath, key)
	}
	if runtime.GOOS == "windows" {
		if renameErr := renameReplacing(partPath, destPath); renameErr == nil {
			return nil
		}
	}
	return err
}

// renameReplacing moves src over dest on platforms where os.Rename cannot
// replace an existing file (Windows). Unlike remove-then-rename, the old
// destination is first moved aside to a backup and restored if the rename
// fails, so a failed publish never destroys the user's existing file.
func renameReplacing(src, dest string) error {
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	backup := dest + ".skyfiles-backup"
	_ = os.Remove(backup)
	if err := os.Rename(dest, backup); err != nil {
		return err
	}
	if err := os.Rename(src, dest); err != nil {
		_ = os.Rename(backup, dest) // restore original
		return err
	}
	_ = os.Remove(backup)
	return nil
}

func publishPartCrossDevice(partPath, destPath, key string) error {
	src, err := os.Open(partPath)
	if err != nil {
		return err
	}
	defer src.Close()
	hidden := filepath.Join(filepath.Dir(destPath), ".skyfiles-"+key+".part")
	dst, err := os.OpenFile(hidden, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(hidden)
		}
	}()
	buf := make([]byte, hashBufferSize)
	if _, err := io.CopyBuffer(dst, src, buf); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if err := os.Rename(hidden, destPath); err != nil {
		if runtime.GOOS == "windows" {
			if renameErr := renameReplacing(hidden, destPath); renameErr == nil {
				cleanup = false
				if rmErr := os.Remove(partPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return rmErr
				}
				return nil
			}
		}
		return err
	}
	cleanup = false
	if err := os.Remove(partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
