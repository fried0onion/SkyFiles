package cloud

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/oauth"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const googleFolderMime = "application/vnd.google-apps.folder"

// Variables (not constants) so tests can point the provider at a fake server.
var (
	googleAPIBase    = "https://www.googleapis.com/drive/v3"
	googleUploadBase = "https://www.googleapis.com/upload/drive/v3"
	googleTokenURL   = "https://oauth2.googleapis.com/token"
	// googleUploadChunkSize is the resumable upload chunk size. It defaults to
	// 8 MiB (a multiple of Google's required 256 KiB granularity) and is a
	// variable so tests can use a tiny chunk size.
	googleUploadChunkSize int64 = 8 << 20
)

func init() {
	providers.Register(providers.Registration{
		Spec: model.ProviderSpec{
			ID:          "gdrive",
			Name:        "Google Drive",
			Description: "Browse, stream and edit files stored in Google Drive. Google Docs, Sheets and Slides are shown as read-only entries.",
			Color:       "#1A73E8",
			Glyph:       "drive",
			OAuth:       true,
			DocsURL:     "https://developers.google.com/identity/protocols/oauth2/native-app",
			Fields: []model.FieldSpec{
				{Key: "client_id", Label: "OAuth client ID", Type: "text", Required: true, Placeholder: "1234567890-xxxx.apps.googleusercontent.com"},
				{Key: "client_secret", Label: "OAuth client secret", Type: "secret", Required: true, Secret: true},
				{Key: "refresh_token", Label: "Refresh token", Type: "secret", Required: true, Secret: true, Help: "Obtained once through the SkyFiles Google sign-in flow."},
			},
		},
		New: newGoogleDrive,
	})
}

// GoogleDrive implements Provider for Google Drive v3.
type GoogleDrive struct {
	ts          *tokenSource
	hc          *http.Client
	mu          sync.Mutex
	cache       map[string]googleFile
	pathID      map[string]string
	accountID   string
	accountName string
	provider    string
}

type googleFile struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	MimeType      string   `json:"mimeType"`
	Size          string   `json:"size"`
	ModifiedTime  string   `json:"modifiedTime"`
	CreatedTime   string   `json:"createdTime"`
	MD5Checksum   string   `json:"md5Checksum"`
	ETag          string   `json:"etag"`
	ThumbnailLink string   `json:"thumbnailLink"`
	Parents       []string `json:"parents"`
	Trashed       bool     `json:"trashed"`
}

func (g googleFile) isDir() bool { return g.MimeType == googleFolderMime }
func (g googleFile) isGoogleNative() bool {
	return strings.HasPrefix(g.MimeType, "application/vnd.google-apps.") && !g.isDir()
}
func (g googleFile) size() int64 {
	n, _ := strconv.ParseInt(g.Size, 10, 64)
	return n
}

func newGoogleDrive(account model.Account, secrets map[string]string) (providers.Provider, error) {
	if err := requireFields(map[string]string{
		"client_id": account.Config["client_id"], "client_secret": secrets["client_secret"], "refresh_token": secrets["refresh_token"],
	}, "client_id", "client_secret", "refresh_token"); err != nil {
		return nil, err
	}
	cfg := buildOAuthConfig(googleTokenURL, account.Config["client_id"], secrets["client_secret"], []string{"https://www.googleapis.com/auth/drive"})
	hc := newHTTPClient()
	return &GoogleDrive{
		ts: newTokenSource(cfg, secrets["refresh_token"], hc), hc: hc,
		cache: map[string]googleFile{}, pathID: map[string]string{},
		accountID: account.ID, accountName: account.Name, provider: account.Provider,
	}, nil
}

func (g *GoogleDrive) do(ctx context.Context, method, rawURL string, body io.Reader, contentType string, contentLength int64) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := g.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if contentLength >= 0 && body != nil {
			req.ContentLength = contentLength
		}
		resp, err := g.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			g.ts.Invalidate()
			// Body may not be replayable; callers pass replayable readers for JSON
			// and fail cleanly for large streams (SDK uploads are retried by callers).
			if body != nil {
				if _, ok := body.(io.Seeker); !ok {
					return nil, fmt.Errorf("%w: access token expired during upload", model.ErrAuth)
				}
				_, _ = body.(io.Seeker).Seek(0, io.SeekStart)
			}
			continue
		}
		return resp, nil
	}
	return nil, fmt.Errorf("%w: google authorization failed", model.ErrAuth)
}

func googleHTTPError(resp *http.Response) error {
	body := readBody(resp)
	msg := body
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: google drive: %s", model.ErrAuth, msg)
	case http.StatusNotFound:
		return fmt.Errorf("%w: google drive: %s", model.ErrNotFound, msg)
	case http.StatusConflict:
		return fmt.Errorf("%w: google drive: %s", model.ErrAlreadyExists, msg)
	case http.StatusForbidden:
		return fmt.Errorf("%w: google drive: %s", model.ErrPermission, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: google drive rate limited: %s", model.ErrUnavailable, msg)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: google drive: %s", model.ErrUnavailable, msg)
	}
	return fmt.Errorf("google drive: HTTP %d: %s", resp.StatusCode, msg)
}

func googleEscapeQuery(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

const googleFields = "id,name,mimeType,size,modifiedTime,createdTime,md5Checksum,parents,thumbnailLink,trashed"

func (g *GoogleDrive) listChildren(ctx context.Context, parentID, exactName, contains string) ([]googleFile, error) {
	q := fmt.Sprintf("'%s' in parents and trashed = false", parentID)
	if exactName != "" {
		q += fmt.Sprintf(" and name = '%s'", googleEscapeQuery(exactName))
	}
	if contains != "" {
		q += fmt.Sprintf(" and name contains '%s'", googleEscapeQuery(contains))
	}
	out := []googleFile{}
	pageToken := ""
	for page := 0; page < 50; page++ {
		v := url.Values{}
		v.Set("q", q)
		v.Set("fields", "nextPageToken,files("+googleFields+")")
		v.Set("pageSize", "1000")
		v.Set("supportsAllDrives", "true")
		v.Set("includeItemsFromAllDrives", "true")
		if pageToken != "" {
			v.Set("pageToken", pageToken)
		}
		resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/files?"+v.Encode(), nil, "", -1)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			err := googleHTTPError(resp)
			_ = resp.Body.Close()
			return nil, err
		}
		var pageResp struct {
			NextPageToken string       `json:"nextPageToken"`
			Files         []googleFile `json:"files"`
		}
		err = decodeJSON(resp, &pageResp)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, pageResp.Files...)
		if pageResp.NextPageToken == "" {
			break
		}
		pageToken = pageResp.NextPageToken
	}
	return out, nil
}

func googleToRemote(parentRemote string, f googleFile) model.RemoteFile {
	remotePath := model.JoinRemote(parentRemote, f.Name)
	mod := parseTime(f.ModifiedTime)
	created := parseTime(f.CreatedTime)
	rf := model.RemoteFile{
		Name:       f.Name,
		Path:       remotePath,
		IsDir:      f.isDir(),
		Size:       f.size(),
		ModifiedAt: mod,
		CreatedAt:  created,
		MimeType:   f.MimeType,
		ETag:       f.MD5Checksum,
	}
	if f.isDir() {
		rf.Size = 0
		rf.MimeType = ""
	}
	if rf.ETag == "" {
		rf.ETag = fmt.Sprintf("%s:%d", f.MD5Checksum, f.size())
		if f.ModifiedTime != "" {
			rf.ETag = f.ModifiedTime + ":" + f.MD5Checksum
		}
	}
	if f.isGoogleNative() {
		rf.Extra = map[string]string{"googleNative": "true"}
		rf.MimeType = "application/octet-stream"
	}
	rf.Kind = model.KindFor(rf.Name, rf.MimeType, rf.IsDir)
	if rf.MimeType == "" && !rf.IsDir {
		rf.MimeType = "application/octet-stream"
	}
	return rf
}

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (g *GoogleDrive) getMeta(ctx context.Context, id string) (googleFile, error) {
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/files/"+url.PathEscape(id)+"?fields="+googleFields+"&supportsAllDrives=true", nil, "", -1)
	if err != nil {
		return googleFile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return googleFile{}, googleHTTPError(resp)
	}
	var f googleFile
	if err := decodeJSON(resp, &f); err != nil {
		return googleFile{}, err
	}
	return f, nil
}

// resolve maps a remote path to a Drive file. Root returns the synthetic "root" folder.
func (g *GoogleDrive) resolve(ctx context.Context, remote string) (googleFile, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return googleFile{ID: "root", Name: "", MimeType: googleFolderMime}, nil
	}
	g.mu.Lock()
	if f, ok := g.cache[remote]; ok {
		g.mu.Unlock()
		return f, nil
	}
	g.mu.Unlock()
	parentID := "root"
	cur := "/"
	parts := splitRemote(remote)
	for i, seg := range parts {
		cur = model.JoinRemote(cur, seg)
		g.mu.Lock()
		cached, ok := g.cache[cur]
		g.mu.Unlock()
		if ok {
			parentID = cached.ID
			continue
		}
		files, err := g.listChildren(ctx, parentID, seg, "")
		if err != nil {
			return googleFile{}, fmt.Errorf("resolve %s: %w", remote, err)
		}
		if len(files) == 0 {
			return googleFile{}, fmt.Errorf("%w: %s", model.ErrNotFound, remote)
		}
		// Prefer a folder when a later segment exists.
		wantDir := i < len(parts)-1
		sort.SliceStable(files, func(a, b int) bool {
			return files[a].isDir() && !files[b].isDir()
		})
		chosen := files[0]
		for _, f := range files {
			if !wantDir || f.isDir() {
				chosen = f
				break
			}
		}
		if wantDir && !chosen.isDir() {
			return googleFile{}, fmt.Errorf("%w: %s", model.ErrNotDir, cur)
		}
		g.mu.Lock()
		g.cache[cur] = chosen
		g.pathID[chosen.ID] = cur
		g.mu.Unlock()
		parentID = chosen.ID
	}
	g.mu.Lock()
	f, ok := g.cache[remote]
	g.mu.Unlock()
	if !ok {
		return googleFile{}, fmt.Errorf("%w: %s", model.ErrNotFound, remote)
	}
	return f, nil
}

func (g *GoogleDrive) invalidate() {
	g.mu.Lock()
	g.cache = map[string]googleFile{}
	g.pathID = map[string]string{}
	g.mu.Unlock()
}

// Test calls the Drive about endpoint and returns the authenticated user's
// email, display name or a generic label.
func (g *GoogleDrive) Test(ctx context.Context) (string, error) {
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/about?fields=user(emailAddress,displayName)", nil, "", -1)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", googleHTTPError(resp)
	}
	var about struct {
		User struct {
			Email       string `json:"emailAddress"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
	}
	if err := decodeJSON(resp, &about); err != nil {
		return "", err
	}
	if about.User.Email != "" {
		return about.User.Email, nil
	}
	if about.User.DisplayName != "" {
		return about.User.DisplayName, nil
	}
	return "Google Drive", nil
}

// List returns non-trashed direct children of remote from the resolved Drive
// folder, sorting folders before files and names case-insensitively.
func (g *GoogleDrive) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	folder, err := g.resolve(ctx, remote)
	if err != nil {
		return nil, err
	}
	if !folder.isDir() {
		return nil, model.ErrNotDir
	}
	files, err := g.listChildren(ctx, folder.ID, "", "")
	if err != nil {
		return nil, err
	}
	out := make([]model.RemoteFile, 0, len(files))
	for _, f := range files {
		if f.Trashed {
			continue
		}
		out = append(out, googleToRemote(remote, f))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Stat resolves remote in the Drive hierarchy and returns normalized metadata;
// the provider root is always a synthetic folder.
func (g *GoogleDrive) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		now := time.Now().UTC()
		return model.RemoteFile{Name: "", Path: "/", IsDir: true, Kind: "folder", ModifiedAt: &now}, nil
	}
	f, err := g.resolve(ctx, remote)
	if err != nil {
		return model.RemoteFile{}, err
	}
	return googleToRemote(model.ParentPath(remote), f), nil
}

// ReadRange downloads up to length bytes at offset from a binary file using a
// Range request. Google-native Docs/Sheets/Slides return ErrNotSupported because
// they must be exported first.
func (g *GoogleDrive) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, model.ErrInvalidPath
	}
	f, err := g.resolve(ctx, remote)
	if err != nil {
		return nil, err
	}
	if f.isDir() {
		return nil, model.ErrNotFile
	}
	if f.isGoogleNative() {
		return nil, fmt.Errorf("%w: Google Docs/Sheets/Slides must be exported before downloading", model.ErrNotSupported)
	}
	if length == 0 {
		return []byte{}, nil
	}
	rangeEnd := offset + length - 1
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := g.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, googleAPIBase+"/files/"+url.PathEscape(f.ID)+"?alt=media&supportsAllDrives=true", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, rangeEnd))
		resp, err := g.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			g.ts.Invalidate()
			continue
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusPartialContent:
			data, err := io.ReadAll(io.LimitReader(resp.Body, length))
			return data, err
		case http.StatusOK:
			// Server ignored Range (some Google Docs); skip and slice.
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
		case http.StatusRequestedRangeNotSatisfiable:
			return []byte{}, nil
		default:
			return nil, googleHTTPError(resp)
		}
	}
	return nil, fmt.Errorf("%w: google drive authorization failed", model.ErrAuth)
}

func (g *GoogleDrive) parentForNew(ctx context.Context, remote string) (string, string, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return "", "", model.ErrInvalidPath
	}
	name := model.BaseName(remote)
	parentRemote := model.ParentPath(remote)
	parent, err := g.resolve(ctx, parentRemote)
	if err != nil {
		return "", "", err
	}
	if !parent.isDir() {
		return "", "", model.ErrNotDir
	}
	return parent.ID, name, nil
}

// Upload writes r to remote using Google's native resumable upload protocol
// and verifies the completed remote file's size and MD5. It is a thin wrapper
// around ResumableUpload for callers that only need an error result.
func (g *GoogleDrive) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return err
	}
	var src io.ReaderAt
	actualSize := size
	if ra, ok := r.(io.ReaderAt); ok && size >= 0 {
		src = ra
	} else {
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		src = bytes.NewReader(data)
		actualSize = int64(len(data))
	}
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(src, 0, actualSize))
	if err != nil {
		return err
	}
	if n != actualSize {
		return fmt.Errorf("%w: source ended after %d of %d bytes", model.ErrIntegrity, n, actualSize)
	}
	sha := fmt.Sprintf("%x", h.Sum(nil))
	_, err = g.ResumableUpload(ctx, src, providers.ResumableUploadOptions{
		Path:      remote,
		Size:      actualSize,
		Overwrite: overwrite,
		SHA256:    sha,
		OnCheckpoint: func([]byte) error {
			return nil
		},
	})
	return err
}

const (
	googleUploadCheckpointVersion = 1
	googleUploadMetaFields        = "id,name,mimeType,size,md5Checksum,modifiedTime,createdTime,parents,thumbnailLink"
	googleHTTPResumeIncomplete    = 308
)

type googleUploadCheckpoint struct {
	Version    int       `json:"version"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	SHA256     string    `json:"sha256"`
	FileID     string    `json:"fileId,omitempty"`
	SessionURI string    `json:"sessionUri"`
	CreatedAt  time.Time `json:"createdAt"`
	IsUpdate   bool      `json:"isUpdate"`
}

type googleChunkResult struct {
	acked     int64
	completed bool
	fileID    string
	expired   bool
}

type googleSessionStatus struct {
	offset    int64
	completed bool
	fileID    string
	expired   bool
}

// decodeGoogleCheckpoint parses and validates a persisted Google resumable
// checkpoint, rejecting unknown versions and missing session/path data.
func decodeGoogleCheckpoint(data []byte) (googleUploadCheckpoint, bool) {
	var cp googleUploadCheckpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return googleUploadCheckpoint{}, false
	}
	if cp.Version != googleUploadCheckpointVersion || cp.Path == "" || cp.Size < 0 || cp.SessionURI == "" {
		return googleUploadCheckpoint{}, false
	}
	return cp, true
}

// googleParseRangeOffset parses a Drive Range response header (bytes=0-N) into
// the next byte offset, returning 0 when absent or malformed.
func googleParseRangeOffset(header string) int64 {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if len(header) >= len("bytes=") && strings.EqualFold(header[:len("bytes=")], "bytes=") {
		header = header[len("bytes="):]
	}
	if i := strings.IndexByte(header, '/'); i >= 0 {
		header = header[:i]
	}
	parts := strings.SplitN(header, "-", 2)
	if len(parts) != 2 {
		return 0
	}
	last, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || last < 0 {
		return 0
	}
	return last + 1
}

// googleChecksumETag returns a stable version token for a Drive file,
// preferring the MD5 checksum over ETag, ID+modifiedTime, or the file ID.
func googleChecksumETag(f googleFile) string {
	if f.MD5Checksum != "" {
		return f.MD5Checksum
	}
	if f.ETag != "" {
		return f.ETag
	}
	if f.ID == "" {
		return ""
	}
	if f.ModifiedTime != "" {
		return f.ID + ":" + f.ModifiedTime
	}
	return f.ID
}

// googleResolveLocation resolves a possibly relative Location header against
// the request URL, leaving absolute URLs unchanged.
func googleResolveLocation(baseURL, loc string) string {
	if loc == "" {
		return ""
	}
	if u, err := url.Parse(loc); err == nil && u.IsAbs() {
		return loc
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return loc
	}
	ref, err := url.Parse(loc)
	if err != nil {
		return loc
	}
	return base.ResolveReference(ref).String()
}

// googleRetryWait sleeps for an exponential backoff (20ms * 2^attempt) or
// returns early if ctx is canceled.
func googleRetryWait(ctx context.Context, attempt int) error {
	d := 20 * time.Millisecond * time.Duration(1<<attempt)
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// doUpload performs an authenticated Drive upload request with one forced
// token refresh on 401. bodyFactory lets callers replay request bodies safely.
func (g *GoogleDrive) doUpload(ctx context.Context, method, rawURL string, bodyFactory func() io.Reader, contentLength int64, headers map[string]string) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := g.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		var body io.Reader
		if bodyFactory != nil {
			body = bodyFactory()
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if contentLength >= 0 {
			req.ContentLength = contentLength
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := g.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			g.ts.Invalidate()
			continue
		}
		return resp, nil
	}
	return nil, fmt.Errorf("%w: google authorization failed", model.ErrAuth)
}

// startGoogleUploadSession initiates a resumable upload session for a new file
// or an in-place update and returns its resolved session URI.
func (g *GoogleDrive) startGoogleUploadSession(ctx context.Context, isUpdate bool, fileID, name, parentID, mimeType string, size int64) (string, error) {
	var meta []byte
	var method, uploadURL string
	if isUpdate {
		meta, _ = json.Marshal(map[string]any{"name": name})
		method = http.MethodPatch
		uploadURL = googleUploadBase + "/files/" + url.PathEscape(fileID) + "?uploadType=resumable&supportsAllDrives=true"
	} else {
		meta, _ = json.Marshal(map[string]any{"name": name, "parents": []string{parentID}})
		method = http.MethodPost
		uploadURL = googleUploadBase + "/files?uploadType=resumable&supportsAllDrives=true"
	}
	headers := map[string]string{
		"Content-Type":            "application/json; charset=UTF-8",
		"X-Upload-Content-Length": strconv.FormatInt(size, 10),
		"X-Upload-Content-Type":   mimeType,
	}
	resp, err := g.doUpload(ctx, method, uploadURL, func() io.Reader {
		return bytes.NewReader(meta)
	}, int64(len(meta)), headers)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		err := googleHTTPError(resp)
		_ = resp.Body.Close()
		return "", err
	}
	loc := resp.Header.Get("Location")
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if loc == "" {
		return "", fmt.Errorf("google drive: resumable session response missing Location header")
	}
	return googleResolveLocation(googleUploadBase, loc), nil
}

// queryGoogleSession asks Drive how many bytes a resumable session has
// acknowledged. 308 carries a Range header; 200/201 means already complete;
// 404/410 means expired.
func (g *GoogleDrive) queryGoogleSession(ctx context.Context, sessionURI string, size int64) (googleSessionStatus, error) {
	const maxAttempts = 4
	var lastErr error
	headers := map[string]string{"Content-Range": fmt.Sprintf("bytes */%d", size)}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		resp, err := g.doUpload(ctx, http.MethodPut, sessionURI, nil, 0, headers)
		if err != nil {
			lastErr = err
			if attempt < maxAttempts-1 {
				if werr := googleRetryWait(ctx, attempt); werr != nil {
					return googleSessionStatus{}, werr
				}
				continue
			}
			return googleSessionStatus{}, lastErr
		}
		switch resp.StatusCode {
		case googleHTTPResumeIncomplete: // 308
			offset := googleParseRangeOffset(resp.Header.Get("Range"))
			_ = resp.Body.Close()
			return googleSessionStatus{offset: offset}, nil
		case http.StatusOK, http.StatusCreated:
			var out struct {
				ID string `json:"id"`
			}
			derr := decodeJSON(resp, &out)
			_ = resp.Body.Close()
			if derr != nil {
				return googleSessionStatus{}, derr
			}
			return googleSessionStatus{offset: size, completed: true, fileID: out.ID}, nil
		case http.StatusNotFound, http.StatusGone:
			_ = resp.Body.Close()
			return googleSessionStatus{expired: true}, nil
		case http.StatusTooManyRequests, http.StatusRequestTimeout:
			lastErr = googleHTTPError(resp)
			_ = resp.Body.Close()
		default:
			if resp.StatusCode >= 500 {
				lastErr = googleHTTPError(resp)
				_ = resp.Body.Close()
			} else {
				err := googleHTTPError(resp)
				_ = resp.Body.Close()
				return googleSessionStatus{}, err
			}
		}
		if attempt < maxAttempts-1 {
			if werr := googleRetryWait(ctx, attempt); werr != nil {
				return googleSessionStatus{}, werr
			}
		}
	}
	return googleSessionStatus{}, lastErr
}

// recoverGoogleChunk queries the upload session after an ambiguous chunk
// failure and reports whether the chunk was already acknowledged, completed or
// invalidated.
func (g *GoogleDrive) recoverGoogleChunk(ctx context.Context, sessionURI string, size, offset int64) (googleChunkResult, bool, error) {
	st, err := g.queryGoogleSession(ctx, sessionURI, size)
	if err != nil {
		return googleChunkResult{}, false, err
	}
	if st.expired {
		return googleChunkResult{expired: true}, true, nil
	}
	if st.completed {
		return googleChunkResult{completed: true, fileID: st.fileID, acked: size}, true, nil
	}
	if st.offset > size {
		return googleChunkResult{}, false, fmt.Errorf("google drive: session offset %d exceeds size %d", st.offset, size)
	}
	if st.offset > offset {
		return googleChunkResult{acked: st.offset}, true, nil
	}
	return googleChunkResult{}, false, nil
}

// uploadGoogleZero completes a zero-byte resumable upload session with
// transient retry handling.
func (g *GoogleDrive) uploadGoogleZero(ctx context.Context, sessionURI string) (googleChunkResult, error) {
	const maxAttempts = 4
	var lastErr error
	headers := map[string]string{"Content-Range": "bytes */0"}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		resp, err := g.doUpload(ctx, http.MethodPut, sessionURI, nil, 0, headers)
		if err != nil {
			lastErr = err
		} else {
			switch resp.StatusCode {
			case http.StatusOK, http.StatusCreated:
				var out struct {
					ID string `json:"id"`
				}
				derr := decodeJSON(resp, &out)
				_ = resp.Body.Close()
				if derr != nil {
					return googleChunkResult{}, derr
				}
				return googleChunkResult{completed: true, fileID: out.ID}, nil
			case http.StatusNotFound, http.StatusGone:
				_ = resp.Body.Close()
				return googleChunkResult{expired: true}, nil
			case googleHTTPResumeIncomplete:
				_ = resp.Body.Close()
				lastErr = fmt.Errorf("google drive: zero-byte upload session did not complete")
			case http.StatusTooManyRequests, http.StatusRequestTimeout:
				lastErr = googleHTTPError(resp)
				_ = resp.Body.Close()
			default:
				if resp.StatusCode >= 500 {
					lastErr = googleHTTPError(resp)
					_ = resp.Body.Close()
				} else {
					err := googleHTTPError(resp)
					_ = resp.Body.Close()
					return googleChunkResult{}, err
				}
			}
		}
		if attempt < maxAttempts-1 {
			if werr := googleRetryWait(ctx, attempt); werr != nil {
				return googleChunkResult{}, werr
			}
		}
	}
	return googleChunkResult{}, lastErr
}

// uploadGoogleChunk uploads one byte range to the resumable session. On
// transport or retryable HTTP failures it queries the session first so an
// already-committed chunk is not resent at a divergent offset.
func (g *GoogleDrive) uploadGoogleChunk(ctx context.Context, src io.ReaderAt, sessionURI string, offset, n, size int64) (googleChunkResult, error) {
	const maxAttempts = 4 // initial attempt plus up to 3 retries
	var lastErr error
	rangeHeader := fmt.Sprintf("bytes %d-%d/%d", offset, offset+n-1, size)
	headers := map[string]string{"Content-Range": rangeHeader}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		bodyFactory := func() io.Reader {
			return io.NewSectionReader(src, offset, n)
		}
		resp, err := g.doUpload(ctx, http.MethodPut, sessionURI, bodyFactory, n, headers)
		if err != nil {
			lastErr = err
			// The request outcome is ambiguous: query the session before deciding
			// whether to resend, otherwise the offset could diverge.
			res, recovered, rerr := g.recoverGoogleChunk(ctx, sessionURI, size, offset)
			if rerr != nil {
				return googleChunkResult{}, rerr
			}
			if recovered {
				return res, nil
			}
			if attempt < maxAttempts-1 {
				if werr := googleRetryWait(ctx, attempt); werr != nil {
					return googleChunkResult{}, werr
				}
				continue
			}
			return googleChunkResult{}, lastErr
		}
		switch resp.StatusCode {
		case googleHTTPResumeIncomplete: // 308
			rangeHdr := resp.Header.Get("Range")
			acked := googleParseRangeOffset(rangeHdr)
			_ = resp.Body.Close()
			if acked > size {
				return googleChunkResult{}, fmt.Errorf("google drive: upload Range %q exceeds size %d", rangeHdr, size)
			}
			if acked >= offset+n || acked > offset {
				return googleChunkResult{acked: acked}, nil
			}
			lastErr = fmt.Errorf("google drive: chunk at offset %d not acknowledged (Range %q)", offset, rangeHdr)
			res, recovered, rerr := g.recoverGoogleChunk(ctx, sessionURI, size, offset)
			if rerr != nil {
				return googleChunkResult{}, rerr
			}
			if recovered {
				return res, nil
			}
		case http.StatusOK, http.StatusCreated:
			var out struct {
				ID string `json:"id"`
			}
			derr := decodeJSON(resp, &out)
			_ = resp.Body.Close()
			if derr != nil {
				return googleChunkResult{}, derr
			}
			return googleChunkResult{completed: true, fileID: out.ID, acked: size}, nil
		case http.StatusNotFound, http.StatusGone:
			_ = resp.Body.Close()
			return googleChunkResult{expired: true}, nil
		case http.StatusUnauthorized:
			err := googleHTTPError(resp)
			_ = resp.Body.Close()
			return googleChunkResult{}, err
		case http.StatusTooManyRequests, http.StatusRequestTimeout:
			lastErr = googleHTTPError(resp)
			_ = resp.Body.Close()
			res, recovered, rerr := g.recoverGoogleChunk(ctx, sessionURI, size, offset)
			if rerr != nil {
				return googleChunkResult{}, rerr
			}
			if recovered {
				return res, nil
			}
		default:
			if resp.StatusCode >= 500 {
				lastErr = googleHTTPError(resp)
				_ = resp.Body.Close()
				res, recovered, rerr := g.recoverGoogleChunk(ctx, sessionURI, size, offset)
				if rerr != nil {
					return googleChunkResult{}, rerr
				}
				if recovered {
					return res, nil
				}
			} else {
				err := googleHTTPError(resp)
				_ = resp.Body.Close()
				return googleChunkResult{}, err
			}
		}
		if attempt < maxAttempts-1 {
			if werr := googleRetryWait(ctx, attempt); werr != nil {
				return googleChunkResult{}, werr
			}
		}
	}
	return googleChunkResult{}, lastErr
}

// getUploadMeta fetches the metadata fields needed to verify a completed
// resumable upload by file ID.
func (g *GoogleDrive) getUploadMeta(ctx context.Context, id string) (googleFile, error) {
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/files/"+url.PathEscape(id)+"?fields="+googleUploadMetaFields+"&supportsAllDrives=true", nil, "", -1)
	if err != nil {
		return googleFile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return googleFile{}, googleHTTPError(resp)
	}
	var f googleFile
	if err := decodeJSON(resp, &f); err != nil {
		return googleFile{}, err
	}
	return f, nil
}

// ResumableUpload implements providers.ResumableUploader using Google Drive's
// resumable upload protocol. Files are uploaded in 8 MiB chunks (overridable
// via googleUploadChunkSize for tests) with status recovery and full-size MD5
// verification of the completed remote file.
//
// Integrity failure cleanup: for a newly created file, a completed upload
// that fails verification is deleted best-effort so a corrupt object is not
// left behind. For an in-place update (Overwrite=true), the existing Drive
// file is never deleted on verification failure; the error wrapping
// model.ErrIntegrity is returned and the remote file is preserved.
func (g *GoogleDrive) ResumableUpload(ctx context.Context, src io.ReaderAt, opts providers.ResumableUploadOptions) (*providers.ResumableUploadResult, error) {
	remote := model.NormalizePath(opts.Path)
	debuglog.Logf("provider", "google resumable start remote=%s size=%d checkpointPresent=%t overwrite=%t", remote, opts.Size, len(opts.Checkpoint) > 0, opts.Overwrite)
	if remote == "/" {
		return nil, model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return nil, err
	}
	if opts.Size < 0 {
		return nil, fmt.Errorf("%w: negative upload size %d", model.ErrInvalidPath, opts.Size)
	}
	if src == nil {
		return nil, fmt.Errorf("%w: nil upload source", model.ErrInvalidPath)
	}

	existing, findErr := g.resolve(ctx, remote)
	var existingFile googleFile
	if findErr == nil {
		meta, err := g.getMeta(ctx, existing.ID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				// Cached entry was stale; drop it and resolve as a new file.
				g.invalidate()
				findErr = fmt.Errorf("%w: %s", model.ErrNotFound, remote)
			} else {
				return nil, err
			}
		} else {
			existingFile = meta
		}
	}
	name := model.BaseName(remote)
	parentRemote := model.ParentPath(remote)
	var isUpdate bool
	var fileID, parentID string
	if findErr == nil {
		if existingFile.isDir() {
			return nil, fmt.Errorf("%w: %s", model.ErrAlreadyExists, remote)
		}
		if !opts.Overwrite {
			return nil, fmt.Errorf("%w: %s", model.ErrAlreadyExists, remote)
		}
		isUpdate = true
		fileID = existingFile.ID
	} else {
		if !errors.Is(findErr, model.ErrNotFound) {
			return nil, findErr
		}
		pid, _, err := g.parentForNew(ctx, remote)
		if err != nil {
			return nil, err
		}
		parentID = pid
	}

	var cp googleUploadCheckpoint
	cpValid := false
	if len(opts.Checkpoint) > 0 {
		if parsed, ok := decodeGoogleCheckpoint(opts.Checkpoint); ok &&
			parsed.Path == remote && parsed.Size == opts.Size && parsed.SHA256 == opts.SHA256 {
			if isUpdate {
				if parsed.IsUpdate && parsed.FileID == fileID {
					cp = parsed
					cpValid = true
				}
			} else if !parsed.IsUpdate {
				cp = parsed
				cpValid = true
			}
		}
	}

	mimeType := guessMime(name, "")
	var resumed bool
	var completionID string
	var completed bool
	for attempt := 0; attempt < 2; attempt++ {
		completed = false
		completionID = ""
		var sessionURI string
		var acked int64
		haveSession := false
		if attempt == 0 && cpValid {
			st, err := g.queryGoogleSession(ctx, cp.SessionURI, opts.Size)
			if err != nil {
				return nil, err
			}
			if st.expired {
				cpValid = false
				cp = googleUploadCheckpoint{}
			} else if st.completed {
				completed = true
				completionID = st.fileID
				sessionURI = cp.SessionURI
				acked = opts.Size
				haveSession = true
				resumed = true
			} else {
				sessionURI = cp.SessionURI
				acked = st.offset
				haveSession = true
				resumed = true
				if acked > opts.Size {
					return nil, fmt.Errorf("google drive: session offset %d exceeds size %d", acked, opts.Size)
				}
			}
		}
		if !completed && !haveSession {
			uri, err := g.startGoogleUploadSession(ctx, isUpdate, fileID, name, parentID, mimeType, opts.Size)
			if err != nil {
				return nil, err
			}
			sessionURI = uri
			acked = 0
			resumed = false
			cp = googleUploadCheckpoint{
				Version:    googleUploadCheckpointVersion,
				Path:       remote,
				Size:       opts.Size,
				SHA256:     opts.SHA256,
				SessionURI: sessionURI,
				CreatedAt:  time.Now().UTC(),
				IsUpdate:   isUpdate,
			}
			if isUpdate {
				cp.FileID = fileID
			}
			cpValid = true
			if opts.OnCheckpoint != nil {
				data, err := json.Marshal(cp)
				if err != nil {
					return nil, err
				}
				if err := opts.OnCheckpoint(data); err != nil {
					return nil, err
				}
			}
		}
		if completed {
			break
		}
		if opts.OnProgress != nil && acked > 0 {
			opts.OnProgress(acked)
		}
		expired := false
		if opts.Size == 0 {
			res, err := g.uploadGoogleZero(ctx, sessionURI)
			if err != nil {
				return nil, err
			}
			if res.expired {
				expired = true
			} else if res.completed {
				completed = true
				completionID = res.fileID
			}
		} else {
			offset := acked
			for offset < opts.Size {
				n := googleUploadChunkSize
				if n <= 0 {
					n = 8 << 20
				}
				if rem := opts.Size - offset; n > rem {
					n = rem
				}
				res, err := g.uploadGoogleChunk(ctx, src, sessionURI, offset, n, opts.Size)
				if err != nil {
					return nil, err
				}
				if res.expired {
					expired = true
					break
				}
				if res.completed {
					completed = true
					completionID = res.fileID
					if completionID != "" {
						cp.FileID = completionID
					}
					offset = opts.Size
					if opts.OnProgress != nil {
						opts.OnProgress(offset)
					}
					if opts.OnCheckpoint != nil {
						data, err := json.Marshal(cp)
						if err != nil {
							return nil, err
						}
						if err := opts.OnCheckpoint(data); err != nil {
							return nil, err
						}
					}
					break
				}
				if res.acked <= offset {
					return nil, fmt.Errorf("google drive: upload made no progress at offset %d", offset)
				}
				offset = res.acked
				if opts.OnProgress != nil {
					opts.OnProgress(offset)
				}
				if opts.OnCheckpoint != nil {
					data, err := json.Marshal(cp)
					if err != nil {
						return nil, err
					}
					if err := opts.OnCheckpoint(data); err != nil {
						return nil, err
					}
				}
			}
			if !completed && !expired && offset >= opts.Size {
				// Status reported every byte acknowledged without a final 200/201.
				// Re-sending the final byte triggers finalization idempotently.
				res, err := g.uploadGoogleChunk(ctx, src, sessionURI, opts.Size-1, 1, opts.Size)
				if err != nil {
					return nil, err
				}
				if res.expired {
					expired = true
				} else if res.completed {
					completed = true
					completionID = res.fileID
				} else {
					st, qerr := g.queryGoogleSession(ctx, sessionURI, opts.Size)
					if qerr != nil {
						return nil, qerr
					}
					if st.completed {
						completed = true
						completionID = st.fileID
					} else if st.expired {
						expired = true
					} else {
						return nil, fmt.Errorf("google drive: upload reached size %d but session did not complete", opts.Size)
					}
				}
			}
		}
		if completed {
			break
		}
		if expired {
			cpValid = false
			cp = googleUploadCheckpoint{}
			if attempt == 1 {
				return nil, fmt.Errorf("google drive: upload session expired")
			}
			continue
		}
	}
	if !completed {
		return nil, fmt.Errorf("google drive: upload did not complete")
	}
	if opts.OnProgress != nil && opts.Size == 0 {
		opts.OnProgress(0)
	}
	if completionID == "" {
		completionID = fileID
	}
	if completionID == "" {
		return nil, fmt.Errorf("google drive: upload completed without a file id")
	}

	meta, err := g.getUploadMeta(ctx, completionID)
	if err != nil {
		return nil, err
	}
	integrityFail := func(format string, args ...any) (*providers.ResumableUploadResult, error) {
		err := fmt.Errorf("%w: google drive: %s", model.ErrIntegrity, fmt.Sprintf(format, args...))
		if !isUpdate {
			// A new upload only becomes visible after completion; remove a
			// corrupt file best-effort. Never delete an in-place update.
			delCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = g.deleteByID(delCtx, completionID)
			cancel()
		}
		g.invalidate()
		return nil, err
	}
	if meta.size() != opts.Size {
		return integrityFail("size mismatch: remote %d, expected %d", meta.size(), opts.Size)
	}
	h := md5.New()
	n, err := io.Copy(h, io.NewSectionReader(src, 0, opts.Size))
	if err != nil {
		return nil, fmt.Errorf("google drive: hash local source: %w", err)
	}
	if n != opts.Size {
		return integrityFail("local source ended after %d of %d bytes", n, opts.Size)
	}
	localMD5 := fmt.Sprintf("%x", h.Sum(nil))
	checksum := providers.RemoteChecksum{
		Size: meta.size(),
		MD5:  meta.MD5Checksum,
		ETag: googleChecksumETag(meta),
	}
	verification := "size"
	if meta.MD5Checksum != "" {
		if !strings.EqualFold(localMD5, meta.MD5Checksum) {
			return integrityFail("md5 mismatch: remote %s, local %s", meta.MD5Checksum, localMD5)
		}
		verification = "size+md5"
	}
	rf := googleToRemote(parentRemote, meta)
	rf.AccountID = g.accountID
	rf.AccountName = g.accountName
	rf.Provider = g.provider
	if rf.Provider == "" {
		rf.Provider = "gdrive"
	}
	result := &providers.ResumableUploadResult{
		File:         rf,
		Verified:     true,
		Verification: verification,
		Checksum:     checksum,
		Resumed:      resumed,
	}
	debuglog.Logf("provider", "google resumable verified remote=%s size=%d verification=%s resumed=%t", remote, opts.Size, verification, resumed)
	g.invalidate()
	return result, nil
}

// RemoteChecksum implements providers.ChecksumProvider for Google Drive.
// Google-native documents have no binary content, so they report size 0 and an
// empty MD5.
func (g *GoogleDrive) RemoteChecksum(ctx context.Context, remote string) (providers.RemoteChecksum, error) {
	remote = model.NormalizePath(remote)
	f, err := g.resolve(ctx, remote)
	if err != nil {
		return providers.RemoteChecksum{}, err
	}
	if f.isDir() {
		return providers.RemoteChecksum{}, fmt.Errorf("%w: %s", model.ErrNotFile, remote)
	}
	fields := "id,name,mimeType,size,md5Checksum,etag,modifiedTime"
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/files/"+url.PathEscape(f.ID)+"?fields="+fields+"&supportsAllDrives=true", nil, "", -1)
	if err != nil {
		return providers.RemoteChecksum{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return providers.RemoteChecksum{}, googleHTTPError(resp)
	}
	var meta googleFile
	if err := decodeJSON(resp, &meta); err != nil {
		return providers.RemoteChecksum{}, err
	}
	if meta.ETag == "" {
		meta.ETag = resp.Header.Get("ETag")
	}
	if meta.isGoogleNative() || f.isGoogleNative() {
		return providers.RemoteChecksum{Size: 0, ETag: googleChecksumETag(meta)}, nil
	}
	return providers.RemoteChecksum{
		Size: meta.size(),
		MD5:  meta.MD5Checksum,
		ETag: googleChecksumETag(meta),
	}, nil
}

func (g *GoogleDrive) deleteByID(ctx context.Context, id string) error {
	resp, err := g.do(ctx, http.MethodDelete, googleAPIBase+"/files/"+url.PathEscape(id)+"?supportsAllDrives=true", nil, "", -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 && resp.StatusCode != 200 {
		if resp.StatusCode == 404 {
			return fmt.Errorf("%w: google drive file", model.ErrNotFound)
		}
		return googleHTTPError(resp)
	}
	return nil
}

// Mkdir creates a Drive folder at remote, returning ErrAlreadyExists for the
// root or an existing path.
func (g *GoogleDrive) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrAlreadyExists
	}
	parentID, name, err := g.parentForNew(ctx, remote)
	if err != nil {
		return err
	}
	if _, err := g.resolve(ctx, remote); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	meta, _ := json.Marshal(map[string]any{"name": name, "parents": []string{parentID}, "mimeType": googleFolderMime})
	resp, err := g.do(ctx, http.MethodPost, googleAPIBase+"/files?fields=id&supportsAllDrives=true", bytes.NewReader(meta), "application/json", int64(len(meta)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return googleHTTPError(resp)
	}
	g.invalidate()
	return nil
}

// Delete removes the resolved file or folder by ID (Drive folders are deleted
// recursively by the API); the provider root is unsupported.
func (g *GoogleDrive) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrNotSupported
	}
	f, err := g.resolve(ctx, remote)
	if err != nil {
		return err
	}
	if err := g.deleteByID(ctx, f.ID); err != nil {
		return err
	}
	g.invalidate()
	return nil
}

// Move renames/moves a Drive item within the same drive, returning
// ErrAlreadyExists when dst exists and ErrNotSupported for the root.
func (g *GoogleDrive) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	f, err := g.resolve(ctx, src)
	if err != nil {
		return err
	}
	if _, err := g.resolve(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	dstParent, dstName, err := g.parentForNew(ctx, dst)
	if err != nil {
		return err
	}
	srcParentRemote := model.ParentPath(src)
	srcParent, err := g.resolve(ctx, srcParentRemote)
	if err != nil {
		return err
	}
	u := googleAPIBase + "/files/" + url.PathEscape(f.ID) + "?supportsAllDrives=true"
	if srcParent.ID != dstParent {
		u += "&addParents=" + url.QueryEscape(dstParent) + "&removeParents=" + url.QueryEscape(srcParent.ID)
	}
	meta, _ := json.Marshal(map[string]any{"name": dstName})
	resp, err := g.do(ctx, http.MethodPatch, u, bytes.NewReader(meta), "application/json", int64(len(meta)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if resp.StatusCode == 404 {
			return fmt.Errorf("%w: %s", model.ErrNotFound, src)
		}
		return googleHTTPError(resp)
	}
	g.invalidate()
	return nil
}

// Copy duplicates a single Drive file to dst; folder copies are not supported
// and existing destinations report ErrAlreadyExists.
func (g *GoogleDrive) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	f, err := g.resolve(ctx, src)
	if err != nil {
		return err
	}
	if f.isDir() {
		return fmt.Errorf("%w: copying Google Drive folders is not supported by the provider", model.ErrNotSupported)
	}
	if _, err := g.resolve(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	dstParent, dstName, err := g.parentForNew(ctx, dst)
	if err != nil {
		return err
	}
	meta, _ := json.Marshal(map[string]any{"name": dstName, "parents": []string{dstParent}})
	resp, err := g.do(ctx, http.MethodPost, googleAPIBase+"/files/"+url.PathEscape(f.ID)+"/copy?fields=id&supportsAllDrives=true", bytes.NewReader(meta), "application/json", int64(len(meta)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return googleHTTPError(resp)
	}
	g.invalidate()
	return nil
}

// Quota reads Drive storage usage and treats an unlimited or absent limit as -1.
func (g *GoogleDrive) Quota(ctx context.Context) (model.Quota, error) {
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/about?fields=storageQuota", nil, "", -1)
	if err != nil {
		return model.Quota{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return model.Quota{}, googleHTTPError(resp)
	}
	var about struct {
		StorageQuota struct {
			Limit string `json:"limit"`
			Usage string `json:"usage"`
		} `json:"storageQuota"`
	}
	if err := decodeJSON(resp, &about); err != nil {
		return model.Quota{}, err
	}
	total, _ := strconv.ParseInt(about.StorageQuota.Limit, 10, 64)
	used, _ := strconv.ParseInt(about.StorageQuota.Usage, 10, 64)
	if total == 0 {
		total = -1
	}
	return model.Quota{Used: used, Total: total}, nil
}

func (g *GoogleDrive) pathForID(ctx context.Context, id string) (string, error) {
	if id == "root" {
		return "/", nil
	}
	g.mu.Lock()
	if p, ok := g.pathID[id]; ok {
		g.mu.Unlock()
		return p, nil
	}
	g.mu.Unlock()
	parts := []string{}
	cur := id
	for depth := 0; depth < 40 && cur != "" && cur != "root"; depth++ {
		f, err := g.getMeta(ctx, cur)
		if err != nil {
			return "", err
		}
		parts = append(parts, f.Name)
		if len(f.Parents) == 0 {
			break
		}
		cur = f.Parents[0]
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	p := "/" + strings.Join(parts, "/")
	g.mu.Lock()
	g.pathID[id] = p
	g.mu.Unlock()
	return p, nil
}

// Search uses Drive's name query and filters results to remote's subtree,
// resolving full paths for matches. Results are capped at limit (default 200).
func (g *GoogleDrive) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	if limit <= 0 {
		limit = 200
	}
	q := fmt.Sprintf("name contains '%s' and trashed = false", googleEscapeQuery(strings.TrimSpace(query)))
	v := url.Values{}
	v.Set("q", q)
	v.Set("fields", "files("+googleFields+")")
	v.Set("pageSize", strconv.Itoa(limit))
	v.Set("supportsAllDrives", "true")
	resp, err := g.do(ctx, http.MethodGet, googleAPIBase+"/files?"+v.Encode(), nil, "", -1)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, googleHTTPError(resp)
	}
	var list struct {
		Files []googleFile `json:"files"`
	}
	if err := decodeJSON(resp, &list); err != nil {
		return nil, err
	}
	remote = model.NormalizePath(remote)
	prefix := strings.TrimSuffix(remote, "/")
	out := []model.RemoteFile{}
	for _, f := range list.Files {
		if len(out) >= limit {
			break
		}
		p, err := g.pathForID(ctx, f.ID)
		if err != nil {
			continue
		}
		if remote != "/" && !strings.HasPrefix(p, prefix+"/") {
			continue
		}
		rf := googleToRemote(model.ParentPath(p), f)
		rf.Path = p
		out = append(out, rf)
	}
	return out, nil
}

// Thumbnail fetches the provider-generated thumbnailLink for remote (up to
// 8 MiB) and returns the bytes and content type; missing thumbnails return
// ErrNotFound.
func (g *GoogleDrive) Thumbnail(ctx context.Context, remote string) ([]byte, string, error) {
	f, err := g.resolve(ctx, remote)
	if err != nil {
		return nil, "", err
	}
	if f.ThumbnailLink == "" {
		return nil, "", model.ErrNotFound
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.ThumbnailLink, nil)
	resp, err := g.hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", model.ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", fmt.Errorf("%w: thumbnail unavailable", model.ErrNotFound)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "", err
	}
	mt := resp.Header.Get("Content-Type")
	if mt == "" {
		mt = mime.TypeByExtension(path.Ext(f.ThumbnailLink))
	}
	return data, mt, nil
}

// Close implements Provider; GoogleDrive keeps no long-lived transport
// resources beyond its in-memory metadata cache.
func (g *GoogleDrive) Close() error { return nil }

var _ providers.Provider = (*GoogleDrive)(nil)
var _ providers.ThumbnailProvider = (*GoogleDrive)(nil)
var _ providers.ChecksumProvider = (*GoogleDrive)(nil)
var _ providers.ResumableUploader = (*GoogleDrive)(nil)
var _ = oauth.Config{}
