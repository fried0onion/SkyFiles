package providers

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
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
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

const (
	s3MaxListPages          = 100
	s3MaxUnknownUploadBytes = 64 << 20
	s3DeleteBatchSize       = 1000
)

func init() {
	Register(Registration{
		Spec: model.ProviderSpec{
			ID:          "s3",
			Name:        "S3 compatible storage",
			Description: "Connect Amazon S3, Cloudflare R2, MinIO, Backblaze B2, Wasabi, or any other S3-compatible object storage bucket.",
			Color:       "#F59E0B",
			Glyph:       "server",
			Fields: []model.FieldSpec{
				{
					Key:         "endpoint",
					Label:       "Endpoint URL",
					Type:        "url",
					Required:    false,
					Placeholder: "https://s3.us-east-1.amazonaws.com or http://localhost:9000",
					Help:        "Leave empty for AWS S3. For Cloudflare R2, MinIO, Backblaze B2 or Wasabi enter your provider's S3 endpoint. Custom endpoints use path-style requests.",
				},
				{
					Key:      "region",
					Label:    "Region",
					Type:     "text",
					Required: true,
					Default:  "us-east-1",
					Help:     "AWS region such as us-east-1, or auto for Cloudflare R2.",
				},
				{
					Key:      "bucket",
					Label:    "Bucket",
					Type:     "text",
					Required: true,
					Help:     "Name of the bucket SkyFiles should access.",
				},
				{
					Key:      "accessKey",
					Label:    "Access key ID",
					Type:     "text",
					Required: true,
					Secret:   true,
					Help:     "S3 access key ID.",
				},
				{
					Key:      "secretKey",
					Label:    "Secret access key",
					Type:     "secret",
					Required: true,
					Secret:   true,
					Help:     "S3 secret access key. It is encrypted in the SkyFiles credential vault.",
				},
				{
					Key:         "prefix",
					Label:       "Prefix (optional)",
					Type:        "text",
					Required:    false,
					Placeholder: "backups/skyfiles",
					Help:        "Limit SkyFiles to a folder inside the bucket by giving a key prefix.",
				},
			},
		},
		New: newS3Provider,
	})
}

// S3Provider exposes an S3-compatible bucket using path-style requests for
// custom endpoints and virtual-hosted-style requests for AWS S3.
type S3Provider struct {
	scheme      string
	host        string
	basePath    string // escaped path including the bucket for path-style requests
	region      string
	bucket      string
	prefix      string
	accessKey   string
	secretKey   string
	client      *http.Client
	now         func() time.Time
	virtualHost bool
	partSize    int64 // optional multipart part size override (0 = defaultPartSize)
}

func newS3Provider(account model.Account, secrets map[string]string) (Provider, error) {
	cfg := account.Config
	region := strings.TrimSpace(cfg["region"])
	if region == "" {
		region = "us-east-1"
	}
	bucket := strings.TrimSpace(cfg["bucket"])
	if bucket == "" {
		return nil, errors.New("S3 bucket is required")
	}
	accessKey := strings.TrimSpace(s3FieldValue(secrets, cfg, "accessKey"))
	secretKey := strings.TrimSpace(s3FieldValue(secrets, cfg, "secretKey"))
	if accessKey == "" {
		return nil, errors.New("S3 access key is required")
	}
	if secretKey == "" {
		return nil, errors.New("S3 secret key is required")
	}

	p := &S3Provider{
		region:    region,
		bucket:    bucket,
		prefix:    normalizeS3Prefix(cfg["prefix"]),
		accessKey: accessKey,
		secretKey: secretKey,
		client:    &http.Client{Timeout: 60 * time.Second, Transport: DebugWrapTransport(nil)},
		now:       time.Now,
	}

	endpointRaw := strings.TrimSpace(cfg["endpoint"])
	if endpointRaw != "" {
		if !strings.Contains(endpointRaw, "://") {
			endpointRaw = "https://" + endpointRaw
		}
		u, err := url.Parse(endpointRaw)
		if err != nil {
			return nil, fmt.Errorf("invalid S3 endpoint: %w", err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("S3 endpoint must use http or https: %q", cfg["endpoint"])
		}
		if u.Host == "" {
			return nil, errors.New("S3 endpoint is missing a host")
		}
		base := strings.TrimRight(u.Path, "/")
		basePath := ""
		if base != "" {
			basePath = awsURIEncode(base, false)
		}
		basePath += "/" + awsURIEncode(bucket, true)
		p.scheme = scheme
		p.host = u.Host
		p.basePath = basePath
		p.virtualHost = false
	} else {
		p.scheme = "https"
		p.host = bucket + ".s3." + region + ".amazonaws.com"
		p.basePath = ""
		p.virtualHost = true
	}
	return p, nil
}

var _ Provider = (*S3Provider)(nil)

func s3FieldValue(secrets, cfg map[string]string, key string) string {
	if secrets != nil {
		if v, ok := secrets[key]; ok && v != "" {
			return v
		}
	}
	if cfg != nil {
		return cfg[key]
	}
	return ""
}

func normalizeS3Prefix(raw string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	raw = strings.Trim(raw, "/")
	if raw == "" {
		return ""
	}
	clean := path.Clean("/" + raw)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "." {
		return ""
	}
	return clean
}

func (p *S3Provider) httpClient() *http.Client {
	if p.client != nil {
		return DebugHTTPClient(p.client)
	}
	return DebugHTTPClient(http.DefaultClient)
}

func (p *S3Provider) keyForRemote(remote string) string {
	remote = model.NormalizePath(remote)
	rel := strings.TrimPrefix(remote, "/")
	if p.prefix == "" {
		return rel
	}
	if rel == "" {
		return p.prefix
	}
	return p.prefix + "/" + rel
}

func (p *S3Provider) listPrefix(remote string) string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		if p.prefix == "" {
			return ""
		}
		return p.prefix + "/"
	}
	return p.keyForRemote(remote) + "/"
}

func (p *S3Provider) buildURL(key string, query map[string]string) *url.URL {
	var escapedPath string
	if key == "" {
		escapedPath = p.basePath
		if escapedPath == "" {
			escapedPath = "/"
		}
	} else {
		escapedKey := awsURIEncode(strings.TrimPrefix(key, "/"), false)
		if p.basePath == "" {
			escapedPath = "/" + escapedKey
		} else {
			escapedPath = p.basePath + "/" + escapedKey
		}
	}
	decoded, err := url.PathUnescape(escapedPath)
	if err != nil {
		decoded = escapedPath
	}
	return &url.URL{
		Scheme:   p.scheme,
		Host:     p.host,
		Path:     decoded,
		RawPath:  escapedPath,
		RawQuery: canonicalQueryString(query),
	}
}

func (p *S3Provider) newRequest(ctx context.Context, method, key string, query map[string]string, body io.Reader, contentLength int64, payloadHash string, extraHeaders map[string]string) (*http.Request, error) {
	u := p.buildURL(key, query)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if payloadHash == "" {
		payloadHash = s3EmptyPayloadSHA256
	}
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	now := time.Now().UTC()
	if p.now != nil {
		now = p.now().UTC()
	}
	if err := sigV4Sign(req, p.region, "s3", p.accessKey, p.secretKey, payloadHash, now); err != nil {
		return nil, err
	}
	return req, nil
}

func s3TransportError(op string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: S3 %s: %v", model.ErrUnavailable, op, err)
}

func (p *S3Provider) do(ctx context.Context, op, method, key string, query map[string]string, body []byte, extraHeaders map[string]string) (*http.Response, error) {
	var reader io.Reader
	contentLength := int64(0)
	payloadHash := s3EmptyPayloadSHA256
	if body != nil {
		reader = bytes.NewReader(body)
		contentLength = int64(len(body))
		payloadHash = sha256Hex(body)
	}
	req, err := p.newRequest(ctx, method, key, query, reader, contentLength, payloadHash, extraHeaders)
	if err != nil {
		return nil, fmt.Errorf("S3 %s: %w", op, err)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, s3TransportError(op, err)
	}
	return resp, nil
}

func (p *S3Provider) doStream(ctx context.Context, op, method, key string, body io.Reader, contentLength int64, extraHeaders map[string]string) (*http.Response, error) {
	const payloadHash = "UNSIGNED-PAYLOAD"
	if contentLength == 0 {
		body = http.NoBody
	}
	if body == nil && contentLength > 0 {
		return nil, errors.New("S3 upload: nil reader")
	}
	req, err := p.newRequest(ctx, method, key, nil, body, contentLength, payloadHash, extraHeaders)
	if err != nil {
		return nil, fmt.Errorf("S3 %s: %w", op, err)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, s3TransportError(op, err)
	}
	return resp, nil
}

func s3DrainClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()
}

// ------------------------------------------------------------------- errors

type s3ErrorDoc struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func s3SentinelFor(status int, code string) error {
	switch code {
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken", "InvalidToken",
		"AuthorizationHeaderMalformed", "MissingSecurityHeader", "Unauthorized":
		return model.ErrAuth
	case "AccessDenied", "AllAccessDisabled", "AccountProblem":
		return model.ErrPermission
	case "NoSuchKey", "NoSuchBucket", "NoSuchVersion", "NoSuchUpload", "NotFound":
		return model.ErrNotFound
	case "BucketAlreadyExists", "BucketAlreadyOwnedByYou":
		return model.ErrAlreadyExists
	case "PreconditionFailed", "ConditionalRequestConflict":
		return model.ErrConflict
	case "SlowDown", "ServiceUnavailable", "RequestTimeout", "InternalError":
		return model.ErrUnavailable
	case "Locked":
		return model.ErrLocked
	case "QuotaExceeded", "InsufficientStorage":
		return model.ErrInsufficientStorage
	case "NotImplemented":
		return model.ErrNotSupported
	}
	switch status {
	case http.StatusUnauthorized:
		return model.ErrAuth
	case http.StatusForbidden:
		return model.ErrPermission
	case http.StatusNotFound:
		return model.ErrNotFound
	case http.StatusMethodNotAllowed:
		return model.ErrNotSupported
	case http.StatusConflict, http.StatusPreconditionFailed:
		return model.ErrConflict
	case http.StatusLocked:
		return model.ErrLocked
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return model.ErrUnavailable
	case http.StatusInsufficientStorage:
		return model.ErrInsufficientStorage
	}
	return nil
}

func s3Error(op string, status int, code, msg string) error {
	code = strings.TrimSpace(code)
	msg = strings.TrimSpace(msg)
	sentinel := s3SentinelFor(status, code)
	desc := code
	if desc == "" {
		if status != 0 {
			desc = http.StatusText(status)
			if desc == "" {
				desc = "HTTP " + strconv.Itoa(status)
			}
		}
	}
	if msg != "" {
		if desc == "" {
			desc = msg
		} else {
			desc += ": " + msg
		}
	}
	if desc == "" {
		desc = "request failed"
	}
	if len(desc) > 512 {
		desc = desc[:512]
	}
	if sentinel != nil {
		return fmt.Errorf("%w: S3 %s: %s", sentinel, op, desc)
	}
	if status != 0 {
		return fmt.Errorf("S3 %s: HTTP %d: %s", op, status, desc)
	}
	return fmt.Errorf("S3 %s: %s", op, desc)
}

func s3StatusError(op string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var doc s3ErrorDoc
	_ = xml.Unmarshal(body, &doc)
	code := strings.TrimSpace(doc.Code)
	msg := strings.TrimSpace(doc.Message)
	if code == "" && len(body) > 0 {
		text := strings.Join(strings.Fields(string(body)), " ")
		if len(text) > 200 {
			text = text[:200]
		}
		if text != "" && !strings.HasPrefix(text, "<") {
			msg = text
		}
	}
	return s3Error(op, resp.StatusCode, code, msg)
}

// --------------------------------------------------------------------- XML

type s3ListBucketResult struct {
	IsTruncated           bool             `xml:"IsTruncated"`
	NextContinuationToken string           `xml:"NextContinuationToken"`
	EncodingType          string           `xml:"EncodingType"`
	Contents              []s3Object       `xml:"Contents"`
	CommonPrefixes        []s3CommonPrefix `xml:"CommonPrefixes"`
}

type s3Object struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

type s3CommonPrefix struct {
	Prefix string `xml:"Prefix"`
}

type s3DeleteRequest struct {
	XMLName xml.Name         `xml:"Delete"`
	Xmlns   string           `xml:"xmlns,attr,omitempty"`
	Quiet   bool             `xml:"Quiet"`
	Objects []s3DeleteObject `xml:"Object"`
}

type s3DeleteObject struct {
	Key string `xml:"Key"`
}

type s3DeleteResult struct {
	Errors []s3DeleteError `xml:"Error"`
}

type s3DeleteError struct {
	Key     string `xml:"Key"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func decodeS3XMLValue(s string) string {
	if s == "" {
		return s
	}
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

func parseS3Time(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), true
		}
	}
	if t, err := http.ParseTime(value); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func s3MimeForName(name, headerValue string) string {
	if ct := strings.TrimSpace(headerValue); ct != "" {
		return ct
	}
	if ct := mime.TypeByExtension(strings.ToLower(path.Ext(name))); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func (p *S3Provider) listPage(ctx context.Context, prefix, delimiter, token string, maxKeys int) (*s3ListBucketResult, error) {
	query := map[string]string{
		"list-type":     "2",
		"prefix":        prefix,
		"encoding-type": "url",
	}
	if delimiter != "" {
		query["delimiter"] = delimiter
	}
	if token != "" {
		query["continuation-token"] = token
	}
	if maxKeys > 0 {
		query["max-keys"] = strconv.Itoa(maxKeys)
	}
	resp, err := p.do(ctx, "list objects", http.MethodGet, "", query, nil, nil)
	if err != nil {
		return nil, err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s3StatusError("list objects", resp)
	}
	var result s3ListBucketResult
	if err := xml.NewDecoder(resp.Body).Decode(&result); err != nil {
		if errors.Is(err, io.EOF) {
			return &result, nil
		}
		return nil, fmt.Errorf("S3 list objects: decode response: %w", err)
	}
	for i := range result.Contents {
		result.Contents[i].Key = decodeS3XMLValue(result.Contents[i].Key)
	}
	for i := range result.CommonPrefixes {
		result.CommonPrefixes[i].Prefix = decodeS3XMLValue(result.CommonPrefixes[i].Prefix)
	}
	return &result, nil
}

func (p *S3Provider) listAllKeys(ctx context.Context, prefix string) ([]string, error) {
	keys := make([]string, 0)
	token := ""
	seenTokens := make(map[string]bool)
	for page := 0; page < s3MaxListPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := p.listPage(ctx, prefix, "", token, 0)
		if err != nil {
			return nil, err
		}
		for _, obj := range result.Contents {
			if obj.Key != "" {
				keys = append(keys, obj.Key)
			}
		}
		if !result.IsTruncated || result.NextContinuationToken == "" {
			break
		}
		if seenTokens[result.NextContinuationToken] {
			break
		}
		seenTokens[result.NextContinuationToken] = true
		token = result.NextContinuationToken
	}
	return keys, nil
}

// ------------------------------------------------------------------ Provider

// Test checks bucket access with HeadBucket, falling back to a one-key
// ListObjectsV2 probe for S3-compatible services that reject HEAD, and returns
// the bucket name.
func (p *S3Provider) Test(ctx context.Context) (string, error) {
	resp, err := p.do(ctx, "test", http.MethodHead, "", nil, nil, nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		s3DrainClose(resp)
		return p.bucket, nil
	}
	// Some S3-compatible services reject HeadBucket or omit a body on HEAD
	// errors. Fall back to a tiny ListObjectsV2 call, which also returns the
	// full XML error code so invalid credentials can be distinguished from
	// access-denied responses.
	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		// Fall through to the ListObjectsV2 probe below.
		s3DrainClose(resp)
		resp2, err := p.do(ctx, "test", http.MethodGet, "", map[string]string{
			"list-type":     "2",
			"max-keys":      "1",
			"encoding-type": "url",
		}, nil, nil)
		if err != nil {
			return "", err
		}
		defer s3DrainClose(resp2)
		if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp2.Body, 1<<20))
			return p.bucket, nil
		}
		return "", s3StatusError("test", resp2)
	}
	err = s3StatusError("test", resp)
	_ = resp.Body.Close()
	return "", err
}

// List returns direct children of remote using a delimited ListObjectsV2 scan
// across pages. Common prefixes and directory-marker objects are merged into
// folder entries, results are sorted, and repeated continuation tokens stop
// pagination.
func (p *S3Provider) List(ctx context.Context, remote string) ([]model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	prefix := p.listPrefix(remote)
	out := make([]model.RemoteFile, 0)
	index := make(map[string]int)
	add := func(f model.RemoteFile) {
		if idx, ok := index[f.Path]; ok {
			if f.IsDir && !out[idx].IsDir {
				out[idx] = f
			}
			return
		}
		index[f.Path] = len(out)
		out = append(out, f)
	}

	token := ""
	seenTokens := make(map[string]bool)
	for page := 0; page < s3MaxListPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := p.listPage(ctx, prefix, "/", token, 0)
		if err != nil {
			return nil, err
		}
		for _, cp := range result.CommonPrefixes {
			full := cp.Prefix
			if full == "" {
				continue
			}
			if prefix != "" && !strings.HasPrefix(full, prefix) {
				continue
			}
			rel := strings.TrimPrefix(full, prefix)
			rel = strings.TrimSuffix(rel, "/")
			if rel == "" {
				continue
			}
			name := path.Base(rel)
			if name == "" || name == "." || name == "/" {
				continue
			}
			remotePath := model.JoinRemote(remote, name)
			add(model.RemoteFile{
				Name:  name,
				Path:  remotePath,
				IsDir: true,
				Kind:  model.KindFor(name, "", true),
			})
		}
		for _, obj := range result.Contents {
			key := obj.Key
			if key == "" {
				continue
			}
			if prefix != "" && !strings.HasPrefix(key, prefix) {
				continue
			}
			if prefix != "" && key == prefix {
				// Zero-byte marker for the listed directory itself.
				continue
			}
			rel := strings.TrimPrefix(key, prefix)
			if rel == "" {
				continue
			}
			if strings.HasSuffix(rel, "/") {
				dirRel := strings.TrimSuffix(rel, "/")
				if dirRel == "" {
					continue
				}
				name := path.Base(dirRel)
				if name == "" || name == "." || name == "/" {
					continue
				}
				remotePath := model.JoinRemote(remote, name)
				add(model.RemoteFile{
					Name:  name,
					Path:  remotePath,
					IsDir: true,
					Kind:  model.KindFor(name, "", true),
				})
				continue
			}
			name := rel
			if strings.Contains(rel, "/") {
				name = path.Base(rel)
			}
			remotePath := model.JoinRemote(remote, name)
			var modified *time.Time
			if t, ok := parseS3Time(obj.LastModified); ok {
				modified = &t
			}
			mimeType := s3MimeForName(name, "")
			add(model.RemoteFile{
				Name:       name,
				Path:       remotePath,
				IsDir:      false,
				Size:       obj.Size,
				ModifiedAt: modified,
				MimeType:   mimeType,
				ETag:       strings.TrimSpace(obj.ETag),
				Kind:       model.KindFor(name, mimeType, false),
			})
		}
		if !result.IsTruncated || result.NextContinuationToken == "" {
			break
		}
		if seenTokens[result.NextContinuationToken] {
			break
		}
		seenTokens[result.NextContinuationToken] = true
		token = result.NextContinuationToken
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Path < out[j].Path
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func s3FileFromHead(remote string, resp *http.Response) model.RemoteFile {
	name := model.BaseName(remote)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "application/x-directory" {
		return model.RemoteFile{
			Name:  name,
			Path:  remote,
			IsDir: true,
			Kind:  model.KindFor(name, "", true),
		}
	}
	size := resp.ContentLength
	if size < 0 {
		if raw := strings.TrimSpace(resp.Header.Get("Content-Length")); raw != "" {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
				size = parsed
			}
		}
	}
	if size < 0 {
		size = 0
	}
	var modified *time.Time
	if raw := resp.Header.Get("Last-Modified"); raw != "" {
		if t, err := http.ParseTime(raw); err == nil {
			u := t.UTC()
			modified = &u
		}
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	contentType = s3MimeForName(name, contentType)
	return model.RemoteFile{
		Name:       name,
		Path:       remote,
		IsDir:      false,
		Size:       size,
		ModifiedAt: modified,
		MimeType:   contentType,
		ETag:       etag,
		Kind:       model.KindFor(name, contentType, false),
	}
}

// Stat returns metadata for an object via HEAD, or synthesizes a directory
// entry for a key prefix. The provider root always exists; missing paths
// return ErrNotFound.
func (p *S3Provider) Stat(ctx context.Context, remote string) (model.RemoteFile, error) {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return model.RemoteFile{Name: "", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	key := p.keyForRemote(remote)
	resp, err := p.do(ctx, "stat object", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return model.RemoteFile{}, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		f := s3FileFromHead(remote, resp)
		s3DrainClose(resp)
		return f, nil
	}
	if resp.StatusCode != http.StatusNotFound {
		err = s3StatusError("stat object", resp)
		_ = resp.Body.Close()
		return model.RemoteFile{}, err
	}
	s3DrainClose(resp)

	result, err := p.listPage(ctx, key+"/", "", "", 1)
	if err != nil {
		return model.RemoteFile{}, err
	}
	if len(result.Contents) > 0 || len(result.CommonPrefixes) > 0 {
		name := model.BaseName(remote)
		return model.RemoteFile{
			Name:  name,
			Path:  remote,
			IsDir: true,
			Kind:  model.KindFor(name, "", true),
		}, nil
	}
	return model.RemoteFile{}, fmt.Errorf("%w: S3 object or prefix %s", model.ErrNotFound, remote)
}

// ReadRange reads up to length bytes at offset after stat-ing the object to
// clamp the range. It handles both Partial Content responses and servers that
// ignore Range and return the full object.
func (p *S3Provider) ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("%w: invalid read range", model.ErrInvalidPath)
	}
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return nil, fmt.Errorf("%w: %s is a directory", model.ErrNotFile, remote)
	}
	st, err := p.Stat(ctx, remote)
	if err != nil {
		return nil, err
	}
	if st.IsDir {
		return nil, fmt.Errorf("%w: %s is a directory", model.ErrNotFile, remote)
	}
	if length == 0 || offset >= st.Size {
		return []byte{}, nil
	}
	if length > st.Size-offset {
		length = st.Size - offset
	}
	end := offset + length - 1
	key := p.keyForRemote(remote)
	headers := map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", offset, end)}
	resp, err := p.do(ctx, "read object", http.MethodGet, key, nil, nil, headers)
	if err != nil {
		return nil, err
	}
	defer s3DrainClose(resp)

	switch resp.StatusCode {
	case http.StatusPartialContent:
		data, err := io.ReadAll(io.LimitReader(resp.Body, length))
		if err != nil {
			return nil, fmt.Errorf("S3 read %s: %w", remote, err)
		}
		return data, nil
	case http.StatusOK:
		if offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
				if errors.Is(err, io.EOF) {
					return []byte{}, nil
				}
				return nil, fmt.Errorf("S3 read %s: %w", remote, err)
			}
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, length))
		if err != nil {
			return nil, fmt.Errorf("S3 read %s: %w", remote, err)
		}
		return data, nil
	case http.StatusRequestedRangeNotSatisfiable:
		return []byte{}, nil
	default:
		return nil, s3StatusError("read object", resp)
	}
}

func (p *S3Provider) headObjectExists(ctx context.Context, key string) (bool, error) {
	resp, err := p.do(ctx, "check object", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return false, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		s3DrainClose(resp)
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		s3DrainClose(resp)
		return false, nil
	}
	err = s3StatusError("check object", resp)
	_ = resp.Body.Close()
	return false, err
}

// Upload writes an object to remote. Without overwrite it first checks for an
// existing object and returns ErrAlreadyExists. Known sizes stream directly;
// unknown sizes are buffered up to s3MaxUnknownUploadBytes and rejected with
// ErrNotSupported beyond that bound.
func (p *S3Provider) Upload(ctx context.Context, remote string, r io.Reader, size int64, overwrite bool) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: cannot upload to S3 root", model.ErrInvalidPath)
	}
	key := p.keyForRemote(remote)
	if !overwrite {
		exists, err := p.headObjectExists(ctx, key)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w: S3 object %s", model.ErrAlreadyExists, remote)
		}
	}
	headers := map[string]string{"Content-Type": s3MimeForName(model.BaseName(remote), "")}

	if size < 0 {
		if r == nil {
			return errors.New("S3 upload: nil reader")
		}
		data, err := io.ReadAll(io.LimitReader(r, s3MaxUnknownUploadBytes+1))
		if err != nil {
			return fmt.Errorf("S3 upload %s: %w", remote, err)
		}
		if len(data) > s3MaxUnknownUploadBytes {
			return fmt.Errorf("%w: S3 upload %s exceeds %d bytes with unknown size", model.ErrNotSupported, remote, s3MaxUnknownUploadBytes)
		}
		resp, err := p.do(ctx, "put object", http.MethodPut, key, nil, data, headers)
		if err != nil {
			return err
		}
		defer s3DrainClose(resp)
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		return s3StatusError("put object", resp)
	}
	if size == 0 {
		resp, err := p.do(ctx, "put object", http.MethodPut, key, nil, []byte{}, headers)
		if err != nil {
			return err
		}
		defer s3DrainClose(resp)
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		return s3StatusError("put object", resp)
	}
	if r == nil {
		return errors.New("S3 upload: nil reader")
	}
	resp, err := p.doStream(ctx, "put object", http.MethodPut, key, r, size, headers)
	if err != nil {
		return err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return s3StatusError("put object", resp)
}

// Mkdir creates a zero-byte directory marker at key+"/" with the
// application/x-directory content type, returning ErrAlreadyExists if the
// prefix already exists.
func (p *S3Provider) Mkdir(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: S3 root already exists", model.ErrAlreadyExists)
	}
	if _, err := p.Stat(ctx, remote); err == nil {
		return fmt.Errorf("%w: S3 prefix %s", model.ErrAlreadyExists, remote)
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	key := p.keyForRemote(remote) + "/"
	headers := map[string]string{"Content-Type": "application/x-directory"}
	resp, err := p.do(ctx, "create directory", http.MethodPut, key, nil, []byte{}, headers)
	if err != nil {
		return err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return s3StatusError("create directory", resp)
}

func (p *S3Provider) deleteObject(ctx context.Context, key string) error {
	resp, err := p.do(ctx, "delete object", http.MethodDelete, key, nil, nil, nil)
	if err != nil {
		return err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return s3StatusError("delete object", resp)
}

func (p *S3Provider) deleteKeys(ctx context.Context, keys []string) error {
	for i := 0; i < len(keys); i += s3DeleteBatchSize {
		end := i + s3DeleteBatchSize
		if end > len(keys) {
			end = len(keys)
		}
		if err := p.deleteObjectsBatch(ctx, keys[i:end]); err != nil {
			return err
		}
	}
	return nil
}

func (p *S3Provider) deleteObjectsBatch(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	doc := s3DeleteRequest{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Quiet: false,
	}
	for _, key := range keys {
		doc.Objects = append(doc.Objects, s3DeleteObject{Key: key})
	}
	body, err := xml.Marshal(doc)
	if err != nil {
		return fmt.Errorf("S3 delete objects: encode request: %w", err)
	}
	body = append([]byte(xml.Header), body...)
	sum := md5.Sum(body)
	headers := map[string]string{
		"Content-Type": "application/xml",
		"Content-MD5":  base64.StdEncoding.EncodeToString(sum[:]),
	}
	resp, err := p.do(ctx, "delete objects", http.MethodPost, "", map[string]string{"delete": ""}, body, headers)
	if err != nil {
		return err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3StatusError("delete objects", resp)
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("S3 delete objects: read response: %w", err)
	}
	if len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}
	var result s3DeleteResult
	if err := xml.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("S3 delete objects: decode response: %w", err)
	}
	if len(result.Errors) > 0 {
		first := result.Errors[0]
		return s3Error("delete objects", 0, first.Code, fmt.Sprintf("%s (key %s)", first.Message, first.Key))
	}
	return nil
}

// Delete removes a single object or all keys under a directory prefix using
// batched multi-object delete requests. The root cannot be deleted and reports
// ErrNotSupported.
func (p *S3Provider) Delete(ctx context.Context, remote string) error {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return fmt.Errorf("%w: cannot delete S3 root", model.ErrNotSupported)
	}
	st, err := p.Stat(ctx, remote)
	if err != nil {
		return err
	}
	if !st.IsDir {
		return p.deleteObject(ctx, p.keyForRemote(remote))
	}
	keys, err := p.listAllKeys(ctx, p.keyForRemote(remote)+"/")
	if err != nil {
		return err
	}
	return p.deleteKeys(ctx, keys)
}

func encodeS3CopySource(bucket, key string) string {
	return "/" + awsURIEncode(bucket, true) + "/" + awsURIEncode(strings.TrimPrefix(key, "/"), false)
}

func (p *S3Provider) copyObject(ctx context.Context, srcKey, dstKey string) error {
	headers := map[string]string{
		"x-amz-copy-source": encodeS3CopySource(p.bucket, srcKey),
	}
	resp, err := p.do(ctx, "copy object", http.MethodPut, dstKey, nil, []byte{}, headers)
	if err != nil {
		return err
	}
	defer s3DrainClose(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3StatusError("copy object", resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("S3 copy object: read response: %w", err)
	}
	if len(bytes.TrimSpace(body)) > 0 {
		var doc s3ErrorDoc
		if xml.Unmarshal(body, &doc) == nil {
			if code := strings.TrimSpace(doc.Code); code != "" {
				return s3Error("copy object", 0, code, doc.Message)
			}
		}
	}
	return nil
}

func (p *S3Provider) copyOrMoveDir(ctx context.Context, src, dst string, move bool) error {
	srcPrefix := p.keyForRemote(src) + "/"
	dstPrefix := p.keyForRemote(dst) + "/"
	keys, err := p.listAllKeys(ctx, srcPrefix)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := strings.TrimPrefix(key, srcPrefix)
		if err := p.copyObject(ctx, key, dstPrefix+rel); err != nil {
			return err
		}
	}
	if move {
		return p.deleteKeys(ctx, keys)
	}
	return nil
}

// Move copies src to dst and then deletes the source; directories are copied
// key-by-key and old keys removed after all copies succeed. Moving the root
// is unsupported and moving a path onto itself is a no-op.
func (p *S3Provider) Move(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return fmt.Errorf("%w: cannot move S3 root", model.ErrNotSupported)
	}
	if src == dst {
		return nil
	}
	st, err := p.Stat(ctx, src)
	if err != nil {
		return err
	}
	if st.IsDir {
		return p.copyOrMoveDir(ctx, src, dst, true)
	}
	srcKey, dstKey := p.keyForRemote(src), p.keyForRemote(dst)
	if err := p.copyObject(ctx, srcKey, dstKey); err != nil {
		return err
	}
	return p.deleteObject(ctx, srcKey)
}

// Copy duplicates a single object or every key under a directory prefix to
// dst. Copying the root is unsupported and copying a path onto itself is a
// no-op.
func (p *S3Provider) Copy(ctx context.Context, src, dst string) error {
	src, dst = model.NormalizePath(src), model.NormalizePath(dst)
	if src == "/" || dst == "/" {
		return fmt.Errorf("%w: cannot copy S3 root", model.ErrNotSupported)
	}
	if src == dst {
		return nil
	}
	st, err := p.Stat(ctx, src)
	if err != nil {
		return err
	}
	if st.IsDir {
		return p.copyOrMoveDir(ctx, src, dst, false)
	}
	return p.copyObject(ctx, p.keyForRemote(src), p.keyForRemote(dst))
}

// Quota returns an unknown quota (-1 used, 0 total) because S3-compatible
// buckets do not expose a portable usage API.
func (p *S3Provider) Quota(ctx context.Context) (model.Quota, error) {
	return model.Quota{Used: -1, Total: 0}, nil
}

// Search is not implemented for S3 and returns ErrNotSupported so callers
// use the VFS fallback walk.
func (p *S3Provider) Search(ctx context.Context, remote, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

// Close implements Provider; S3 providers hold no persistent resources.
func (p *S3Provider) Close() error { return nil }
