package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const dropboxContentHashBlockSize = 4 * 1024 * 1024
const dropboxMaxRetries = 3

var (
	dropboxAPIBase     = "https://api.dropboxapi.com/2"
	dropboxContentBase = "https://content.dropboxapi.com/2"
	dropboxTokenURL    = "https://api.dropboxapi.com/oauth2/token"

	// dropboxUploadChunkSize is a package variable so tests can use small
	// chunks. Dropbox allows chunks up to 150 MiB; 8 MiB is a safe default.
	dropboxUploadChunkSize int64 = 8 << 20
	dropboxRetryBackoff          = 100 * time.Millisecond
)

func init() {
	providers.Register(providers.Registration{
		Spec: model.ProviderSpec{
			ID:          "dropbox",
			Name:        "Dropbox",
			Description: "Browse, stream and edit files in Dropbox, including shared folders mapped into your unified files view.",
			Color:       "#0061FF",
			Glyph:       "dropbox",
			OAuth:       true,
			DocsURL:     "https://www.dropbox.com/developers/documentation/http/documentation",
			Fields: []model.FieldSpec{
				{Key: "client_id", Label: "App key", Type: "text", Required: true, Placeholder: "Your Dropbox app key"},
				{Key: "client_secret", Label: "App secret (optional)", Type: "secret", Required: false, Secret: true},
				{Key: "refresh_token", Label: "Refresh token", Type: "secret", Required: true, Secret: true, Help: "Obtained once through the SkyFiles Dropbox sign-in flow (offline access)."},
			},
		},
		New: newDropbox,
	})
}

// Dropbox implements Provider for the Dropbox HTTP API v2.
type Dropbox struct {
	ts *tokenSource
	hc *http.Client
}

type dropboxMeta struct {
	Tag            string `json:".tag"`
	Name           string `json:"name"`
	PathDisplay    string `json:"path_display"`
	PathLower      string `json:"path_lower"`
	ID             string `json:"id"`
	Size           int64  `json:"size"`
	ServerModified string `json:"server_modified"`
	ClientModified string `json:"client_modified"`
	ContentHash    string `json:"content_hash"`
}

func newDropbox(account model.Account, secrets map[string]string) (providers.Provider, error) {
	if err := requireFields(map[string]string{"client_id": account.Config["client_id"], "refresh_token": secrets["refresh_token"]}, "client_id", "refresh_token"); err != nil {
		return nil, err
	}
	cfg := buildOAuthConfig(dropboxTokenURL, account.Config["client_id"], secrets["client_secret"], nil)
	hc := newHTTPClient()
	return &Dropbox{ts: newTokenSource(cfg, secrets["refresh_token"], hc), hc: hc}, nil
}

func dropboxAPIPath(remote string) string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return ""
	}
	return remote
}

func (d *Dropbox) rpc(ctx context.Context, endpoint string, arg any, out any) error {
	var payload []byte
	if arg != nil {
		payload, _ = json.Marshal(arg)
	} else {
		payload = []byte("null")
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.ts.Token(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, dropboxAPIBase+endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := d.hc.Do(req)
		if err != nil {
			return fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			d.ts.Invalidate()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return dropboxHTTPError(resp)
		}
		if out == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			return nil
		}
		return decodeJSON(resp, out)
	}
	return fmt.Errorf("%w: dropbox authorization failed", model.ErrAuth)
}

func (d *Dropbox) content(ctx context.Context, endpoint, apiArg string, body io.Reader, size int64, extraHeaders map[string]string, out io.Writer) (*http.Response, error) {
	if body != nil {
		if seeker, ok := body.(io.Seeker); ok {
			_, _ = seeker.Seek(0, io.SeekStart)
		}
	}
	tok, err := d.ts.Token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dropboxContentBase+endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Dropbox-API-Arg", apiArg)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if body != nil && size >= 0 {
		req.ContentLength = size
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		d.ts.Invalidate()
		return nil, fmt.Errorf("%w: dropbox access expired; retry", model.ErrAuth)
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && out == nil {
		return resp, nil
	}
	if resp.StatusCode != 200 && resp.StatusCode != http.StatusPartialContent {
		err := dropboxHTTPError(resp)
		_ = resp.Body.Close()
		return nil, err
	}
	if out != nil {
		_, err = io.Copy(out, resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		return nil, nil
	}
	return resp, nil
}

func dropboxHTTPError(resp *http.Response) error {
	body := readBody(resp)
	lower := strings.ToLower(body)
	tag := ""
	var parsed struct {
		ErrorSummary string `json:"error_summary"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)
	if parsed.ErrorSummary != "" {
		tag = parsed.ErrorSummary
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: dropbox: %s", model.ErrAuth, tag)
	case http.StatusNotFound, http.StatusGone:
		return fmt.Errorf("%w: dropbox: %s", model.ErrNotFound, tag)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: dropbox rate limited: %s", model.ErrUnavailable, tag)
	case http.StatusConflict:
		switch {
		case strings.Contains(lower, "not_found"):
			return fmt.Errorf("%w: dropbox: %s", model.ErrNotFound, tag)
		case strings.Contains(lower, "insufficient_space"):
			return fmt.Errorf("%w: dropbox storage full", model.ErrInsufficientStorage)
		case strings.Contains(lower, "conflict"), strings.Contains(lower, "already_exists"):
			return fmt.Errorf("%w: dropbox: %s", model.ErrAlreadyExists, tag)
		}
		return fmt.Errorf("%w: dropbox conflict: %s", model.ErrConflict, tag)
	case http.StatusForbidden:
		return fmt.Errorf("%w: dropbox: %s", model.ErrPermission, tag)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: dropbox: %s", model.ErrUnavailable, tag)
	}
	return fmt.Errorf("dropbox: HTTP %d: %s", resp.StatusCode, body)
}

func dropboxToRemote(f dropboxMeta) model.RemoteFile {
	rf := model.RemoteFile{
		Name:       f.Name,
		Path:       model.NormalizePath(f.PathDisplay),
		IsDir:      f.Tag == "folder",
		Size:       f.Size,
		ModifiedAt: parseTime(f.ServerModified),
		CreatedAt:  parseTime(f.ClientModified),
		ETag:       f.ContentHash,
	}
	if rf.ETag == "" {
		rf.ETag = f.ID + ":" + f.ServerModified
	}
	if rf.IsDir {
		rf.Size = 0
	} else {
		rf.MimeType = guessMime(f.Name, "")
	}
	rf.Kind = model.KindFor(rf.Name, rf.MimeType, rf.IsDir)
	return rf
}

// Test calls get_current_account and returns the account email, display name or
// a generic label.
func (d *Dropbox) Test(ctx context.Context) (string, error) {
	var out struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
	}
	if err := d.rpc(ctx, "/users/get_current_account", nil, &out); err != nil {
		return "", err
	}
	if out.Email != "" {
		return out.Email, nil
	}
	if out.DisplayName != "" {
		return out.DisplayName, nil
	}
	return "Dropbox", nil
}

// List returns direct children of remote by paging files/list_folder and
// continue calls, skipping deleted entries and including mounted folders.
func (d *Dropbox) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote != "/" {
		st, err := d.Stat(ctx, remote)
		if err != nil {
			return nil, err
		}
		if !st.IsDir {
			return nil, model.ErrNotDir
		}
	}
	type listResp struct {
		Entries []dropboxMeta `json:"entries"`
		Cursor  string        `json:"cursor"`
		HasMore bool          `json:"has_more"`
	}
	var page listResp
	if err := d.rpc(ctx, "/files/list_folder", map[string]any{
		"path":                           dropboxAPIPath(remote),
		"recursive":                      false,
		"include_deleted":                false,
		"include_mounted_folders":        true,
		"include_non_downloadable_files": false,
		"limit":                          2000,
	}, &page); err != nil {
		return nil, err
	}
	entries := append([]dropboxMeta{}, page.Entries...)
	for page.HasMore {
		var next listResp
		if err := d.rpc(ctx, "/files/list_folder/continue", map[string]any{"cursor": page.Cursor}, &next); err != nil {
			return nil, err
		}
		entries = append(entries, next.Entries...)
		page.HasMore, page.Cursor = next.HasMore, next.Cursor
	}
	out := make([]model.RemoteFile, 0, len(entries))
	for _, e := range entries {
		if e.Tag == "deleted" {
			continue
		}
		rf := dropboxToRemote(e)
		if rf.IsDir {
			rf.Path = model.JoinRemote(remote, rf.Name)
		}
		out = append(out, rf)
	}
	return out, nil
}

// Stat returns metadata for remote via get_metadata; the provider root is a
// synthetic folder.
func (d *Dropbox) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.RemoteFile{Name: "", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	var meta dropboxMeta
	if err := d.rpc(ctx, "/files/get_metadata", map[string]any{"path": dropboxAPIPath(remote), "include_media_info": false, "include_deleted": false}, &meta); err != nil {
		return model.RemoteFile{}, err
	}
	return dropboxToRemote(meta), nil
}

// ReadRange downloads up to length bytes at offset using Dropbox's Range
// support, slicing full responses when the server ignores Range and returning
// an empty slice for unsatisfiable ranges.
func (d *Dropbox) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return nil, model.ErrNotFile
	}
	if offset < 0 || length < 0 {
		return nil, model.ErrInvalidPath
	}
	if length == 0 {
		return []byte{}, nil
	}
	arg, _ := json.Marshal(map[string]any{"path": dropboxAPIPath(remote)})
	headers := map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)}
	resp, err := d.content(ctx, "/files/download", string(arg), nil, 0, headers, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return []byte{}, nil
	}
	if resp.StatusCode == http.StatusPartialContent {
		data, err := io.ReadAll(io.LimitReader(resp.Body, length))
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	// Server ignored Range: skip unwanted prefix and bound the read.
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
			if errors.Is(err, io.EOF) {
				return []byte{}, nil
			}
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, length))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return data, nil
}

// Upload uploads r to remote through the resumable session implementation to
// obtain verified content_hash and size integrity, deriving the size from r when
// unknown.
func (d *Dropbox) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return err
	}
	src, n, cleanup, err := prepareUploadSource(r, size)
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = d.ResumableUpload(ctx, src, providers.ResumableUploadOptions{
		Path:      remote,
		Size:      n,
		Overwrite: overwrite,
	})
	return err
}

// RemoteChecksum returns Dropbox's remote integrity metadata for a file.
func (d *Dropbox) RemoteChecksum(ctx context.Context, remote string) (providers.RemoteChecksum, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return providers.RemoteChecksum{}, model.ErrNotFile
	}
	var meta dropboxMeta
	if err := d.rpc(ctx, "/files/get_metadata", map[string]any{
		"path":               dropboxAPIPath(remote),
		"include_media_info": false,
		"include_deleted":    false,
	}, &meta); err != nil {
		return providers.RemoteChecksum{}, err
	}
	if meta.Tag == "folder" {
		return providers.RemoteChecksum{}, model.ErrNotFile
	}
	return dropboxChecksum(meta), nil
}

// dropboxChecksum converts Dropbox file metadata into a RemoteChecksum,
// deriving an ETag from the file ID and content hash when available.
func dropboxChecksum(meta dropboxMeta) providers.RemoteChecksum {
	etag := meta.ContentHash
	switch {
	case meta.ID != "" && meta.ContentHash != "":
		etag = meta.ID + "/" + meta.ContentHash
	case meta.ID != "":
		etag = meta.ID
	}
	return providers.RemoteChecksum{
		Size:        meta.Size,
		ContentHash: meta.ContentHash,
		ETag:        etag,
	}
}

type dropboxUploadCheckpoint struct {
	Version   int       `json:"Version"`
	Path      string    `json:"Path"`
	Size      int64     `json:"Size"`
	SHA256    string    `json:"SHA256"`
	SessionID string    `json:"SessionID"`
	Offset    int64     `json:"Offset"`
	CreatedAt time.Time `json:"CreatedAt"`
}

// dropboxContentHash computes Dropbox's content_hash: SHA-256 of each 4 MiB
// block concatenated together, then SHA-256 of that digest list.
func dropboxContentHash(src io.ReaderAt, size int64) (string, error) {
	outer := sha256.New()
	buf := make([]byte, dropboxContentHashBlockSize)
	for off := int64(0); off < size; {
		n := size - off
		if n > dropboxContentHashBlockSize {
			n = dropboxContentHashBlockSize
		}
		if _, err := io.ReadFull(io.NewSectionReader(src, off, n), buf[:int(n)]); err != nil {
			return "", err
		}
		sum := sha256.Sum256(buf[:int(n)])
		_, _ = outer.Write(sum[:])
		off += n
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

// readUploadChunk reads exactly length bytes from src at offset into a new
// slice, returning an empty slice for zero length.
func readUploadChunk(src io.ReaderAt, offset, length int64) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	buf := make([]byte, int(length))
	if _, err := io.ReadFull(io.NewSectionReader(src, offset, length), buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// prepareUploadSource adapts an io.Reader to io.ReaderAt for resumable uploads.
// Readers that already implement io.ReaderAt are used directly when the size
// is known; other readers are buffered in memory. No operating-system temp
// files are created: every SkyFiles temporary artifact belongs inside the
// application data root.
func prepareUploadSource(r io.Reader, size int64) (io.ReaderAt, int64, func(), error) {
	noop := func() {}
	if ra, ok := r.(io.ReaderAt); ok && size >= 0 {
		return ra, size, noop, nil
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, 0, noop, err
	}
	return bytes.NewReader(data), int64(len(data)), noop, nil
}

type dropboxUploadResponse struct {
	status int
	body   []byte
}

// dropboxParseErrorInfo extracts error_summary, tag and any correct_offset hint
// from JSON or legacy string error bodies so resumable uploads can recover from
// offset mismatches.
func dropboxParseErrorInfo(body []byte) (summary, tag string, correctOffset int64, hasCorrect bool) {
	var parsed struct {
		ErrorSummary string `json:"error_summary"`
		Error        struct {
			Tag           string `json:".tag"`
			CorrectOffset *int64 `json:"correct_offset"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		summary = parsed.ErrorSummary
		tag = parsed.Error.Tag
		if parsed.Error.CorrectOffset != nil {
			correctOffset = *parsed.Error.CorrectOffset
			hasCorrect = true
		}
	}
	if !hasCorrect {
		lower := strings.ToLower(string(body))
		if idx := strings.Index(lower, "correct_offset"); idx >= 0 {
			rest := lower[idx+len("correct_offset"):]
			i := 0
			for i < len(rest) && strings.ContainsRune(" \t\r\n\"':=/", rune(rest[i])) {
				i++
			}
			if i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
				j := i
				for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
					j++
				}
				if v, err := strconv.ParseInt(rest[i:j], 10, 64); err == nil {
					correctOffset = v
					hasCorrect = true
				}
			}
		}
	}
	return
}

// dropboxParseCorrectOffset returns the server-provided correct upload offset
// when present.
func dropboxParseCorrectOffset(body []byte) (int64, bool) {
	_, _, off, ok := dropboxParseErrorInfo(body)
	return off, ok
}

// dropboxBodyError maps Dropbox HTTP status and error body text to model
// sentinel errors.
func dropboxBodyError(status int, body []byte) error {
	summary, tag, _, _ := dropboxParseErrorInfo(body)
	if summary == "" {
		summary = tag
	}
	if summary == "" {
		summary = strings.TrimSpace(string(body))
	}
	lower := strings.ToLower(string(body))
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: dropbox: %s", model.ErrAuth, summary)
	case http.StatusNotFound, http.StatusGone:
		return fmt.Errorf("%w: dropbox: %s", model.ErrNotFound, summary)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: dropbox rate limited: %s", model.ErrUnavailable, summary)
	case http.StatusConflict:
		switch {
		case strings.Contains(lower, "not_found"):
			return fmt.Errorf("%w: dropbox: %s", model.ErrNotFound, summary)
		case strings.Contains(lower, "insufficient_space"):
			return fmt.Errorf("%w: dropbox storage full", model.ErrInsufficientStorage)
		case strings.Contains(lower, "conflict"), strings.Contains(lower, "already_exists"):
			return fmt.Errorf("%w: dropbox: %s", model.ErrAlreadyExists, summary)
		}
		return fmt.Errorf("%w: dropbox conflict: %s", model.ErrConflict, summary)
	case http.StatusForbidden:
		return fmt.Errorf("%w: dropbox: %s", model.ErrPermission, summary)
	}
	if status >= 500 {
		return fmt.Errorf("%w: dropbox: %s", model.ErrUnavailable, summary)
	}
	return fmt.Errorf("dropbox: HTTP %d: %s", status, summary)
}

// dropboxIsSessionGone reports whether an error body indicates an expired,
// closed or missing upload session rather than a path conflict.
func dropboxIsSessionGone(status int, body []byte) bool {
	if status != http.StatusConflict && status != http.StatusNotFound && status != http.StatusGone {
		return false
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "path/not_found") || strings.Contains(lower, "path/conflict") {
		return false
	}
	return strings.Contains(lower, "not_found") ||
		strings.Contains(lower, "expired") ||
		strings.Contains(lower, "lookup_failed") ||
		strings.Contains(lower, "closed")
}

// dropboxWaitRetry sleeps for an exponential backoff using dropboxRetryBackoff
// or returns early if ctx is canceled.
func dropboxWaitRetry(ctx context.Context, attempt int) error {
	d := dropboxRetryBackoff << attempt
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// dropboxUploadDo sends a Dropbox content request with token refresh and
// transient retry handling. The same request body/API arg is replayed on
// ambiguous failures, which is safe for upload session operations because
// append_v2 reports incorrect_offset if the server already accepted a chunk.
func (d *Dropbox) dropboxUploadDo(ctx context.Context, endpoint, apiArg string, body []byte, contentType string) (*dropboxUploadResponse, error) {
	retries := 0
	authRetried := false
	for {
		tok, err := d.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, dropboxContentBase+endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.ContentLength = int64(len(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Dropbox-API-Arg", apiArg)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := d.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if retries < dropboxMaxRetries {
				if werr := dropboxWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: dropbox upload: %v", model.ErrUnavailable, err)
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			if retries < dropboxMaxRetries {
				if werr := dropboxWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: dropbox upload: %v", model.ErrUnavailable, readErr)
		}
		if resp.StatusCode == http.StatusUnauthorized && !authRetried {
			d.ts.Invalidate()
			authRetried = true
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, dropboxBodyError(resp.StatusCode, respBody)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if retries < dropboxMaxRetries {
				if werr := dropboxWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, dropboxBodyError(resp.StatusCode, respBody)
		}
		return &dropboxUploadResponse{status: resp.StatusCode, body: respBody}, nil
	}
}

// dropboxStartSession opens a new upload session and returns its session ID.
func (d *Dropbox) dropboxStartSession(ctx context.Context) (string, error) {
	arg, _ := json.Marshal(map[string]any{"close": false})
	resp, err := d.dropboxUploadDo(ctx, "/files/upload_session/start", string(arg), nil, "application/octet-stream")
	if err != nil {
		return "", err
	}
	if resp.status != http.StatusOK {
		return "", dropboxBodyError(resp.status, resp.body)
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil {
		return "", fmt.Errorf("dropbox upload session start: %w", err)
	}
	if out.SessionID == "" {
		return "", fmt.Errorf("dropbox upload session start: missing session_id")
	}
	return out.SessionID, nil
}

// dropboxAppendSession appends one chunk at the given offset without closing
// the session.
func (d *Dropbox) dropboxAppendSession(ctx context.Context, sessionID string, offset int64, chunk []byte) (*dropboxUploadResponse, error) {
	arg, _ := json.Marshal(map[string]any{
		"cursor": map[string]any{"session_id": sessionID, "offset": offset},
		"close":  false,
	})
	return d.dropboxUploadDo(ctx, "/files/upload_session/append_v2", string(arg), chunk, "application/octet-stream")
}

// dropboxFinishSession commits the final chunk to remote using add or overwrite
// conflict behavior and strict conflict checking.
func (d *Dropbox) dropboxFinishSession(ctx context.Context, sessionID string, offset int64, chunk []byte, remote string, overwrite bool) (*dropboxUploadResponse, error) {
	mode := "add"
	if overwrite {
		mode = "overwrite"
	}
	arg, _ := json.Marshal(map[string]any{
		"cursor": map[string]any{"session_id": sessionID, "offset": offset},
		"commit": map[string]any{
			"path":            dropboxAPIPath(remote),
			"mode":            mode,
			"autorename":      false,
			"mute":            false,
			"strict_conflict": !overwrite,
		},
	})
	return d.dropboxUploadDo(ctx, "/files/upload_session/finish", string(arg), chunk, "application/octet-stream")
}

// ResumableUpload implements Dropbox upload sessions with checkpointing and
// post-commit content_hash verification. On an integrity mismatch the returned
// error wraps model.ErrIntegrity and the just-committed remote file is kept so
// the caller/user can inspect it.
func (d *Dropbox) ResumableUpload(ctx context.Context, src io.ReaderAt, opts providers.ResumableUploadOptions) (*providers.ResumableUploadResult, error) {
	remote := model.NormalizePath(opts.Path)
	debuglog.Logf("provider", "dropbox resumable start remote=%s size=%d checkpointPresent=%t overwrite=%t", remote, opts.Size, len(opts.Checkpoint) > 0, opts.Overwrite)
	if remote == "/" {
		return nil, model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return nil, err
	}
	if opts.Size < 0 {
		return nil, fmt.Errorf("%w: invalid upload size", model.ErrInvalidPath)
	}
	st, err := d.Stat(ctx, remote)
	if err == nil {
		if st.IsDir || !opts.Overwrite {
			return nil, model.ErrAlreadyExists
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}

	localHash, err := dropboxContentHash(src, opts.Size)
	if err != nil {
		return nil, fmt.Errorf("dropbox content hash: %w", err)
	}
	chunkSize := dropboxUploadChunkSize
	if chunkSize <= 0 {
		chunkSize = 8 << 20
	}

	var cp dropboxUploadCheckpoint
	var sessionID string
	var offset int64
	resumed := false
	if len(opts.Checkpoint) > 0 {
		var parsed dropboxUploadCheckpoint
		if json.Unmarshal(opts.Checkpoint, &parsed) == nil &&
			parsed.Version == 1 &&
			model.NormalizePath(parsed.Path) == remote &&
			parsed.Size == opts.Size &&
			strings.EqualFold(parsed.SHA256, opts.SHA256) &&
			parsed.SessionID != "" &&
			parsed.Offset >= 0 && parsed.Offset <= opts.Size {
			cp = parsed
			cp.Path = remote
			sessionID = parsed.SessionID
			offset = parsed.Offset
			resumed = true
		}
	}

	emitCheckpoint := func(sid string, off int64) error {
		cp.Version = 1
		cp.Path = remote
		cp.Size = opts.Size
		cp.SHA256 = opts.SHA256
		cp.SessionID = sid
		cp.Offset = off
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = time.Now().UTC()
		}
		b, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		if opts.OnCheckpoint != nil {
			return opts.OnCheckpoint(b)
		}
		return nil
	}

	sessionRestarts := 0
	offsetRecoveries := 0
	for {
		if sessionID == "" {
			sid, err := d.dropboxStartSession(ctx)
			if err != nil {
				return nil, err
			}
			sessionID = sid
			offset = 0
			resumed = false
			cp = dropboxUploadCheckpoint{
				Version:   1,
				Path:      remote,
				Size:      opts.Size,
				SHA256:    opts.SHA256,
				SessionID: sid,
				Offset:    0,
				CreatedAt: time.Now().UTC(),
			}
			if err := emitCheckpoint(sid, 0); err != nil {
				return nil, err
			}
		}

		restartSession := false
		for {
			if offset < opts.Size && opts.Size-offset > chunkSize {
				chunk, rerr := readUploadChunk(src, offset, chunkSize)
				if rerr != nil {
					return nil, rerr
				}
				resp, err := d.dropboxAppendSession(ctx, sessionID, offset, chunk)
				if err != nil {
					return nil, err
				}
				if resp.status != http.StatusOK {
					if dropboxIsSessionGone(resp.status, resp.body) {
						sessionID = ""
						offset = 0
						resumed = false
						restartSession = true
						break
					}
					if correct, ok := dropboxParseCorrectOffset(resp.body); ok {
						offsetRecoveries++
						if offsetRecoveries > 8 {
							return nil, fmt.Errorf("%w: dropbox incorrect_offset recovery limit reached", model.ErrConflict)
						}
						if correct < 0 || correct > opts.Size {
							return nil, fmt.Errorf("%w: dropbox incorrect_offset %d", model.ErrConflict, correct)
						}
						offset = correct
						if err := emitCheckpoint(sessionID, offset); err != nil {
							return nil, err
						}
						continue
					}
					return nil, dropboxBodyError(resp.status, resp.body)
				}
				offset += chunkSize
				if err := emitCheckpoint(sessionID, offset); err != nil {
					return nil, err
				}
				if opts.OnProgress != nil {
					opts.OnProgress(offset)
				}
				continue
			}

			length := opts.Size - offset
			if length < 0 {
				length = 0
			}
			chunk, rerr := readUploadChunk(src, offset, length)
			if rerr != nil {
				return nil, rerr
			}
			resp, err := d.dropboxFinishSession(ctx, sessionID, offset, chunk, remote, opts.Overwrite)
			if err != nil {
				return nil, err
			}
			if resp.status != http.StatusOK {
				if dropboxIsSessionGone(resp.status, resp.body) {
					sessionID = ""
					offset = 0
					resumed = false
					restartSession = true
					break
				}
				if correct, ok := dropboxParseCorrectOffset(resp.body); ok {
					offsetRecoveries++
					if offsetRecoveries > 8 {
						return nil, fmt.Errorf("%w: dropbox incorrect_offset recovery limit reached", model.ErrConflict)
					}
					if correct < 0 || correct > opts.Size {
						return nil, fmt.Errorf("%w: dropbox incorrect_offset %d", model.ErrConflict, correct)
					}
					offset = correct
					if err := emitCheckpoint(sessionID, offset); err != nil {
						return nil, err
					}
					continue
				}
				commitErr := dropboxBodyError(resp.status, resp.body)
				// If a retried finish actually committed before an ambiguous
				// failure, the retry can report a path conflict. Treat the
				// upload as committed if the remote object already matches.
				if errors.Is(commitErr, model.ErrAlreadyExists) || errors.Is(commitErr, model.ErrConflict) {
					var meta dropboxMeta
					if gerr := d.rpc(ctx, "/files/get_metadata", map[string]any{
						"path":               dropboxAPIPath(remote),
						"include_media_info": false,
						"include_deleted":    false,
					}, &meta); gerr == nil && meta.Size == opts.Size && strings.EqualFold(meta.ContentHash, localHash) {
						if opts.OnProgress != nil {
							opts.OnProgress(opts.Size)
						}
						goto verify
					}
				}
				return nil, commitErr
			}
			if opts.OnProgress != nil {
				opts.OnProgress(opts.Size)
			}
			break
		}
		if restartSession {
			sessionRestarts++
			if sessionRestarts > 3 {
				return nil, fmt.Errorf("%w: dropbox upload session expired repeatedly", model.ErrUnavailable)
			}
			continue
		}
		break
	}

verify:
	var meta dropboxMeta
	if err := d.rpc(ctx, "/files/get_metadata", map[string]any{
		"path":               dropboxAPIPath(remote),
		"include_media_info": false,
		"include_deleted":    false,
	}, &meta); err != nil {
		return nil, err
	}
	if meta.Size != opts.Size {
		return nil, fmt.Errorf("%w: dropbox remote size %d != source size %d", model.ErrIntegrity, meta.Size, opts.Size)
	}
	if !strings.EqualFold(meta.ContentHash, localHash) {
		return nil, fmt.Errorf("%w: dropbox content hash mismatch: remote %q != local %q", model.ErrIntegrity, meta.ContentHash, localHash)
	}
	rf := dropboxToRemote(meta)
	if rf.Name == "" {
		rf.Name = model.BaseName(remote)
	}
	if rf.Path == "" || rf.Path == "/" {
		rf.Path = remote
	}
	checksum := dropboxChecksum(meta)
	debuglog.Logf("provider", "dropbox resumable verified remote=%s size=%d resumed=%t offset=%d", remote, opts.Size, resumed, offset)
	return &providers.ResumableUploadResult{
		File:         rf,
		Verified:     true,
		Verification: "size+content_hash",
		Checksum:     checksum,
		Resumed:      resumed,
	}, nil
}

// Mkdir creates a folder with create_folder_v2 and no autorename; the root or an
// existing path fails with ErrAlreadyExists.
func (d *Dropbox) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrAlreadyExists
	}
	var out any
	if err := d.rpc(ctx, "/files/create_folder_v2", map[string]any{"path": dropboxAPIPath(remote), "autorename": false}, &out); err != nil {
		return err
	}
	return nil
}

// Delete removes a file or folder recursively via delete_v2; the provider root
// is unsupported.
func (d *Dropbox) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrNotSupported
	}
	return d.rpc(ctx, "/files/delete_v2", map[string]any{"path": dropboxAPIPath(remote)}, nil)
}

// Move renames src to dst via move_v2 with autorename disabled, returning
// ErrAlreadyExists when dst exists and ErrNotSupported for the root.
func (d *Dropbox) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	if _, err := d.Stat(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	return d.rpc(ctx, "/files/move_v2", map[string]any{"from_path": dropboxAPIPath(src), "to_path": dropboxAPIPath(dst), "autorename": false, "allow_ownership_transfer": false}, nil)
}

// Copy duplicates src to dst via copy_v2 with autorename disabled, returning
// ErrAlreadyExists when dst exists and ErrNotSupported for the root.
func (d *Dropbox) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	if _, err := d.Stat(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	return d.rpc(ctx, "/files/copy_v2", map[string]any{"from_path": dropboxAPIPath(src), "to_path": dropboxAPIPath(dst), "autorename": false, "allow_ownership_transfer": false}, nil)
}

// Quota reads space usage and allocation, preferring individual or team
// allocation limits and reporting -1 when no positive limit is returned.
func (d *Dropbox) Quota(ctx context.Context) (model.Quota, error) {
	var out struct {
		Used       int64 `json:"used"`
		Allocation struct {
			Tag        string `json:".tag"`
			Allocated  int64  `json:"allocated"`
			Individual *struct {
				Allocated int64 `json:"allocated"`
			} `json:"individual"`
			Team *struct {
				Allocated int64 `json:"allocated"`
			} `json:"team"`
		} `json:"allocation"`
	}
	if err := d.rpc(ctx, "/users/get_space_usage", nil, &out); err != nil {
		return model.Quota{}, err
	}
	total := out.Allocation.Allocated
	if out.Allocation.Individual != nil && out.Allocation.Individual.Allocated > 0 {
		total = out.Allocation.Individual.Allocated
	}
	if out.Allocation.Team != nil && out.Allocation.Team.Allocated > 0 {
		total = out.Allocation.Team.Allocated
	}
	if total == 0 {
		total = -1
	}
	return model.Quota{Used: out.Used, Total: total}, nil
}

// Search is not implemented for Dropbox and returns ErrNotSupported so callers
// use the VFS fallback walk.
func (d *Dropbox) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

// Close implements Provider; Dropbox providers hold no persistent resources.
func (d *Dropbox) Close() error { return nil }

var _ providers.Provider = (*Dropbox)(nil)
var _ providers.ChecksumProvider = (*Dropbox)(nil)
var _ providers.ResumableUploader = (*Dropbox)(nil)
var _ = mime.TypeByExtension
var _ = strconv.Itoa
