package cloud

import (
	"bytes"
	"context"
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
	ts     *tokenSource
	hc     *http.Client
	mu     sync.Mutex
	cache  map[string]googleFile
	pathID map[string]string
}

type googleFile struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	MimeType      string   `json:"mimeType"`
	Size          string   `json:"size"`
	ModifiedTime  string   `json:"modifiedTime"`
	CreatedTime   string   `json:"createdTime"`
	MD5Checksum   string   `json:"md5Checksum"`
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
	return &GoogleDrive{ts: newTokenSource(cfg, secrets["refresh_token"], hc), hc: hc, cache: map[string]googleFile{}, pathID: map[string]string{}}, nil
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

func (g *GoogleDrive) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return err
	}
	parentID, name, err := g.parentForNew(ctx, remote)
	if err != nil {
		return err
	}
	existing, findErr := g.resolve(ctx, remote)
	exists := findErr == nil
	if exists {
		if existing.isDir() {
			return model.ErrAlreadyExists
		}
		if !overwrite {
			return model.ErrAlreadyExists
		}
	} else if !errors.Is(findErr, model.ErrNotFound) {
		return findErr
	}

	// A retryable in-memory copy is only used when the body isn't seekable.
	var body io.Reader = r
	var buf []byte
	seeker, seekable := r.(io.Seeker)
	if !seekable {
		data, readErr := io.ReadAll(r)
		if readErr != nil {
			return readErr
		}
		buf = data
		body = bytes.NewReader(buf)
		size = int64(len(buf))
		seeker = bytes.NewReader(buf)
	}
	mimeType := guessMime(name, "")
	var fileID string
	if exists {
		fileID = existing.ID
	} else {
		meta, _ := json.Marshal(map[string]any{"name": name, "parents": []string{parentID}})
		resp, err := g.do(ctx, http.MethodPost, googleAPIBase+"/files?fields=id&supportsAllDrives=true", bytes.NewReader(meta), "application/json", int64(len(meta)))
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 && resp.StatusCode != 201 {
			err := googleHTTPError(resp)
			_ = resp.Body.Close()
			return err
		}
		var created struct {
			ID string `json:"id"`
		}
		err = decodeJSON(resp, &created)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		fileID = created.ID
	}
	uploadURL := googleUploadBase + "/files/" + url.PathEscape(fileID) + "?uploadType=media&supportsAllDrives=true"
	resp, err := g.do(ctx, http.MethodPatch, uploadURL, body, mimeType, size)
	if err != nil {
		if !exists {
			_ = g.Delete(ctx, remote)
		}
		return err
	}
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		err := googleHTTPError(resp)
		_ = resp.Body.Close()
		if !exists {
			g.invalidate()
			_ = g.deleteByID(context.Background(), fileID)
		}
		return err
	}
	_ = resp.Body.Close()
	if s, ok := body.(io.Seeker); ok {
		_, _ = s.Seek(0, io.SeekStart)
	}
	_ = seeker
	g.invalidate()
	return nil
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

func (g *GoogleDrive) Close() error { return nil }

var _ providers.Provider = (*GoogleDrive)(nil)
var _ providers.ThumbnailProvider = (*GoogleDrive)(nil)
var _ = oauth.Config{}
