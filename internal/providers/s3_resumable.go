package providers

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

const (
	defaultPartSize              = 8 << 20
	s3ResumableCheckpointVersion = 1
	s3ResumableMaxAttempts       = 3
	s3ResumableMaxParts          = 10000
)

// s3RetryBackoff is the base delay between transient request retries. It is a
// package variable so tests can shorten it if needed.
var s3RetryBackoff = 50 * time.Millisecond

var (
	_ ChecksumProvider  = (*S3Provider)(nil)
	_ ResumableUploader = (*S3Provider)(nil)
)

// s3Checkpoint is the opaque resume state persisted by the caller via
// ResumableUploadOptions.OnCheckpoint.
type s3Checkpoint struct {
	Version   int                `json:"version"`
	Path      string             `json:"path"`
	Size      int64              `json:"size"`
	SHA256    string             `json:"sha256"`
	UploadID  string             `json:"uploadId"`
	PartSize  int64              `json:"partSize"`
	Parts     []s3CheckpointPart `json:"parts"`
	CreatedAt time.Time          `json:"createdAt"`
}

type s3CheckpointPart struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
	MD5        string `json:"md5"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
}

type s3InitiateMultipartUploadResult struct {
	UploadID string `xml:"UploadId"`
}

type s3ListPartsResult struct {
	IsTruncated          bool           `xml:"IsTruncated"`
	NextPartNumberMarker int            `xml:"NextPartNumberMarker"`
	Parts                []s3ListedPart `xml:"Part"`
}

type s3ListedPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
	Size       int64  `xml:"Size"`
}

type s3CompleteMultipartUpload struct {
	XMLName xml.Name                  `xml:"CompleteMultipartUpload"`
	Xmlns   string                    `xml:"xmlns,attr,omitempty"`
	Parts   []s3CompleteMultipartPart `xml:"Part"`
}

type s3CompleteMultipartPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

type s3CompleteMultipartUploadResult struct {
	ETag string `xml:"ETag"`
}

// ---------------------------------------------------------------- checksums

// RemoteChecksum returns the integrity metadata S3 exposes for a HEAD object.
func (p *S3Provider) RemoteChecksum(ctx context.Context, remote string) (RemoteChecksum, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" || remote == "" {
		return RemoteChecksum{}, fmt.Errorf("%w: S3 root is a directory", model.ErrNotFile)
	}
	_, cs, err := p.headObjectWithChecksum(ctx, remote)
	return cs, err
}

// headObjectWithChecksum performs a retrying HEAD request and returns both
// normalized file metadata and the checksum headers exposed by the service.
func (p *S3Provider) headObjectWithChecksum(ctx context.Context, remote string) (model.RemoteFile, RemoteChecksum, error) {
	remote = model.NormalizePath(remote)
	key := p.keyForRemote(remote)
	resp, err := p.doRetry(ctx, "stat object", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return model.RemoteFile{}, RemoteChecksum{}, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		file := s3FileFromHead(remote, resp)
		cs := s3ChecksumFromHead(resp)
		if cs.Size < 0 {
			cs.Size = file.Size
		}
		s3DrainClose(resp)
		return file, cs, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		s3DrainClose(resp)
		return model.RemoteFile{}, RemoteChecksum{}, fmt.Errorf("%w: S3 object %s", model.ErrNotFound, remote)
	}
	err = s3StatusError("stat object", resp)
	_ = resp.Body.Close()
	return model.RemoteFile{}, RemoteChecksum{}, err
}

// s3ContentLength returns the response Content-Length, falling back to the
// parsed header value and 0 when it is missing or invalid.
func s3ContentLength(resp *http.Response) int64 {
	size := resp.ContentLength
	if raw := strings.TrimSpace(resp.Header.Get("Content-Length")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			size = parsed
		}
	}
	if size < 0 {
		size = 0
	}
	return size
}

// s3ChecksumFromHead parses ETag and optional x-amz-checksum-* headers from a
// HEAD response into RemoteChecksum; a 32-hex ETag is also reported as MD5.
func s3ChecksumFromHead(resp *http.Response) RemoteChecksum {
	cs := RemoteChecksum{
		Size: s3ContentLength(resp),
		ETag: strings.TrimSpace(resp.Header.Get("ETag")),
	}
	norm := s3NormalizeETag(cs.ETag)
	if s3IsHex(norm, 32) {
		cs.MD5 = strings.ToLower(norm)
	}
	if v, ok := s3DecodeBase64Checksum(resp.Header.Get("x-amz-checksum-sha256"), 32); ok {
		cs.SHA256 = v
	}
	if v, ok := s3DecodeBase64Checksum(resp.Header.Get("x-amz-checksum-sha1"), 20); ok {
		cs.SHA1 = v
	}
	return cs
}

// s3DecodeBase64Checksum decodes a base64 SHA checksum header, returning
// lowercase hex only when the decoded length matches expectedLen.
func s3DecodeBase64Checksum(raw string, expectedLen int) (string, bool) {
	raw = strings.Trim(strings.TrimSpace(raw), `"`)
	if raw == "" {
		return "", false
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(raw)
	}
	if err != nil || len(data) != expectedLen {
		return "", false
	}
	return hex.EncodeToString(data), true
}

// s3NormalizeETag strips weak prefixes and surrounding quotes from an ETag.
func s3NormalizeETag(etag string) string {
	etag = strings.TrimSpace(etag)
	etag = strings.TrimPrefix(etag, "W/")
	return strings.Trim(etag, `"`)
}

// s3IsHex reports whether s is exactly n hexadecimal characters.
func s3IsHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// s3ParseMultipartETag splits an S3 multipart ETag of the form "md5-N" into
// its hex digest and part count, reporting ok=false for non-multipart ETags.
func s3ParseMultipartETag(etag string) (hash string, parts int, ok bool) {
	norm := s3NormalizeETag(etag)
	idx := strings.LastIndex(norm, "-")
	if idx <= 0 || idx == len(norm)-1 {
		return "", 0, false
	}
	hash = norm[:idx]
	if !s3IsHex(hash, 32) {
		return "", 0, false
	}
	n, err := strconv.Atoi(norm[idx+1:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return strings.ToLower(hash), n, true
}

// s3ExpectedMultipartETag computes the ETag S3 should return for the uploaded
// parts: the MD5 of their concatenated raw MD5 digests plus the part count.
func s3ExpectedMultipartETag(parts []s3CheckpointPart) (string, error) {
	h := md5.New()
	for _, part := range parts {
		raw, err := hex.DecodeString(part.MD5)
		if err != nil || len(raw) != md5.Size {
			return "", fmt.Errorf("S3 multipart ETag: invalid local MD5 for part %d", part.PartNumber)
		}
		_, _ = h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)) + "-" + strconv.Itoa(len(parts)), nil
}

// --------------------------------------------------------------- retry logic

// s3RetryableStatus reports whether an HTTP status is transient (429 or 5xx).
func s3RetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// s3SleepContext waits for d or returns ctx.Err() if the context ends first.
func s3SleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// doRetry issues a request and retries transient network errors and retryable
// HTTP statuses (429 and 5xx) up to s3ResumableMaxAttempts total attempts.
// The returned response is always the final response; callers still map
// non-2xx statuses through s3StatusError.
func (p *S3Provider) doRetry(ctx context.Context, op, method, key string, query map[string]string, body []byte, headers map[string]string) (*http.Response, error) {
	var lastErr error
	for attempt := 1; attempt <= s3ResumableMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := p.do(ctx, op, method, key, query, body, headers)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			lastErr = err
			if attempt == s3ResumableMaxAttempts {
				return nil, lastErr
			}
		} else if s3RetryableStatus(resp.StatusCode) && attempt < s3ResumableMaxAttempts {
			s3DrainClose(resp)
		} else {
			return resp, nil
		}
		if err := s3SleepContext(ctx, s3RetryBackoff*time.Duration(attempt)); err != nil {
			return nil, err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w: S3 %s failed after retries", model.ErrUnavailable, op)
}

// ------------------------------------------------------------ multipart API

// uploadPart uploads one multipart part with Content-MD5 and verifies that a
// returned 32-hex ETag matches the local MD5, returning ErrIntegrity otherwise.
func (p *S3Provider) uploadPart(ctx context.Context, key, uploadID string, partNumber int, data []byte) (string, error) {
	sum := md5.Sum(data)
	md5Hex := hex.EncodeToString(sum[:])
	headers := map[string]string{
		"Content-MD5": base64.StdEncoding.EncodeToString(sum[:]),
	}
	query := map[string]string{
		"partNumber": strconv.Itoa(partNumber),
		"uploadId":   uploadID,
	}
	resp, err := p.doRetry(ctx, "upload part", http.MethodPut, key, query, data, headers)
	if err != nil {
		return "", err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", s3StatusError("upload part", resp)
	}
	etag := s3NormalizeETag(resp.Header.Get("ETag"))
	if etag != "" && s3IsHex(etag, 32) && !strings.EqualFold(etag, md5Hex) {
		return "", fmt.Errorf("%w: S3 upload part %d ETag %s does not match local MD5 %s", model.ErrIntegrity, partNumber, etag, md5Hex)
	}
	return etag, nil
}

// createMultipartUpload initiates an S3 multipart session and returns its
// upload ID, decoding either a result or an XML error body.
func (p *S3Provider) createMultipartUpload(ctx context.Context, key, contentType string) (string, error) {
	headers := map[string]string{}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	resp, err := p.doRetry(ctx, "create multipart upload", http.MethodPost, key, map[string]string{"uploads": ""}, nil, headers)
	if err != nil {
		return "", err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", s3StatusError("create multipart upload", resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("S3 create multipart upload: read response: %w", err)
	}
	var doc s3InitiateMultipartUploadResult
	if err := xml.Unmarshal(body, &doc); err == nil {
		if uploadID := strings.TrimSpace(doc.UploadID); uploadID != "" {
			return uploadID, nil
		}
	}
	var errDoc s3ErrorDoc
	if xml.Unmarshal(body, &errDoc) == nil && strings.TrimSpace(errDoc.Code) != "" {
		return "", s3Error("create multipart upload", 0, errDoc.Code, errDoc.Message)
	}
	return "", fmt.Errorf("S3 create multipart upload: response missing uploadId")
}

// listMultipartParts pages through an upload's accepted parts keyed by part
// number so resume can validate local checkpoint entries against remote state.
func (p *S3Provider) listMultipartParts(ctx context.Context, key, uploadID string) (map[int]s3ListedPart, error) {
	parts := make(map[int]s3ListedPart)
	marker := ""
	for page := 0; page < s3MaxListPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		query := map[string]string{"uploadId": uploadID}
		if marker != "" {
			query["part-number-marker"] = marker
		}
		resp, err := p.doRetry(ctx, "list parts", http.MethodGet, key, query, nil, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := s3StatusError("list parts", resp)
			_ = resp.Body.Close()
			return nil, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		s3DrainClose(resp)
		if readErr != nil {
			return nil, fmt.Errorf("S3 list parts: read response: %w", readErr)
		}
		var result s3ListPartsResult
		if err := xml.Unmarshal(body, &result); err != nil {
			return nil, fmt.Errorf("S3 list parts: decode response: %w", err)
		}
		for _, part := range result.Parts {
			part.ETag = s3NormalizeETag(part.ETag)
			if part.PartNumber > 0 {
				parts[part.PartNumber] = part
			}
		}
		if !result.IsTruncated {
			break
		}
		next := result.NextPartNumberMarker
		if next <= 0 {
			for n := range parts {
				if n > next {
					next = n
				}
			}
		}
		if next <= 0 || strconv.Itoa(next) == marker {
			break
		}
		marker = strconv.Itoa(next)
	}
	return parts, nil
}

// completeMultipartUpload commits the ordered part list and returns the final
// ETag from the response body or header.
func (p *S3Provider) completeMultipartUpload(ctx context.Context, key, uploadID string, parts []s3CheckpointPart) (string, error) {
	doc := s3CompleteMultipartUpload{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Parts: make([]s3CompleteMultipartPart, 0, len(parts)),
	}
	for _, part := range parts {
		doc.Parts = append(doc.Parts, s3CompleteMultipartPart{
			PartNumber: part.PartNumber,
			ETag:       `"` + s3NormalizeETag(part.ETag) + `"`,
		})
	}
	payload, err := xml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("S3 complete multipart upload: encode request: %w", err)
	}
	payload = append([]byte(xml.Header), payload...)
	headers := map[string]string{"Content-Type": "application/xml"}
	resp, err := p.doRetry(ctx, "complete multipart upload", http.MethodPost, key, map[string]string{"uploadId": uploadID}, payload, headers)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := s3StatusError("complete multipart upload", resp)
		_ = resp.Body.Close()
		return "", err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	etagHeader := s3NormalizeETag(resp.Header.Get("ETag"))
	s3DrainClose(resp)
	if readErr != nil {
		return "", fmt.Errorf("S3 complete multipart upload: read response: %w", readErr)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		var errDoc s3ErrorDoc
		if xml.Unmarshal(trimmed, &errDoc) == nil && strings.TrimSpace(errDoc.Code) != "" {
			return "", s3Error("complete multipart upload", 0, errDoc.Code, errDoc.Message)
		}
		var result s3CompleteMultipartUploadResult
		if xml.Unmarshal(trimmed, &result) == nil {
			if etag := s3NormalizeETag(result.ETag); etag != "" {
				return etag, nil
			}
		}
	}
	return etagHeader, nil
}

// abortMultipartUpload best-effort aborts a multipart session using a detached
// timeout context so cleanup still runs when the caller's context is canceled.
func (p *S3Provider) abortMultipartUpload(ctx context.Context, key, uploadID string) {
	if uploadID == "" {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	resp, err := p.doRetry(cleanupCtx, "abort multipart upload", http.MethodDelete, key, map[string]string{"uploadId": uploadID}, nil, nil)
	if err != nil {
		return
	}
	s3DrainClose(resp)
}

// -------------------------------------------------------------- destination

// checkS3ResumableDestination enforces overwrite=false before uploads start,
// rejecting existing objects, directory markers and non-empty prefixes with
// ErrAlreadyExists.
func (p *S3Provider) checkS3ResumableDestination(ctx context.Context, remote, key string, overwrite bool) error {
	resp, err := p.doRetry(ctx, "check object", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		isDir := strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Type")), "application/x-directory")
		s3DrainClose(resp)
		if !overwrite || isDir {
			return fmt.Errorf("%w: S3 object %s", model.ErrAlreadyExists, remote)
		}
		return nil
	}
	if resp.StatusCode != http.StatusNotFound {
		err := s3StatusError("check object", resp)
		_ = resp.Body.Close()
		return err
	}
	s3DrainClose(resp)

	// HEAD 404 may still be a directory/prefix with child objects.
	result, err := p.listPage(ctx, key+"/", "", "", 1)
	if err != nil {
		return err
	}
	if len(result.Contents) > 0 || len(result.CommonPrefixes) > 0 {
		return fmt.Errorf("%w: S3 directory %s", model.ErrAlreadyExists, remote)
	}
	return nil
}

// -------------------------------------------------------------- resumable

func (p *S3Provider) nowUTC() time.Time {
	if p.now != nil {
		return p.now().UTC()
	}
	return time.Now().UTC()
}

// parseS3Checkpoint validates an opaque S3 checkpoint against the current
// destination path, size and SHA-256; mismatched or malformed state reports
// ok=false so the upload starts a fresh multipart session.
func parseS3Checkpoint(data []byte, remote string, size int64, wantSHA string) (*s3Checkpoint, bool) {
	if len(data) == 0 {
		return nil, false
	}
	var cp s3Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil, false
	}
	if cp.Version != s3ResumableCheckpointVersion || cp.UploadID == "" || cp.PartSize <= 0 {
		return nil, false
	}
	if model.NormalizePath(cp.Path) != remote || cp.Size != size {
		return nil, false
	}
	if !strings.EqualFold(strings.TrimSpace(cp.SHA256), wantSHA) {
		return nil, false
	}
	if cp.PartSize > size && size > 0 {
		// A part size larger than the file is harmless for a single part, but
		// reject nonsensical checkpoints.
		if cp.Parts != nil && len(cp.Parts) > 1 {
			return nil, false
		}
	}
	if cp.Parts == nil {
		cp.Parts = make([]s3CheckpointPart, 0)
	}
	return &cp, true
}

// emitCheckpoint marshals cp and forwards it to the callback when present.
func (p *S3Provider) emitCheckpoint(cp *s3Checkpoint, cb func([]byte) error) error {
	if cb == nil {
		return nil
	}
	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	return cb(data)
}

// ResumableUpload uploads src using S3 multipart upload with resumable
// checkpoints and integrity verification. Parts are uploaded sequentially and
// the opaque checkpoint is emitted after each durable part (and on session
// creation); resuming validates path, size and SHA-256 then matches accepted
// checkpoint parts against the remote ListParts response before continuing.
// Completion verifies the remote size plus the recomputed multipart ETag,
// single-part ETag/MD5, or exposed SHA-256 checksum, returning ErrIntegrity on
// mismatch.
func (p *S3Provider) ResumableUpload(ctx context.Context, src io.ReaderAt, opts ResumableUploadOptions) (*ResumableUploadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if src == nil {
		return nil, errors.New("S3 upload: nil source")
	}
	remote := model.NormalizePath(opts.Path)
	debuglog.Logf("provider", "s3 resumable start remote=%s size=%d checkpointPresent=%t overwrite=%t", remote, opts.Size, len(opts.Checkpoint) > 0, opts.Overwrite)
	if remote == "/" || remote == "" {
		return nil, fmt.Errorf("%w: cannot upload to S3 root", model.ErrInvalidPath)
	}
	if opts.Size < 0 {
		return nil, fmt.Errorf("S3 upload %s: negative size %d", remote, opts.Size)
	}
	key := p.keyForRemote(remote)
	if err := p.checkS3ResumableDestination(ctx, remote, key, opts.Overwrite); err != nil {
		return nil, err
	}
	wantSHA := strings.ToLower(strings.TrimSpace(opts.SHA256))
	if opts.Size == 0 {
		return p.resumableUploadZero(ctx, remote, key, opts, wantSHA)
	}

	var (
		cp        *s3Checkpoint
		resumed   bool
		done      int64
		totalPart int
	)
	if parsed, ok := parseS3Checkpoint(opts.Checkpoint, remote, opts.Size, wantSHA); ok {
		remoteParts, err := p.listMultipartParts(ctx, key, parsed.UploadID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				// Upload session expired or belongs to another bucket/key.
				cp = nil
			} else {
				return nil, err
			}
		} else {
			resumed = true
			totalPart = int((opts.Size + parsed.PartSize - 1) / parsed.PartSize)
			if totalPart > s3ResumableMaxParts {
				return nil, fmt.Errorf("S3 upload %s: too many parts (%d) for part size %d", remote, totalPart, parsed.PartSize)
			}
			byNumber := make(map[int]s3CheckpointPart, len(parsed.Parts))
			for _, part := range parsed.Parts {
				byNumber[part.PartNumber] = part
			}
			accepted := make([]s3CheckpointPart, 0, len(parsed.Parts))
			for i := 1; i <= totalPart; i++ {
				localPart, ok := byNumber[i]
				if !ok || localPart.PartNumber != i || localPart.Size <= 0 {
					break
				}
				expectedSize := parsed.PartSize
				if remaining := opts.Size - int64(i-1)*parsed.PartSize; remaining < expectedSize {
					expectedSize = remaining
				}
				if localPart.Size != expectedSize {
					break
				}
				remotePart, ok := remoteParts[i]
				if !ok || remotePart.Size != localPart.Size {
					break
				}
				if !strings.EqualFold(s3NormalizeETag(remotePart.ETag), s3NormalizeETag(localPart.ETag)) {
					break
				}
				accepted = append(accepted, localPart)
				done += localPart.Size
			}
			parsed.Parts = accepted
			debuglog.Logf("provider", "s3 resumable resumed remote=%s acceptedParts=%d done=%d totalParts=%d", remote, len(accepted), done, totalPart)
			cp = parsed
		}
	}

	if cp == nil {
		partSize := p.partSize
		if partSize <= 0 {
			partSize = defaultPartSize
		}
		totalPart = int((opts.Size + partSize - 1) / partSize)
		if totalPart > s3ResumableMaxParts {
			return nil, fmt.Errorf("S3 upload %s: too many parts (%d) for part size %d", remote, totalPart, partSize)
		}
		uploadID, err := p.createMultipartUpload(ctx, key, s3MimeForName(model.BaseName(remote), ""))
		if err != nil {
			return nil, err
		}
		cp = &s3Checkpoint{
			Version:   s3ResumableCheckpointVersion,
			Path:      remote,
			Size:      opts.Size,
			SHA256:    wantSHA,
			UploadID:  uploadID,
			PartSize:  partSize,
			Parts:     make([]s3CheckpointPart, 0),
			CreatedAt: p.nowUTC(),
		}
		debuglog.Logf("provider", "s3 resumable session created remote=%s partSize=%d totalParts=%d", remote, partSize, totalPart)
		if err := p.emitCheckpoint(cp, opts.OnCheckpoint); err != nil {
			return nil, fmt.Errorf("S3 upload %s: persist checkpoint: %w", remote, err)
		}
		resumed = false
		done = 0
	}

	if opts.OnProgress != nil && done > 0 {
		opts.OnProgress(done)
	}

	for partNumber := len(cp.Parts) + 1; partNumber <= totalPart; partNumber++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		offset := int64(partNumber-1) * cp.PartSize
		n := cp.PartSize
		if remaining := opts.Size - offset; remaining < n {
			n = remaining
		}
		if n <= 0 {
			p.abortMultipartUpload(ctx, key, cp.UploadID)
			return nil, fmt.Errorf("%w: S3 upload %s: invalid part %d size", model.ErrIntegrity, remote, partNumber)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(io.NewSectionReader(src, offset, n), buf); err != nil {
			return nil, fmt.Errorf("S3 upload %s: read part %d: %w", remote, partNumber, err)
		}
		md5sum := md5.Sum(buf)
		localMD5 := hex.EncodeToString(md5sum[:])
		localSHA := sha256Hex(buf)

		etag, err := p.uploadPart(ctx, key, cp.UploadID, partNumber, buf)
		if err != nil {
			if errors.Is(err, model.ErrIntegrity) {
				p.abortMultipartUpload(ctx, key, cp.UploadID)
			}
			return nil, err
		}
		cp.Parts = append(cp.Parts, s3CheckpointPart{
			PartNumber: partNumber,
			ETag:       etag,
			MD5:        localMD5,
			SHA256:     localSHA,
			Size:       n,
		})
		debuglog.Logf("provider", "s3 resumable part uploaded remote=%s part=%d/%d size=%d checkpointParts=%d", remote, partNumber, totalPart, n, len(cp.Parts))
		if err := p.emitCheckpoint(cp, opts.OnCheckpoint); err != nil {
			// Preserve the remote session so the caller can resume.
			return nil, fmt.Errorf("S3 upload %s: persist checkpoint: %w", remote, err)
		}
		done += n
		if opts.OnProgress != nil {
			opts.OnProgress(done)
		}
	}

	if len(cp.Parts) != totalPart {
		p.abortMultipartUpload(ctx, key, cp.UploadID)
		return nil, fmt.Errorf("%w: S3 upload %s: incomplete part set (%d/%d)", model.ErrIntegrity, remote, len(cp.Parts), totalPart)
	}
	for i, part := range cp.Parts {
		if part.PartNumber != i+1 {
			p.abortMultipartUpload(ctx, key, cp.UploadID)
			return nil, fmt.Errorf("%w: S3 upload %s: part numbering gap", model.ErrIntegrity, remote)
		}
	}
	expectedETag, err := s3ExpectedMultipartETag(cp.Parts)
	if err != nil {
		p.abortMultipartUpload(ctx, key, cp.UploadID)
		return nil, fmt.Errorf("%w: %v", model.ErrIntegrity, err)
	}

	completeETag, err := p.completeMultipartUpload(ctx, key, cp.UploadID, cp.Parts)
	if err != nil {
		return nil, err
	}
	if hash, count, ok := s3ParseMultipartETag(completeETag); ok {
		expHash, expCount := splitS3MultipartETag(expectedETag)
		if count != expCount || !strings.EqualFold(hash, expHash) {
			p.abortMultipartUpload(ctx, key, cp.UploadID)
			return nil, fmt.Errorf("%w: S3 upload %s: complete ETag %s does not match expected %s", model.ErrIntegrity, remote, completeETag, expectedETag)
		}
	}

	file, cs, err := p.headObjectWithChecksum(ctx, remote)
	if err != nil {
		return nil, err
	}
	verification, err := verifyS3MultipartResult(src, opts.Size, wantSHA, cs, expectedETag)
	if err != nil {
		debuglog.Warnf("provider", "s3 resumable verification failed remote=%s err=%v", remote, err)
		p.abortMultipartUpload(ctx, key, cp.UploadID)
		return nil, err
	}
	debuglog.Logf("provider", "s3 resumable verified remote=%s verification=%s parts=%d resumed=%t", remote, verification, len(cp.Parts), resumed)
	return &ResumableUploadResult{
		File:         file,
		Verified:     true,
		Verification: verification,
		Checksum:     cs,
		Resumed:      resumed,
	}, nil
}

// splitS3MultipartETag returns the digest and part count of a multipart ETag,
// or empty values when etag is not in multipart form.
func splitS3MultipartETag(etag string) (string, int) {
	hash, count, ok := s3ParseMultipartETag(etag)
	if !ok {
		return "", 0
	}
	return hash, count
}

// s3MD5FromReaderAt computes the lowercase hex MD5 of size bytes from src.
func s3MD5FromReaderAt(src io.ReaderAt, size int64) (string, error) {
	h := md5.New()
	if size > 0 {
		if _, err := io.Copy(h, io.NewSectionReader(src, 0, size)); err != nil {
			return "", fmt.Errorf("S3 upload: hash source: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifyS3MultipartResult checks the remote size and any multipart ETag,
// single-part ETag/MD5 or SHA-256 exposed after commit, returning the name of
// the strongest verification that matched or an error wrapping ErrIntegrity.
func verifyS3MultipartResult(src io.ReaderAt, size int64, wantSHA string, cs RemoteChecksum, expectedMultipartETag string) (string, error) {
	if cs.Size != size {
		return "", fmt.Errorf("%w: S3 remote size %d does not match expected %d", model.ErrIntegrity, cs.Size, size)
	}
	shaVerified := false
	if wantSHA != "" && cs.SHA256 != "" {
		if !strings.EqualFold(cs.SHA256, wantSHA) {
			return "", fmt.Errorf("%w: S3 remote SHA-256 %s does not match expected %s", model.ErrIntegrity, cs.SHA256, wantSHA)
		}
		shaVerified = true
	}
	multipartVerified := false
	tagVerified := false
	if hash, count, ok := s3ParseMultipartETag(cs.ETag); ok {
		expHash, expCount := splitS3MultipartETag(expectedMultipartETag)
		if count != expCount || !strings.EqualFold(hash, expHash) {
			return "", fmt.Errorf("%w: S3 remote multipart ETag %s does not match expected %s", model.ErrIntegrity, cs.ETag, expectedMultipartETag)
		}
		multipartVerified = true
	} else if norm := s3NormalizeETag(cs.ETag); s3IsHex(norm, 32) || cs.MD5 != "" {
		remoteMD5 := strings.ToLower(norm)
		if cs.MD5 != "" {
			remoteMD5 = strings.ToLower(cs.MD5)
		}
		actualMD5, err := s3MD5FromReaderAt(src, size)
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(remoteMD5, actualMD5) {
			return "", fmt.Errorf("%w: S3 remote MD5 %s does not match expected %s", model.ErrIntegrity, remoteMD5, actualMD5)
		}
		tagVerified = true
	}
	switch {
	case multipartVerified:
		return "size+multipart_etag", nil
	case shaVerified:
		return "size+sha256", nil
	case tagVerified:
		return "size+etag", nil
	default:
		return "size", nil
	}
}

// resumableUploadZero handles zero-byte uploads with a single PUT and verifies
// the empty MD5 ETag and any exposed SHA-256 checksum.
func (p *S3Provider) resumableUploadZero(ctx context.Context, remote, key string, opts ResumableUploadOptions, wantSHA string) (*ResumableUploadResult, error) {
	emptyMD5 := md5.Sum(nil)
	headers := map[string]string{
		"Content-Type": s3MimeForName(model.BaseName(remote), ""),
		"Content-MD5":  base64.StdEncoding.EncodeToString(emptyMD5[:]),
	}
	resp, err := p.doRetry(ctx, "put object", http.MethodPut, key, nil, []byte{}, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := s3StatusError("put object", resp)
		_ = resp.Body.Close()
		return nil, err
	}
	s3DrainClose(resp)

	file, cs, err := p.headObjectWithChecksum(ctx, remote)
	if err != nil {
		return nil, err
	}
	if cs.Size != 0 {
		return nil, fmt.Errorf("%w: S3 remote size %d does not match expected 0", model.ErrIntegrity, cs.Size)
	}
	shaVerified := false
	if cs.SHA256 != "" {
		expectedSHA := wantSHA
		if expectedSHA == "" {
			expectedSHA = sha256Hex(nil)
		}
		if !strings.EqualFold(cs.SHA256, expectedSHA) {
			return nil, fmt.Errorf("%w: S3 remote SHA-256 %s does not match expected %s", model.ErrIntegrity, cs.SHA256, expectedSHA)
		}
		shaVerified = true
	}
	tagVerified := false
	if norm := s3NormalizeETag(cs.ETag); s3IsHex(norm, 32) {
		if !strings.EqualFold(norm, hex.EncodeToString(emptyMD5[:])) {
			return nil, fmt.Errorf("%w: S3 remote ETag %s does not match empty MD5", model.ErrIntegrity, cs.ETag)
		}
		tagVerified = true
	}
	verification := "size"
	if tagVerified {
		verification = "size+etag"
	} else if shaVerified {
		verification = "size+sha256"
	}
	debuglog.Logf("provider", "s3 resumable verified (empty) remote=%s verification=%s", remote, verification)
	return &ResumableUploadResult{
		File:         file,
		Verified:     true,
		Verification: verification,
		Checksum:     cs,
		Resumed:      false,
	}, nil
}
