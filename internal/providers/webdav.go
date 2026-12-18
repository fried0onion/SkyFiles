package providers

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

func init() {
	Register(Registration{
		Spec: model.ProviderSpec{
			ID:          "webdav",
			Name:        "WebDAV / Nextcloud",
			Description: "Connect any WebDAV server, including Nextcloud, ownCloud, and self-hosted storage. Files stay in sync through the standard WebDAV protocol.",
			Color:       "#0082C9",
			Glyph:       "server",
			Fields: []model.FieldSpec{
				{
					Key:         "url",
					Label:       "Server URL",
					Type:        "url",
					Required:    true,
					Placeholder: "https://cloud.example.com/remote.php/dav/files/me/",
					Help:        "Address of the WebDAV folder you want to expose. For Nextcloud this is usually your files URL ending in /remote.php/dav/files/<user>/.",
				},
				{
					Key:      "username",
					Label:    "Username",
					Type:     "text",
					Required: false,
					Help:     "Leave empty for anonymous servers or bearer-token access.",
				},
				{
					Key:      "password",
					Label:    "Password or app password",
					Type:     "secret",
					Required: false,
					Secret:   true,
					Help:     "Use an app password when two-factor authentication is enabled on your account.",
				},
			},
		},
		New: newWebDAVProvider,
	})
}

const webDAVPropfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:">
  <d:prop>
    <d:resourcetype/>
    <d:getlastmodified/>
    <d:getcontentlength/>
    <d:getcontenttype/>
    <d:getetag/>
  </d:prop>
</d:propfind>`

// WebDAVProvider exposes a WebDAV collection as a SkyFiles provider.
type WebDAVProvider struct {
	baseURL         *url.URL
	basePath        string // decoded base path, without trailing slash ("" for server root)
	baseEscapedPath string // escaped base path, without trailing slash
	username        string
	password        string
	token           string
	client          *http.Client
}

func newWebDAVProvider(account model.Account, secrets map[string]string) (Provider, error) {
	rawURL := strings.TrimSpace(account.Config["url"])
	if rawURL == "" {
		return nil, errors.New("WebDAV server URL is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid WebDAV URL: %w", err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("WebDAV URL must use http or https: %q", account.Config["url"])
	}
	if u.Host == "" {
		return nil, errors.New("WebDAV URL is missing a host")
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	// Credentials are supplied through dedicated fields, never embedded in URLs:
	// the base URL is also used to build the Destination header.
	u.User = nil

	password := ""
	if secrets != nil {
		password = secrets["password"]
	}
	if password == "" {
		password = account.Config["password"]
	}
	token := ""
	if secrets != nil {
		token = strings.TrimSpace(secrets["token"])
	}
	if token == "" {
		token = strings.TrimSpace(account.Config["token"])
	}

	baseEscaped := strings.TrimRight(u.EscapedPath(), "/")
	baseDecoded := strings.TrimRight(u.Path, "/")
	if baseDecoded == "/" {
		baseDecoded = ""
	}
	if baseEscaped == "/" {
		baseEscaped = ""
	}

	return &WebDAVProvider{
		baseURL:         u,
		basePath:        baseDecoded,
		baseEscapedPath: baseEscaped,
		username:        strings.TrimSpace(account.Config["username"]),
		password:        password,
		token:           token,
		client:          &http.Client{Timeout: 60 * time.Second, Transport: DebugWrapTransport(nil)},
	}, nil
}

var _ Provider = (*WebDAVProvider)(nil)

func (p *WebDAVProvider) httpClient() *http.Client {
	if p.client != nil {
		return DebugHTTPClient(p.client)
	}
	return DebugHTTPClient(http.DefaultClient)
}

func escapeWebDAVPath(remote string) string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(remote, "/"), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/" + strings.Join(parts, "/")
}

func (p *WebDAVProvider) escapedPath(remote string) string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		if p.baseEscapedPath == "" {
			return "/"
		}
		// Keep a configured trailing slash on the collection root; several
		// WebDAV servers redirect collection URIs that omit it.
		if p.baseURL != nil && strings.HasSuffix(p.baseURL.EscapedPath(), "/") {
			return p.baseEscapedPath + "/"
		}
		return p.baseEscapedPath
	}
	escaped := escapeWebDAVPath(remote)
	if p.baseEscapedPath == "" {
		return escaped
	}
	return p.baseEscapedPath + escaped
}

func (p *WebDAVProvider) buildURL(remote, query string) url.URL {
	escaped := p.escapedPath(remote)
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		decoded = escaped
	}
	u := *p.baseURL
	u.Path = decoded
	u.RawPath = escaped
	u.RawQuery = query
	u.Fragment = ""
	u.ForceQuery = false
	u.User = nil
	return u
}

func (p *WebDAVProvider) newRequest(ctx context.Context, method, remote, query string, body io.Reader, contentLength int64, headers map[string]string) (*http.Request, error) {
	u := p.buildURL(remote, query)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p.username != "" {
		req.SetBasicAuth(p.username, p.password)
	} else if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	return req, nil
}

func (p *WebDAVProvider) do(ctx context.Context, op, method, remote, query string, body io.Reader, contentLength int64, headers map[string]string) (*http.Response, error) {
	req, err := p.newRequest(ctx, method, remote, query, body, contentLength, headers)
	if err != nil {
		return nil, fmt.Errorf("WebDAV %s: %w", op, err)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: WebDAV %s: %v", model.ErrUnavailable, op, err)
	}
	return resp, nil
}

func webDAVDrainClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()
}

func webDAVStatusError(op string, resp *http.Response) error {
	detail := ""
	if resp.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		detail = strings.Join(strings.Fields(string(raw)), " ")
		if len(detail) > 200 {
			detail = detail[:200]
		}
	}
	var sentinel error
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		sentinel = model.ErrAuth
	case http.StatusForbidden:
		sentinel = model.ErrPermission
	case http.StatusNotFound:
		sentinel = model.ErrNotFound
	case http.StatusConflict:
		sentinel = model.ErrNotFound
	case http.StatusPreconditionFailed:
		sentinel = model.ErrAlreadyExists
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		sentinel = model.ErrNotSupported
	case http.StatusLocked:
		sentinel = model.ErrLocked
	case http.StatusInsufficientStorage:
		sentinel = model.ErrInsufficientStorage
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		sentinel = model.ErrUnavailable
	}
	statusText := resp.Status
	if statusText == "" {
		statusText = strconv.Itoa(resp.StatusCode)
	}
	if sentinel != nil {
		if detail != "" {
			return fmt.Errorf("%w: WebDAV %s: %s: %s", sentinel, op, statusText, detail)
		}
		return fmt.Errorf("%w: WebDAV %s: %s", sentinel, op, statusText)
	}
	if detail != "" {
		return fmt.Errorf("WebDAV %s: %s: %s", op, statusText, detail)
	}
	return fmt.Errorf("WebDAV %s: %s", op, statusText)
}

// ----------------------------------------------------------------- XML types

type davMultistatus struct {
	Responses []davResponse `xml:"response"`
}

type davResponse struct {
	Href      string        `xml:"href"`
	Status    string        `xml:"status"`
	Propstats []davPropstat `xml:"propstat"`
}

type davPropstat struct {
	Status string  `xml:"status"`
	Prop   davProp `xml:"prop"`
}

type davEmpty struct{}

type davResourceType struct {
	Collection []davEmpty `xml:"collection"`
}

type davProp struct {
	GetLastModified  string          `xml:"getlastmodified"`
	GetContentLength string          `xml:"getcontentlength"`
	GetContentType   string          `xml:"getcontenttype"`
	GetETag          string          `xml:"getetag"`
	ResourceType     davResourceType `xml:"resourcetype"`
}

func pickDAVProp(r davResponse) davProp {
	for _, ps := range r.Propstats {
		status := strings.TrimSpace(ps.Status)
		if status == "" || strings.Contains(status, " 200 ") || strings.HasSuffix(status, " 200") {
			return ps.Prop
		}
	}
	if len(r.Propstats) > 0 {
		return r.Propstats[0].Prop
	}
	return davProp{}
}

func parseDAVTime(value string) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if t, err := http.ParseTime(value); err == nil {
		u := t.UTC()
		return &u
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000Z",
		"Mon, 02 Jan 2006 15:04:05 GMT",
	} {
		if t, err := time.Parse(layout, value); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

func (p *WebDAVProvider) hrefToRemote(href string) (string, error) {
	raw := strings.TrimSpace(href)
	if raw == "" {
		return "", errors.New("empty WebDAV href")
	}
	ref, err := url.Parse(raw)
	if err != nil {
		ref = &url.URL{Path: raw}
	}
	var decoded string
	switch {
	case ref.IsAbs() || strings.HasPrefix(raw, "//"):
		decoded = ref.Path
	case strings.HasPrefix(raw, "/"):
		decoded = ref.Path
	default:
		// A path relative to the configured collection.
		base := strings.TrimRight(p.basePath, "/")
		decoded = base + "/" + ref.Path
	}
	if decoded == "" {
		decoded = "/"
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	if p.basePath != "" {
		if decoded == p.basePath || decoded == p.basePath+"/" {
			return "/", nil
		}
		if strings.HasPrefix(decoded, p.basePath+"/") {
			return model.NormalizePath(strings.TrimPrefix(decoded, p.basePath)), nil
		}
	}
	return model.NormalizePath(decoded), nil
}

func (p *WebDAVProvider) davEntry(r davResponse) (model.RemoteFile, error) {
	if len(r.Propstats) == 0 {
		status := strings.TrimSpace(r.Status)
		if strings.Contains(status, " 404 ") || strings.HasSuffix(status, " 404") {
			return model.RemoteFile{}, fmt.Errorf("%w: WebDAV %s", model.ErrNotFound, r.Href)
		}
	}
	remotePath, err := p.hrefToRemote(r.Href)
	if err != nil {
		return model.RemoteFile{}, err
	}
	prop := pickDAVProp(r)
	isDir := len(prop.ResourceType.Collection) > 0
	name := model.BaseName(remotePath)

	size := int64(0)
	if !isDir {
		if raw := strings.TrimSpace(prop.GetContentLength); raw != "" {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
				size = parsed
			}
		}
	}
	mimeType := ""
	if !isDir {
		mimeType = strings.TrimSpace(prop.GetContentType)
		if mimeType == "" {
			mimeType = mime.TypeByExtension(strings.ToLower(path.Ext(name)))
		}
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
	}
	f := model.RemoteFile{
		Name:       name,
		Path:       remotePath,
		IsDir:      isDir,
		Size:       size,
		ModifiedAt: parseDAVTime(prop.GetLastModified),
		MimeType:   mimeType,
		ETag:       strings.TrimSpace(prop.GetETag),
	}
	f.Kind = model.KindFor(name, mimeType, isDir)
	return f, nil
}

func (p *WebDAVProvider) propfind(ctx context.Context, remote, depth string) (*davMultistatus, error) {
	headers := map[string]string{
		"Content-Type": "application/xml; charset=utf-8",
		"Depth":        depth,
	}
	resp, err := p.do(ctx, "PROPFIND", "PROPFIND", remote, "", strings.NewReader(webDAVPropfindBody), int64(len(webDAVPropfindBody)), headers)
	if err != nil {
		return nil, err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, webDAVStatusError("PROPFIND", resp)
	}
	var ms davMultistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("WebDAV PROPFIND %s: decode response: %w", remote, err)
	}
	return &ms, nil
}

// ------------------------------------------------------------------ Provider

// Test verifies connectivity and credentials with a depth-0 PROPFIND on the
// collection root, returning the configured username or server host.
func (p *WebDAVProvider) Test(ctx context.Context) (string, error) {
	if _, err := p.propfind(ctx, "/", "0"); err != nil {
		return "", err
	}
	if p.username != "" {
		return p.username, nil
	}
	return p.baseURL.Host, nil
}

// List returns direct children using a depth-1 PROPFIND, excluding the
// collection response itself.
func (p *WebDAVProvider) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	ms, err := p.propfind(ctx, remote, "1")
	if err != nil {
		return nil, err
	}
	out := make([]model.RemoteFile, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		f, err := p.davEntry(r)
		if err != nil {
			return nil, err
		}
		// Depth 1 includes the collection itself; do not expose it as a child.
		if f.Path == remote {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// Stat performs a depth-0 PROPFIND for remote, preferring the response whose
// path matches remote and falling back to the first usable entry.
func (p *WebDAVProvider) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	ms, err := p.propfind(ctx, remote, "0")
	if err != nil {
		return model.RemoteFile{}, err
	}
	if len(ms.Responses) == 0 {
		return model.RemoteFile{}, fmt.Errorf("%w: WebDAV stat %s: empty response", model.ErrNotFound, remote)
	}
	var fallback *model.RemoteFile
	for _, r := range ms.Responses {
		f, err := p.davEntry(r)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				continue
			}
			return model.RemoteFile{}, err
		}
		if f.Path == remote {
			return f, nil
		}
		if fallback == nil {
			copied := f
			fallback = &copied
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return model.RemoteFile{}, fmt.Errorf("%w: WebDAV stat %s", model.ErrNotFound, remote)
}

// ReadRange fetches up to length bytes at offset with an HTTP Range request,
// draining and slicing full responses from servers that ignore Range and
// returning an empty slice at EOF/unsatisfiable ranges.
func (p *WebDAVProvider) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("%w: invalid read range", model.ErrInvalidPath)
	}
	remote = model.NormalizePath(remote)
	if length == 0 {
		return []byte{}, nil
	}
	end := offset + length - 1
	if end < offset {
		end = int64(^uint64(0) >> 1)
	}
	headers := map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", offset, end)}
	resp, err := p.do(ctx, "GET", http.MethodGet, remote, "", nil, 0, headers)
	if err != nil {
		return nil, err
	}
	defer webDAVDrainClose(resp)

	switch resp.StatusCode {
	case http.StatusPartialContent:
		data, err := io.ReadAll(io.LimitReader(resp.Body, length))
		if err != nil {
			return nil, fmt.Errorf("WebDAV read %s: %w", remote, err)
		}
		return data, nil
	case http.StatusOK:
		// Some servers ignore Range and return the whole entity.
		if offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
				if errors.Is(err, io.EOF) {
					return []byte{}, nil
				}
				return nil, fmt.Errorf("WebDAV read %s: %w", remote, err)
			}
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, length))
		if err != nil {
			return nil, fmt.Errorf("WebDAV read %s: %w", remote, err)
		}
		return data, nil
	case http.StatusRequestedRangeNotSatisfiable:
		return []byte{}, nil
	default:
		return nil, webDAVStatusError("GET", resp)
	}
}

func (p *WebDAVProvider) objectExists(ctx context.Context, remote string) (bool, error) {
	resp, err := p.do(ctx, "HEAD", http.MethodHead, remote, "", nil, 0, nil)
	if err != nil {
		return false, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		webDAVDrainClose(resp)
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		webDAVDrainClose(resp)
		return false, nil
	}
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		webDAVDrainClose(resp)
		_, statErr := p.Stat(ctx, remote)
		if statErr == nil {
			return true, nil
		}
		if errors.Is(statErr, model.ErrNotFound) {
			return false, nil
		}
		return false, statErr
	}
	err = webDAVStatusError("HEAD", resp)
	_ = resp.Body.Close()
	return false, err
}

// Upload PUTs r to remote. Without overwrite it checks existence first and
// also sends If-None-Match: * as a best-effort guard. Unknown sizes are
// buffered to determine Content-Length; zero sizes send an empty body.
func (p *WebDAVProvider) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: cannot upload to WebDAV root", model.ErrInvalidPath)
	}
	if !overwrite {
		exists, err := p.objectExists(ctx, remote)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w: WebDAV upload %s", model.ErrAlreadyExists, remote)
		}
	}

	body := r
	contentLength := size
	if size < 0 {
		if r == nil {
			return errors.New("WebDAV upload: nil reader")
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return fmt.Errorf("WebDAV upload %s: %w", remote, err)
		}
		body = bytes.NewReader(data)
		contentLength = int64(len(data))
	} else if size == 0 {
		body = http.NoBody
	} else if r == nil {
		return errors.New("WebDAV upload: nil reader")
	}

	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(model.BaseName(remote))))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	headers := map[string]string{"Content-Type": contentType}
	if !overwrite {
		// Best-effort guard for servers that support conditional PUT.
		headers["If-None-Match"] = "*"
	}
	resp, err := p.do(ctx, "PUT", http.MethodPut, remote, "", body, contentLength, headers)
	if err != nil {
		return err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return webDAVStatusError("PUT", resp)
}

// Mkdir creates a collection with MKCOL; the root and existing collection
// paths report ErrAlreadyExists.
func (p *WebDAVProvider) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: WebDAV root already exists", model.ErrAlreadyExists)
	}
	resp, err := p.do(ctx, "MKCOL", "MKCOL", remote, "", nil, 0, nil)
	if err != nil {
		return err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("%w: WebDAV MKCOL %s: already exists", model.ErrAlreadyExists, remote)
	}
	return webDAVStatusError("MKCOL", resp)
}

// Delete removes a file or collection with DELETE; the provider root cannot
// be deleted and reports ErrNotSupported.
func (p *WebDAVProvider) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: cannot delete WebDAV root", model.ErrNotSupported)
	}
	resp, err := p.do(ctx, "DELETE", http.MethodDelete, remote, "", nil, 0, nil)
	if err != nil {
		return err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return webDAVStatusError("DELETE", resp)
}

func (p *WebDAVProvider) absoluteURL(remote string) string {
	u := p.buildURL(remote, "")
	return u.String()
}

// Move issues a MOVE request to the destination URL with Overwrite: F so
// existing destinations are not replaced, and refuses to move the root.
func (p *WebDAVProvider) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return fmt.Errorf("%w: cannot move WebDAV root", model.ErrNotSupported)
	}
	headers := map[string]string{
		"Destination": p.absoluteURL(dst),
		"Overwrite":   "F",
	}
	resp, err := p.do(ctx, "MOVE", "MOVE", src, "", nil, 0, headers)
	if err != nil {
		return err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return webDAVStatusError("MOVE", resp)
}

// Copy issues a depth-infinity COPY request with Overwrite: F and refuses to
// copy the root.
func (p *WebDAVProvider) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return fmt.Errorf("%w: cannot copy WebDAV root", model.ErrNotSupported)
	}
	headers := map[string]string{
		"Destination": p.absoluteURL(dst),
		"Depth":       "infinity",
		"Overwrite":   "F",
	}
	resp, err := p.do(ctx, "COPY", "COPY", src, "", nil, 0, headers)
	if err != nil {
		return err
	}
	defer webDAVDrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return webDAVStatusError("COPY", resp)
}

// Quota returns an unknown quota (-1 used, 0 total) because WebDAV has no
// standard quota property.
func (p *WebDAVProvider) Quota(ctx context.Context) (model.Quota, error) {
	return model.Quota{Used: -1, Total: 0}, nil
}

// Search is not implemented for WebDAV and returns ErrNotSupported so callers
// use the VFS fallback walk.
func (p *WebDAVProvider) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

// Close implements Provider; WebDAV providers hold no persistent resources.
func (p *WebDAVProvider) Close() error { return nil }
