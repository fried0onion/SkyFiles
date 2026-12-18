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
	"strconv"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

const dropboxMaxUpload = 150 << 20

var (
	dropboxAPIBase     = "https://api.dropboxapi.com/2"
	dropboxContentBase = "https://content.dropboxapi.com/2"
	dropboxTokenURL    = "https://api.dropboxapi.com/oauth2/token"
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

func (d *Dropbox) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrInvalidPath
	}
	if err := model.ValidateName(model.BaseName(remote)); err != nil {
		return err
	}
	if size < 0 || size > dropboxMaxUpload {
		return fmt.Errorf("%w: Dropbox simple uploads are limited to 150 MB in this build", model.ErrNotSupported)
	}
	if !overwrite {
		if _, err := d.Stat(ctx, remote); err == nil {
			return model.ErrAlreadyExists
		} else if !errors.Is(err, model.ErrNotFound) {
			return err
		}
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	size = int64(len(data))
	mode := "overwrite"
	if !overwrite {
		mode = "add"
	}
	arg, _ := json.Marshal(map[string]any{
		"path":            dropboxAPIPath(remote),
		"mode":            mode,
		"autorename":      false,
		"mute":            false,
		"strict_conflict": !overwrite,
	})
	mimeType := guessMime(model.BaseName(remote), "")
	for attempt := 0; attempt < 2; attempt++ {
		var body io.Reader = bytes.NewReader(data)
		resp, err := d.content(ctx, "/files/upload", string(arg), body, size, map[string]string{"Content-Type": mimeType}, io.Discard)
		if err != nil {
			if errors.Is(err, model.ErrAuth) && attempt == 0 {
				continue
			}
			return err
		}
		_ = resp
		return nil
	}
	return fmt.Errorf("%w: dropbox upload authorization failed", model.ErrAuth)
}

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

func (d *Dropbox) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.ErrNotSupported
	}
	return d.rpc(ctx, "/files/delete_v2", map[string]any{"path": dropboxAPIPath(remote)}, nil)
}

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

func (d *Dropbox) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

func (d *Dropbox) Close() error { return nil }

var _ providers.Provider = (*Dropbox)(nil)
var _ = mime.TypeByExtension
var _ = strconv.Itoa
