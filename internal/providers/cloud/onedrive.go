package cloud

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const onedriveMaxRetries = 3
const onedriveVerifySelect = "id,name,size,file,hashes,lastModifiedDateTime,createdDateTime,eTag,cTag,parentReference"

var (
	graphBase = "https://graph.microsoft.com/v1.0"

	// onedriveUploadChunkSize is a package variable so tests can override it.
	// Production default is 10 MiB = 32 * 320 KiB, a valid Graph chunk size.
	onedriveUploadChunkSize int64 = 10 * 1024 * 1024
	onedriveRetryBackoff          = 100 * time.Millisecond
)

func init() {
	providers.Register(providers.Registration{
		Spec: model.ProviderSpec{
			ID:          "onedrive",
			Name:        "Microsoft OneDrive",
			Description: "Browse, stream and edit personal OneDrive or work/school OneDrive files through Microsoft Graph.",
			Color:       "#0F6CBD",
			Glyph:       "onedrive",
			OAuth:       true,
			DocsURL:     "https://learn.microsoft.com/graph/api/resources/driveitem",
			Fields: []model.FieldSpec{
				{Key: "client_id", Label: "Application (client) ID", Type: "text", Required: true, Placeholder: "00000000-0000-0000-0000-000000000000"},
				{Key: "client_secret", Label: "Client secret (optional for public clients)", Type: "secret", Required: false, Secret: true},
				{Key: "refresh_token", Label: "Refresh token", Type: "secret", Required: true, Secret: true, Help: "Obtained once through the SkyFiles Microsoft sign-in flow."},
				{Key: "account_type", Label: "Account type", Type: "choice", Required: false, Default: "common", Choices: []model.Choice{{Value: "common", Label: "Personal + work/school"}, {Value: "consumers", Label: "Personal only"}, {Value: "organizations", Label: "Work/school only"}}},
			},
		},
		New: newOneDrive,
	})
}

// OneDrive implements Provider for Microsoft Graph /me/drive.
type OneDrive struct {
	ts *tokenSource
	hc *http.Client
}

type graphItem struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Size                 int64  `json:"size"`
	LastModifiedDateTime string `json:"lastModifiedDateTime"`
	CreatedDateTime      string `json:"createdDateTime"`
	ETag                 string `json:"eTag"`
	CTag                 string `json:"cTag"`
	Folder               *struct {
		ChildCount int `json:"childCount"`
	} `json:"folder"`
	File *struct {
		MimeType string `json:"mimeType"`
		Hashes   *struct {
			Sha1Hash     string `json:"sha1Hash"`
			QuickXorHash string `json:"quickXorHash"`
			Crc32Hash    string `json:"crc32Hash"`
		} `json:"hashes"`
	} `json:"file"`
	ParentReference *struct {
		DriveID string `json:"driveId"`
		ID      string `json:"id"`
		Path    string `json:"path"`
	} `json:"parentReference"`
}

func (g graphItem) isDir() bool { return g.Folder != nil }

func newOneDrive(account model.Account, secrets map[string]string) (providers.Provider, error) {
	if err := requireFields(map[string]string{"client_id": account.Config["client_id"], "refresh_token": secrets["refresh_token"]}, "client_id", "refresh_token"); err != nil {
		return nil, err
	}
	tenant := strings.TrimSpace(account.Config["account_type"])
	if tenant == "" {
		tenant = "common"
	}
	tokenURL := fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", url.PathEscape(tenant))
	cfg := buildOAuthConfig(tokenURL, account.Config["client_id"], secrets["client_secret"], []string{"Files.ReadWrite.All", "offline_access", "User.Read"})
	hc := newHTTPClient()
	return &OneDrive{ts: newTokenSource(cfg, secrets["refresh_token"], hc), hc: hc}, nil
}

func graphSegments(remote string) []string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return nil
	}
	segs := strings.Split(strings.TrimPrefix(remote, "/"), "/")
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		if s != "" {
			out = append(out, url.PathEscape(s))
		}
	}
	return out
}

func graphItemURL(remote string) string {
	segs := graphSegments(remote)
	if len(segs) == 0 {
		return graphBase + "/me/drive/root"
	}
	return graphBase + "/me/drive/root:/" + strings.Join(segs, "/")
}

func graphChildrenURL(remote string) string {
	segs := graphSegments(remote)
	if len(segs) == 0 {
		return graphBase + "/me/drive/root/children"
	}
	return graphBase + "/me/drive/root:/" + strings.Join(segs, "/") + ":/children"
}

func graphContentURL(remote string) string {
	segs := graphSegments(remote)
	if len(segs) == 0 {
		return ""
	}
	return graphBase + "/me/drive/root:/" + strings.Join(segs, "/") + ":/content"
}

func (o *OneDrive) do(ctx context.Context, method, rawURL string, body io.Reader, contentType string, contentLength int64) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := o.ts.Token(ctx)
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
		if body != nil && contentLength >= 0 {
			req.ContentLength = contentLength
		}
		resp, err := o.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			o.ts.Invalidate()
			if body != nil {
				if s, ok := body.(io.Seeker); ok {
					_, _ = s.Seek(0, io.SeekStart)
					continue
				}
				return nil, fmt.Errorf("%w: access token expired during upload", model.ErrAuth)
			}
			continue
		}
		return resp, nil
	}
	return nil, fmt.Errorf("%w: onedrive authorization failed", model.ErrAuth)
}

func graphHTTPError(resp *http.Response) error {
	return graphBodyError(resp.StatusCode, []byte(readBody(resp)))
}

func graphBodyError(status int, body []byte) error {
	raw := strings.TrimSpace(string(body))
	msg := raw
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: onedrive: %s", model.ErrAuth, msg)
	case http.StatusNotFound:
		return fmt.Errorf("%w: onedrive: %s", model.ErrNotFound, msg)
	case http.StatusConflict:
		return fmt.Errorf("%w: onedrive: %s", model.ErrAlreadyExists, msg)
	case http.StatusForbidden:
		return fmt.Errorf("%w: onedrive: %s", model.ErrPermission, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: onedrive throttled: %s", model.ErrUnavailable, msg)
	}
	if status >= 500 {
		return fmt.Errorf("%w: onedrive: %s", model.ErrUnavailable, msg)
	}
	return fmt.Errorf("onedrive: HTTP %d: %s", status, msg)
}

func graphToRemote(parentRemote string, it graphItem) model.RemoteFile {
	rf := model.RemoteFile{
		Name:       it.Name,
		Path:       model.JoinRemote(parentRemote, it.Name),
		IsDir:      it.isDir(),
		Size:       it.Size,
		ModifiedAt: parseTime(it.LastModifiedDateTime),
		CreatedAt:  parseTime(it.CreatedDateTime),
		ETag:       it.ETag,
	}
	if rf.ETag == "" {
		rf.ETag = it.CTag
	}
	if it.File != nil && it.File.MimeType != "" {
		rf.MimeType = it.File.MimeType
	}
	if rf.IsDir {
		rf.Size = 0
		rf.MimeType = ""
	} else if rf.MimeType == "" {
		rf.MimeType = guessMime(it.Name, "")
	}
	rf.Kind = model.KindFor(rf.Name, rf.MimeType, rf.IsDir)
	if rf.ETag == "" {
		rf.ETag = it.ID + ":" + it.LastModifiedDateTime
	}
	rf.Extra = map[string]string{"id": it.ID}
	return rf
}

func (o *OneDrive) getItem(ctx context.Context, remote string) (graphItem, error) {
	return o.getItemSelect(ctx, remote, "")
}

func (o *OneDrive) getItemSelect(ctx context.Context, remote, selectFields string) (graphItem, error) {
	rawURL := graphItemURL(remote)
	if selectFields != "" {
		rawURL += "?$select=" + selectFields
	} else if model.NormalizePath(remote) == "/" {
		rawURL += "?$select=id,name,size,folder,root,lastModifiedDateTime,createdDateTime,eTag"
	}
	resp, err := o.do(ctx, http.MethodGet, rawURL, nil, "", -1)
	if err != nil {
		return graphItem{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if resp.StatusCode == 404 {
			return graphItem{}, fmt.Errorf("%w: %s", model.ErrNotFound, remote)
		}
		return graphItem{}, graphHTTPError(resp)
	}
	var it graphItem
	if err := decodeJSON(resp, &it); err != nil {
		return graphItem{}, err
	}
	return it, nil
}

// Test calls the Graph /me endpoint and returns the user principal name or a
// generic label.
func (o *OneDrive) Test(ctx context.Context) (string, error) {
	resp, err := o.do(ctx, http.MethodGet, graphBase+"/me?$select=displayName,userPrincipalName", nil, "", -1)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", graphHTTPError(resp)
	}
	var me struct {
		DisplayName       string `json:"displayName"`
		UserPrincipalName string `json:"userPrincipalName"`
	}
	if err := decodeJSON(resp, &me); err != nil {
		return "", err
	}
	if me.UserPrincipalName != "" {
		return me.UserPrincipalName, nil
	}
	return "OneDrive", nil
}

// List pages through Graph children under remote (up to 100 pages) and returns
// normalized entries; non-directory paths report ErrNotDir.
func (o *OneDrive) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote != "/" {
		it, err := o.getItem(ctx, remote)
		if err != nil {
			return nil, err
		}
		if !it.isDir() {
			return nil, model.ErrNotDir
		}
	}
	next := graphChildrenURL(remote) + "?$top=200"
	out := []model.RemoteFile{}
	for page := 0; page < 100 && next != ""; page++ {
		resp, err := o.do(ctx, http.MethodGet, next, nil, "", -1)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			err := graphHTTPError(resp)
			_ = resp.Body.Close()
			return nil, err
		}
		var list struct {
			Value    []graphItem `json:"value"`
			NextLink string      `json:"@odata.nextLink"`
		}
		err = decodeJSON(resp, &list)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, it := range list.Value {
			out = append(out, graphToRemote(remote, it))
		}
		next = list.NextLink
	}
	return out, nil
}

// Stat returns metadata for remote via Graph; the provider root is a synthetic
// folder.
func (o *OneDrive) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.RemoteFile{Name: "", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	it, err := o.getItem(ctx, remote)
	if err != nil {
		return model.RemoteFile{}, err
	}
	return graphToRemote(model.ParentPath(remote), it), nil
}

// ReadRange downloads up to length bytes at offset from the Graph content
// endpoint with a Range header, handling full responses, unsatisfiable ranges
// and a one-time token refresh.
func (o *OneDrive) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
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
	contentURL := graphContentURL(remote)
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := o.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, contentURL, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
		resp, err := o.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", model.ErrUnavailable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_ = resp.Body.Close()
			o.ts.Invalidate()
			continue
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusPartialContent:
			return io.ReadAll(io.LimitReader(resp.Body, length))
		case http.StatusOK:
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
		case http.StatusNotFound:
			return nil, fmt.Errorf("%w: %s", model.ErrNotFound, remote)
		default:
			return nil, graphHTTPError(resp)
		}
	}
	return nil, fmt.Errorf("%w: onedrive authorization failed", model.ErrAuth)
}

// Upload sends r to remote through the resumable Graph upload session path,
// deriving the size and checksum verification from the buffered source when
// needed.
func (o *OneDrive) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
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
	_, err = o.ResumableUpload(ctx, src, providers.ResumableUploadOptions{
		Path:      remote,
		Size:      n,
		Overwrite: overwrite,
	})
	return err
}

// RemoteChecksum returns OneDrive's remote integrity metadata for a file.
func (o *OneDrive) RemoteChecksum(ctx context.Context, remote string) (providers.RemoteChecksum, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return providers.RemoteChecksum{}, model.ErrNotFile
	}
	it, err := o.getItemSelect(ctx, remote, "id,name,size,file,hashes,eTag,cTag")
	if err != nil {
		return providers.RemoteChecksum{}, err
	}
	if it.isDir() {
		return providers.RemoteChecksum{}, model.ErrNotFile
	}
	sha1Hex := ""
	if it.File != nil && it.File.Hashes != nil {
		sha1Hex = strings.ToLower(strings.TrimSpace(it.File.Hashes.Sha1Hash))
	}
	etag := it.ETag
	if etag == "" {
		etag = it.CTag
	}
	if etag == "" {
		etag = it.ID
	}
	return providers.RemoteChecksum{
		Size: it.Size,
		SHA1: sha1Hex,
		ETag: etag,
	}, nil
}

type onedriveUploadCheckpoint struct {
	Version   int       `json:"Version"`
	Path      string    `json:"Path"`
	Size      int64     `json:"Size"`
	SHA256    string    `json:"SHA256"`
	UploadURL string    `json:"UploadURL"`
	ExpiresAt time.Time `json:"ExpiresAt"`
	CreatedAt time.Time `json:"CreatedAt"`
}

type onedriveUploadResponse struct {
	status int
	body   []byte
}

type onedriveUploadSessionStatus struct {
	ExpirationDateTime string   `json:"expirationDateTime"`
	NextExpectedRanges []string `json:"nextExpectedRanges"`
}

// parseGraphTime parses RFC3339Nano or RFC3339 Microsoft Graph timestamps,
// returning the zero time when the input is empty or invalid.
func parseGraphTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
	}
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// onedriveNextOffset extracts the smallest next expected start offset from
// Graph range strings; ok is false when no ranges are present.
func onedriveNextOffset(ranges []string) (int64, bool, error) {
	if len(ranges) == 0 {
		return 0, false, nil
	}
	min := int64(-1)
	for _, r := range ranges {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		start := r
		if i := strings.IndexByte(r, '-'); i >= 0 {
			start = r[:i]
		}
		start = strings.TrimSpace(start)
		v, err := strconv.ParseInt(start, 10, 64)
		if err != nil || v < 0 {
			return 0, false, fmt.Errorf("invalid onedrive upload range %q", r)
		}
		if min < 0 || v < min {
			min = v
		}
	}
	if min < 0 {
		return 0, false, nil
	}
	return min, true, nil
}

// onedriveWaitRetry sleeps for an exponential backoff using
// onedriveRetryBackoff or returns early if ctx is canceled.
func onedriveWaitRetry(ctx context.Context, attempt int) error {
	d := onedriveRetryBackoff << attempt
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

// onedriveCreateSession creates a Graph upload session with fail or replace
// conflict behavior and returns the upload URL plus its expiration.
func (o *OneDrive) onedriveCreateSession(ctx context.Context, remote string, overwrite bool) (string, time.Time, error) {
	behavior := "fail"
	if overwrite {
		behavior = "replace"
	}
	payload, _ := json.Marshal(map[string]any{
		"item": map[string]any{
			"@microsoft.graph.conflictBehavior": behavior,
			"name":                              model.BaseName(remote),
		},
	})
	rawURL := graphItemURL(remote) + ":/createUploadSession"
	for retries := 0; ; {
		resp, err := o.do(ctx, http.MethodPost, rawURL, bytes.NewReader(payload), "application/json", int64(len(payload)))
		if err != nil {
			if !errors.Is(err, model.ErrUnavailable) || retries >= onedriveMaxRetries {
				return "", time.Time{}, err
			}
			if werr := onedriveWaitRetry(ctx, retries); werr != nil {
				return "", time.Time{}, werr
			}
			retries++
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			err := graphHTTPError(resp)
			_ = resp.Body.Close()
			if retries >= onedriveMaxRetries {
				return "", time.Time{}, err
			}
			if werr := onedriveWaitRetry(ctx, retries); werr != nil {
				return "", time.Time{}, werr
			}
			retries++
			continue
		}
		if resp.StatusCode != 200 && resp.StatusCode != 201 {
			err := graphHTTPError(resp)
			_ = resp.Body.Close()
			return "", time.Time{}, err
		}
		var out struct {
			UploadURL          string `json:"uploadUrl"`
			ExpirationDateTime string `json:"expirationDateTime"`
		}
		err = decodeJSON(resp, &out)
		_ = resp.Body.Close()
		if err != nil {
			return "", time.Time{}, err
		}
		if out.UploadURL == "" {
			return "", time.Time{}, fmt.Errorf("onedrive createUploadSession: missing uploadUrl")
		}
		return out.UploadURL, parseGraphTime(out.ExpirationDateTime), nil
	}
}

// onedriveSessionGetStatus queries a preauthenticated upload URL. Graph upload
// URLs are self-authenticating, so no Authorization header is attached.
func (o *OneDrive) onedriveSessionGetStatus(ctx context.Context, uploadURL string) (*onedriveUploadResponse, error) {
	for retries := 0; ; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, uploadURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := o.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: onedrive upload status: %v", model.ErrUnavailable, err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: onedrive upload status: %v", model.ErrUnavailable, rerr)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, graphBodyError(resp.StatusCode, body)
		}
		return &onedriveUploadResponse{status: resp.StatusCode, body: body}, nil
	}
}

// onedriveSessionPut uploads a byte range to a preauthenticated upload URL
// without an Authorization header.
func (o *OneDrive) onedriveSessionPut(ctx context.Context, uploadURL string, src io.ReaderAt, start, length, total int64) (*onedriveUploadResponse, error) {
	rangeHeader := fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, total)
	if total == 0 {
		rangeHeader = "bytes 0-0/0"
	}
	for retries := 0; ; {
		var body io.Reader
		if length > 0 {
			body = io.NewSectionReader(src, start, length)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, body)
		if err != nil {
			return nil, err
		}
		req.ContentLength = length
		req.Header.Set("Content-Range", rangeHeader)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := o.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: onedrive upload chunk: %v", model.ErrUnavailable, err)
		}
		respBody, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, fmt.Errorf("%w: onedrive upload chunk: %v", model.ErrUnavailable, rerr)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if retries < onedriveMaxRetries {
				if werr := onedriveWaitRetry(ctx, retries); werr != nil {
					return nil, werr
				}
				retries++
				continue
			}
			return nil, graphBodyError(resp.StatusCode, respBody)
		}
		return &onedriveUploadResponse{status: resp.StatusCode, body: respBody}, nil
	}
}

// onedriveSHA1 computes the lowercase hex SHA-1 of size bytes from src for
// OneDrive hash verification.
func onedriveSHA1(src io.ReaderAt, size int64) (string, error) {
	h := sha1.New()
	if size > 0 {
		if _, err := io.Copy(h, io.NewSectionReader(src, 0, size)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// onedriveDecodeFinalItem parses a final upload response item and falls back to
// a fresh Graph metadata lookup when the response lacks hashes needed for
// verification.
func onedriveDecodeFinalItem(ctx context.Context, o *OneDrive, remote string, body []byte) (*graphItem, error) {
	var it graphItem
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &it); err != nil {
			return nil, fmt.Errorf("decode onedrive upload response: %w", err)
		}
	}
	hasSHA1 := it.File != nil && it.File.Hashes != nil && strings.TrimSpace(it.File.Hashes.Sha1Hash) != ""
	if (it.ID == "" && it.Name == "") || !hasSHA1 {
		got, err := o.getItemSelect(ctx, remote, onedriveVerifySelect)
		if err == nil {
			return &got, nil
		}
		if it.ID == "" && it.Name == "" {
			return nil, err
		}
	}
	if it.Name == "" {
		it.Name = model.BaseName(remote)
	}
	return &it, nil
}

// onedriveVerifyResult validates the committed remote item's size and, when
// exposed, SHA-1 hash against the local source and builds the verified result.
func (o *OneDrive) onedriveVerifyResult(ctx context.Context, src io.ReaderAt, remote string, opts providers.ResumableUploadOptions, it *graphItem, resumed bool) (*providers.ResumableUploadResult, error) {
	if it == nil || (it.ID == "" && it.Name == "") {
		got, err := o.getItemSelect(ctx, remote, onedriveVerifySelect)
		if err != nil {
			return nil, err
		}
		it = &got
	}
	item := *it
	if item.Name == "" {
		item.Name = model.BaseName(remote)
	}
	if item.Size != opts.Size {
		return nil, fmt.Errorf("%w: onedrive remote size %d != source size %d", model.ErrIntegrity, item.Size, opts.Size)
	}
	rf := graphToRemote(model.ParentPath(remote), item)
	if rf.Name == "" {
		rf.Name = item.Name
	}
	if rf.Path == "" || rf.Path == "/" {
		rf.Path = remote
	}
	remoteSHA1 := ""
	if item.File != nil && item.File.Hashes != nil {
		remoteSHA1 = strings.ToLower(strings.TrimSpace(item.File.Hashes.Sha1Hash))
	}
	verification := "size"
	checksum := providers.RemoteChecksum{
		Size: item.Size,
		SHA1: remoteSHA1,
		ETag: rf.ETag,
	}
	if remoteSHA1 != "" {
		localSHA1, err := onedriveSHA1(src, opts.Size)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(localSHA1, remoteSHA1) {
			return nil, fmt.Errorf("%w: onedrive sha1 mismatch: remote %s != local %s", model.ErrIntegrity, remoteSHA1, localSHA1)
		}
		verification = "size+sha1"
	}
	debuglog.Logf("provider", "onedrive resumable verified remote=%s size=%d verification=%s resumed=%t", remote, opts.Size, verification, resumed)
	return &providers.ResumableUploadResult{
		File:         rf,
		Verified:     true,
		Verification: verification,
		Checksum:     checksum,
		Resumed:      resumed,
	}, nil
}

// onedriveSessionStatus fetches and decodes the next expected ranges for an
// upload session; non-200 responses return no decoded status.
func (o *OneDrive) onedriveSessionStatus(ctx context.Context, uploadURL string) (*onedriveUploadResponse, *onedriveUploadSessionStatus, error) {
	resp, err := o.onedriveSessionGetStatus(ctx, uploadURL)
	if err != nil {
		return nil, nil, err
	}
	if resp.status != http.StatusOK {
		return resp, nil, nil
	}
	var st onedriveUploadSessionStatus
	if err := json.Unmarshal(resp.body, &st); err != nil {
		return resp, nil, fmt.Errorf("onedrive upload status: %w", err)
	}
	return resp, &st, nil
}

// ResumableUpload implements Graph upload sessions with checkpointing and
// post-commit size/SHA-1 verification. On a mismatch the returned error wraps
// model.ErrIntegrity and the remote file is kept for inspection.
func (o *OneDrive) ResumableUpload(ctx context.Context, src io.ReaderAt, opts providers.ResumableUploadOptions) (*providers.ResumableUploadResult, error) {
	remote := model.NormalizePath(opts.Path)
	debuglog.Logf("provider", "onedrive resumable start remote=%s size=%d checkpointPresent=%t overwrite=%t", remote, opts.Size, len(opts.Checkpoint) > 0, opts.Overwrite)
	if remote == "/" {
		return nil, model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return nil, err
	}
	if opts.Size < 0 {
		return nil, fmt.Errorf("%w: invalid upload size", model.ErrInvalidPath)
	}
	existing, err := o.getItem(ctx, remote)
	if err == nil {
		if existing.isDir() || !opts.Overwrite {
			return nil, model.ErrAlreadyExists
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}

	chunkSize := onedriveUploadChunkSize
	if chunkSize <= 0 {
		chunkSize = 10 * 1024 * 1024
	}

	var cp onedriveUploadCheckpoint
	uploadURL := ""
	var expires time.Time
	var offset int64
	resumed := false
	if len(opts.Checkpoint) > 0 {
		var parsed onedriveUploadCheckpoint
		if json.Unmarshal(opts.Checkpoint, &parsed) == nil &&
			parsed.Version == 1 &&
			model.NormalizePath(parsed.Path) == remote &&
			parsed.Size == opts.Size &&
			strings.EqualFold(parsed.SHA256, opts.SHA256) &&
			parsed.UploadURL != "" &&
			(parsed.ExpiresAt.IsZero() || time.Now().Add(5*time.Minute).Before(parsed.ExpiresAt)) {
			cp = parsed
			uploadURL = parsed.UploadURL
			expires = parsed.ExpiresAt
			resumed = true
			resp, st, err := o.onedriveSessionStatus(ctx, uploadURL)
			if err != nil {
				return nil, err
			}
			switch resp.status {
			case http.StatusOK:
				if exp := parseGraphTime(st.ExpirationDateTime); !exp.IsZero() {
					expires = exp
					cp.ExpiresAt = exp
				}
				if len(st.NextExpectedRanges) == 0 {
					item, ierr := o.getItemSelect(ctx, remote, onedriveVerifySelect)
					if ierr == nil {
						return o.onedriveVerifyResult(ctx, src, remote, opts, &item, true)
					}
					if !errors.Is(ierr, model.ErrNotFound) {
						return nil, ierr
					}
					uploadURL = ""
					offset = 0
					resumed = false
				} else {
					next, ok, perr := onedriveNextOffset(st.NextExpectedRanges)
					if perr != nil {
						return nil, perr
					}
					if !ok || next > opts.Size {
						uploadURL = ""
						offset = 0
						resumed = false
					} else {
						offset = next
						resumed = true
					}
				}
			case http.StatusNotFound, http.StatusGone:
				uploadURL = ""
				offset = 0
				resumed = false
			default:
				return nil, graphBodyError(resp.status, resp.body)
			}
		}
	}

	emitCheckpoint := func() error {
		cp.Version = 1
		cp.Path = remote
		cp.Size = opts.Size
		cp.SHA256 = opts.SHA256
		cp.UploadURL = uploadURL
		cp.ExpiresAt = expires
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
	stalls := 0
	for {
		if uploadURL == "" {
			u, exp, err := o.onedriveCreateSession(ctx, remote, opts.Overwrite)
			if err != nil {
				return nil, err
			}
			uploadURL = u
			expires = exp
			offset = 0
			resumed = false
			cp = onedriveUploadCheckpoint{
				Version:   1,
				Path:      remote,
				Size:      opts.Size,
				SHA256:    opts.SHA256,
				UploadURL: uploadURL,
				ExpiresAt: expires,
				CreatedAt: time.Now().UTC(),
			}
			if err := emitCheckpoint(); err != nil {
				return nil, err
			}
		}

		if opts.Size == 0 {
			resp, err := o.onedriveSessionPut(ctx, uploadURL, src, 0, 0, 0)
			if err != nil {
				return nil, err
			}
			switch resp.status {
			case http.StatusOK, http.StatusCreated:
				item, err := onedriveDecodeFinalItem(ctx, o, remote, resp.body)
				if err != nil {
					return nil, err
				}
				if opts.OnProgress != nil {
					opts.OnProgress(0)
				}
				return o.onedriveVerifyResult(ctx, src, remote, opts, item, resumed)
			case http.StatusAccepted:
				sresp, st, err := o.onedriveSessionStatus(ctx, uploadURL)
				if err != nil {
					return nil, err
				}
				if sresp.status == http.StatusOK && st != nil && len(st.NextExpectedRanges) == 0 {
					item, ierr := o.getItemSelect(ctx, remote, onedriveVerifySelect)
					if ierr != nil {
						return nil, ierr
					}
					return o.onedriveVerifyResult(ctx, src, remote, opts, &item, resumed)
				}
				if sresp.status == http.StatusNotFound || sresp.status == http.StatusGone {
					sessionRestarts++
					if sessionRestarts > 3 {
						return nil, fmt.Errorf("%w: onedrive upload session expired repeatedly", model.ErrUnavailable)
					}
					uploadURL = ""
					offset = 0
					resumed = false
					continue
				}
				if sresp.status != http.StatusOK {
					return nil, graphBodyError(sresp.status, sresp.body)
				}
				return nil, fmt.Errorf("%w: onedrive zero-byte upload still pending", model.ErrUnavailable)
			case http.StatusNotFound, http.StatusGone:
				sessionRestarts++
				if sessionRestarts > 3 {
					return nil, fmt.Errorf("%w: onedrive upload session expired repeatedly", model.ErrUnavailable)
				}
				uploadURL = ""
				offset = 0
				resumed = false
				continue
			case http.StatusRequestedRangeNotSatisfiable:
				sresp, st, err := o.onedriveSessionStatus(ctx, uploadURL)
				if err != nil {
					return nil, err
				}
				if sresp.status == http.StatusOK && st != nil && len(st.NextExpectedRanges) == 0 {
					item, ierr := o.getItemSelect(ctx, remote, onedriveVerifySelect)
					if ierr != nil {
						return nil, ierr
					}
					return o.onedriveVerifyResult(ctx, src, remote, opts, &item, resumed)
				}
				if sresp.status == http.StatusNotFound || sresp.status == http.StatusGone {
					sessionRestarts++
					if sessionRestarts > 3 {
						return nil, fmt.Errorf("%w: onedrive upload session expired repeatedly", model.ErrUnavailable)
					}
					uploadURL = ""
					offset = 0
					resumed = false
					continue
				}
				if sresp.status != http.StatusOK {
					return nil, graphBodyError(sresp.status, sresp.body)
				}
				return nil, fmt.Errorf("%w: onedrive zero-byte upload pending after range error", model.ErrUnavailable)
			default:
				return nil, graphBodyError(resp.status, resp.body)
			}
		}

		restartSession := false
		for offset < opts.Size {
			length := opts.Size - offset
			if length > chunkSize {
				length = chunkSize
			}
			resp, err := o.onedriveSessionPut(ctx, uploadURL, src, offset, length, opts.Size)
			if err != nil {
				return nil, err
			}
			switch resp.status {
			case http.StatusAccepted:
				var st onedriveUploadSessionStatus
				if len(bytes.TrimSpace(resp.body)) > 0 {
					if err := json.Unmarshal(resp.body, &st); err != nil {
						return nil, fmt.Errorf("decode onedrive upload response: %w", err)
					}
				}
				if exp := parseGraphTime(st.ExpirationDateTime); !exp.IsZero() {
					expires = exp
					cp.ExpiresAt = exp
				}
				next, ok, perr := onedriveNextOffset(st.NextExpectedRanges)
				if perr != nil {
					return nil, perr
				}
				if !ok {
					next = offset + length
				}
				if next < 0 || next > opts.Size {
					return nil, fmt.Errorf("%w: onedrive invalid next offset %d", model.ErrUnavailable, next)
				}
				if next == offset {
					stalls++
					if stalls > 3 {
						return nil, fmt.Errorf("%w: onedrive upload made no progress at offset %d", model.ErrUnavailable, offset)
					}
				} else {
					stalls = 0
				}
				offset = next
				if err := emitCheckpoint(); err != nil {
					return nil, err
				}
				if opts.OnProgress != nil {
					opts.OnProgress(offset)
				}
			case http.StatusOK, http.StatusCreated:
				item, err := onedriveDecodeFinalItem(ctx, o, remote, resp.body)
				if err != nil {
					return nil, err
				}
				if opts.OnProgress != nil {
					opts.OnProgress(opts.Size)
				}
				return o.onedriveVerifyResult(ctx, src, remote, opts, item, resumed)
			case http.StatusNotFound, http.StatusGone:
				restartSession = true
			case http.StatusRequestedRangeNotSatisfiable:
				sresp, st, err := o.onedriveSessionStatus(ctx, uploadURL)
				if err != nil {
					return nil, err
				}
				switch sresp.status {
				case http.StatusOK:
					next, ok, perr := onedriveNextOffset(st.NextExpectedRanges)
					if perr != nil {
						return nil, perr
					}
					if ok {
						if next < 0 || next > opts.Size {
							return nil, fmt.Errorf("%w: onedrive invalid next offset %d", model.ErrUnavailable, next)
						}
						if next == offset {
							stalls++
							if stalls > 3 {
								return nil, fmt.Errorf("%w: onedrive upload made no progress after 416 at offset %d", model.ErrUnavailable, offset)
							}
						} else {
							stalls = 0
						}
						offset = next
						if err := emitCheckpoint(); err != nil {
							return nil, err
						}
						if opts.OnProgress != nil {
							opts.OnProgress(offset)
						}
					} else {
						item, ierr := o.getItemSelect(ctx, remote, onedriveVerifySelect)
						if ierr != nil {
							return nil, ierr
						}
						return o.onedriveVerifyResult(ctx, src, remote, opts, &item, resumed)
					}
				case http.StatusNotFound, http.StatusGone:
					restartSession = true
				default:
					return nil, graphBodyError(sresp.status, sresp.body)
				}
			default:
				return nil, graphBodyError(resp.status, resp.body)
			}
			if restartSession {
				break
			}
		}
		if restartSession {
			sessionRestarts++
			if sessionRestarts > 3 {
				return nil, fmt.Errorf("%w: onedrive upload session expired repeatedly", model.ErrUnavailable)
			}
			uploadURL = ""
			offset = 0
			resumed = false
			continue
		}
		if opts.Size > 0 && offset >= opts.Size {
			// All bytes were accepted by 202 responses; probe the resulting item.
			item, ierr := o.getItemSelect(ctx, remote, onedriveVerifySelect)
			if ierr != nil {
				return nil, fmt.Errorf("%w: onedrive upload completed ranges but item unavailable: %v", model.ErrUnavailable, ierr)
			}
			return o.onedriveVerifyResult(ctx, src, remote, opts, &item, resumed)
		}
		break
	}
	return nil, fmt.Errorf("%w: onedrive upload ended unexpectedly", model.ErrUnavailable)
}

// Mkdir creates a folder under the parent with conflictBehavior fail; existing
// paths, the root and conflicts report ErrAlreadyExists.
func (o *OneDrive) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrAlreadyExists
	}
	if _, err := o.getItem(ctx, remote); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	parentRemote := model.ParentPath(remote)
	childrenURL := graphChildrenURL(parentRemote)
	name := model.BaseName(remote)
	payload, _ := json.Marshal(map[string]any{"name": name, "folder": map[string]any{}, "@microsoft.graph.conflictBehavior": "fail"})
	resp, err := o.do(ctx, http.MethodPost, childrenURL, bytes.NewReader(payload), "application/json", int64(len(payload)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		if resp.StatusCode == 409 {
			return model.ErrAlreadyExists
		}
		return graphHTTPError(resp)
	}
	return nil
}

// Delete verifies the item exists and removes it via Graph, treating a missing
// deletion response as success; the provider root is unsupported.
func (o *OneDrive) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrNotSupported
	}
	// Verify it exists to produce a precise ErrNotFound.
	if _, err := o.getItem(ctx, remote); err != nil {
		return err
	}
	resp, err := o.do(ctx, http.MethodDelete, graphItemURL(remote), nil, "", -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 && resp.StatusCode != 200 && resp.StatusCode != 404 {
		return graphHTTPError(resp)
	}
	return nil
}

// Move renames src and/or moves it under dst's parent via PATCH, returning
// ErrAlreadyExists when dst exists and ErrNotSupported for the root.
func (o *OneDrive) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	item, err := o.getItem(ctx, src)
	if err != nil {
		return err
	}
	if _, err := o.getItem(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	parent, err := o.getItem(ctx, model.ParentPath(dst))
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"name":            model.BaseName(dst),
		"parentReference": map[string]any{"id": parent.ID},
	})
	resp, err := o.do(ctx, http.MethodPatch, graphItemURL(src), bytes.NewReader(payload), "application/json", int64(len(payload)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if resp.StatusCode == 409 {
			return model.ErrAlreadyExists
		}
		return graphHTTPError(resp)
	}
	_ = item
	return nil
}

// Copy starts a Graph copy job, polling its monitor URL for up to 45 seconds
// until completion or failure; existing destinations report ErrAlreadyExists.
func (o *OneDrive) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return model.ErrNotSupported
	}
	if _, err := o.getItem(ctx, src); err != nil {
		return err
	}
	if _, err := o.getItem(ctx, dst); err == nil {
		return model.ErrAlreadyExists
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	parent, err := o.getItem(ctx, model.ParentPath(dst))
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"name":            model.BaseName(dst),
		"parentReference": map[string]any{"id": parent.ID},
	})
	resp, err := o.do(ctx, http.MethodPost, graphItemURL(src)+"/copy", bytes.NewReader(payload), "application/json", int64(len(payload)))
	if err != nil {
		return err
	}
	if resp.StatusCode == 409 {
		_ = resp.Body.Close()
		return model.ErrAlreadyExists
	}
	if resp.StatusCode != 202 && resp.StatusCode != 200 {
		err := graphHTTPError(resp)
		_ = resp.Body.Close()
		return err
	}
	monitor := resp.Header.Get("Location")
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if monitor == "" || resp.StatusCode == 200 {
		return nil
	}
	// Poll the async copy monitor URL until completion.
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		mresp, err := o.do(ctx, http.MethodGet, monitor, nil, "", -1)
		if err != nil {
			return err
		}
		status := mresp.StatusCode
		if status >= 300 && status < 400 {
			loc := mresp.Header.Get("Location")
			_ = mresp.Body.Close()
			if loc != "" {
				// Graph returns a redirect to the completed resource; treat as success.
				return nil
			}
		}
		var body struct {
			Status    string `json:"status"`
			Message   string `json:"message"`
			ErrorCode string `json:"errorCode"`
		}
		_ = json.NewDecoder(io.LimitReader(mresp.Body, 1<<20)).Decode(&body)
		_ = mresp.Body.Close()
		if status == 200 || status == 303 || strings.EqualFold(body.Status, "completed") {
			return nil
		}
		if strings.EqualFold(body.Status, "failed") || strings.EqualFold(body.Status, "cancelled") {
			return fmt.Errorf("onedrive copy failed: %s %s", body.ErrorCode, body.Message)
		}
	}
	return fmt.Errorf("%w: onedrive copy is still running in the background", model.ErrUnavailable)
}

// Quota reads Graph drive quota usage and reports -1 total when no positive
// limit is exposed.
func (o *OneDrive) Quota(ctx context.Context) (model.Quota, error) {
	resp, err := o.do(ctx, http.MethodGet, graphBase+"/me/drive?$select=quota", nil, "", -1)
	if err != nil {
		return model.Quota{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return model.Quota{}, graphHTTPError(resp)
	}
	var out struct {
		Quota struct {
			Used  int64 `json:"used"`
			Total int64 `json:"total"`
		} `json:"quota"`
	}
	if err := decodeJSON(resp, &out); err != nil {
		return model.Quota{}, err
	}
	total := out.Quota.Total
	if total == 0 {
		total = -1
	}
	return model.Quota{Used: out.Quota.Used, Total: total}, nil
}

// Search is not implemented for OneDrive and returns ErrNotSupported so callers
// use the VFS fallback walk.
func (o *OneDrive) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

// Thumbnail fetches the large generated JPEG thumbnail for remote (up to
// 8 MiB) via Graph; unavailable thumbnails return ErrNotFound.
func (o *OneDrive) Thumbnail(ctx context.Context, remote string) ([]byte, string, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return nil, "", model.ErrNotFound
	}
	segs := graphSegments(remote)
	u := graphBase + "/me/drive/root:/" + strings.Join(segs, "/") + ":/thumbnails/0/large/content"
	resp, err := o.do(ctx, http.MethodGet, u, nil, "", -1)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, "", model.ErrNotFound
	}
	if resp.StatusCode != 200 {
		return nil, "", graphHTTPError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "", err
	}
	return data, "image/jpeg", nil
}

// Close implements Provider; OneDrive providers hold no persistent resources.
func (o *OneDrive) Close() error { return nil }

var _ providers.Provider = (*OneDrive)(nil)
var _ providers.ThumbnailProvider = (*OneDrive)(nil)
var _ providers.ChecksumProvider = (*OneDrive)(nil)
var _ providers.ResumableUploader = (*OneDrive)(nil)
