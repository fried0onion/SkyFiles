package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const onedriveMaxUpload = 250 << 20

var graphBase = "https://graph.microsoft.com/v1.0"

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
	body := readBody(resp)
	msg := body
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	switch resp.StatusCode {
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
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: onedrive: %s", model.ErrUnavailable, msg)
	}
	return fmt.Errorf("onedrive: HTTP %d: %s", resp.StatusCode, msg)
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
	rawURL := graphItemURL(remote)
	if model.NormalizePath(remote) == "/" {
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

func (o *OneDrive) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return err
	}
	if size > onedriveMaxUpload {
		return fmt.Errorf("%w: OneDrive simple uploads are limited to 250 MB in this build", model.ErrNotSupported)
	}
	existing, err := o.getItem(ctx, remote)
	if err == nil {
		if existing.isDir() {
			return model.ErrAlreadyExists
		}
		if !overwrite {
			return model.ErrAlreadyExists
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	// Buffer so the upload can be retried after an expired access token.
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	size = int64(len(data))
	contentURL := graphContentURL(remote)
	mimeType := guessMime(model.BaseName(remote), "")
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := o.do(ctx, http.MethodPut, contentURL, bytes.NewReader(data), mimeType, size)
		if err != nil {
			lastErr = err
			if errors.Is(err, model.ErrAuth) {
				continue
			}
			return err
		}
		if resp.StatusCode != 200 && resp.StatusCode != 201 {
			lastErr = graphHTTPError(resp)
			_ = resp.Body.Close()
			if errors.Is(lastErr, model.ErrAuth) {
				continue
			}
			return lastErr
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("%w: onedrive upload failed", model.ErrAuth)
}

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

func (o *OneDrive) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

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

func (o *OneDrive) Close() error { return nil }

var _ providers.Provider = (*OneDrive)(nil)
var _ providers.ThumbnailProvider = (*OneDrive)(nil)
