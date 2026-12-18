package providers

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

func fakeS3FixedTime() time.Time {
	return time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
}

type fakeS3Object struct {
	data        []byte
	mod         time.Time
	contentType string
	etag        string
}

type fakeS3PutInfo struct {
	key           string
	uri           string
	sha           string
	contentType   string
	contentLength int64
}

type fakeS3Server struct {
	t           *testing.T
	mu          sync.Mutex
	bucket      string
	objects     map[string]*fakeS3Object
	pageSize    int
	writes      int
	lastPut     fakeS3PutInfo
	requestURIs []string
}

func newFakeS3Server(t *testing.T, bucket string) *fakeS3Server {
	t.Helper()
	return &fakeS3Server{
		t:       t,
		bucket:  bucket,
		objects: map[string]*fakeS3Object{},
	}
}

func (f *fakeS3Server) nextETag() string {
	f.writes++
	return fmt.Sprintf(`"e%d"`, f.writes)
}

func (f *fakeS3Server) seedObjectLocked(key string, data []byte, contentType string) {
	f.objects[key] = &fakeS3Object{
		data:        append([]byte(nil), data...),
		mod:         fakeS3FixedTime(),
		contentType: contentType,
		etag:        f.nextETag(),
	}
}

func (f *fakeS3Server) seed(key string, data []byte, contentType string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedObjectLocked(key, data, contentType)
}

func (f *fakeS3Server) object(key string) (fakeS3Object, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.objects[key]
	if !ok {
		return fakeS3Object{}, false
	}
	copied := *obj
	copied.data = append([]byte(nil), obj.data...)
	return copied, true
}

func (f *fakeS3Server) objectKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (f *fakeS3Server) lastPutInfo() fakeS3PutInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastPut
}

func (f *fakeS3Server) setPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

func (f *fakeS3Server) uris() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requestURIs...)
}

func fakeS3ErrorXML(code, message string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Error><Code>` +
		xmlEscapeString(code) + `</Code><Message>` + xmlEscapeString(message) +
		`</Message><RequestId>req-test</RequestId></Error>`
}

func writeFakeS3Error(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, fakeS3ErrorXML(code, message))
}

func (f *fakeS3Server) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	fail := func(msg string) bool {
		writeFakeS3Error(w, http.StatusForbidden, "InvalidAccessKeyId", msg)
		return false
	}
	auth := r.Header.Get("Authorization")
	const prefix = "AWS4-HMAC-SHA256 Credential=test-access/"
	if !strings.HasPrefix(auth, prefix) {
		return fail("missing or malformed authorization header")
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if _, err := time.Parse("20060102T150405Z", amzDate); err != nil || len(amzDate) != 16 {
		return fail("missing or malformed x-amz-date")
	}
	scope := amzDate[:8] + "/us-east-1/s3/aws4_request"
	if !strings.HasPrefix(auth, prefix+scope+", SignedHeaders=") {
		return fail("unexpected credential scope")
	}
	rest := strings.TrimPrefix(auth, prefix+scope+", SignedHeaders=")
	signedHeaders, signature, ok := strings.Cut(rest, ", Signature=")
	if !ok {
		return fail("missing signature")
	}
	if len(signature) != 64 {
		return fail("signature is not a hex SHA-256")
	}
	for i := 0; i < len(signature); i++ {
		c := signature[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fail("signature contains non-hex characters")
		}
	}
	signed := strings.Split(signedHeaders, ";")
	hasHeader := func(name string) bool {
		for _, h := range signed {
			if h == name {
				return true
			}
		}
		return false
	}
	if !hasHeader("host") || !hasHeader("x-amz-content-sha256") || !hasHeader("x-amz-date") {
		return fail("required signed headers missing")
	}
	if r.Header.Get("X-Amz-Copy-Source") != "" && !hasHeader("x-amz-copy-source") {
		return fail("x-amz-copy-source must be signed")
	}
	if r.Header.Get("X-Amz-Content-Sha256") == "" {
		return fail("x-amz-content-sha256 header missing")
	}
	return true
}

func s3ListXMLValue(value string, encoding bool) string {
	if !encoding {
		return value
	}
	return awsURIEncode(value, true)
}

func (f *fakeS3Server) listObjectsLocked(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	token := q.Get("continuation-token")
	encoding := q.Get("encoding-type") == "url"
	maxKeys := 1000
	if raw := q.Get("max-keys"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidArgument", "invalid max-keys")
			return
		}
		maxKeys = parsed
	}
	if f.pageSize > 0 && (maxKeys <= 0 || maxKeys > f.pageSize) {
		maxKeys = f.pageSize
	}
	if maxKeys > 1000 {
		maxKeys = 1000
	}

	allKeys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			allKeys = append(allKeys, key)
		}
	}
	sort.Strings(allKeys)

	type listItem struct {
		value    string
		isPrefix bool
	}
	commonSet := map[string]bool{}
	contentKeys := make([]string, 0, len(allKeys))
	for _, key := range allKeys {
		remaining := strings.TrimPrefix(key, prefix)
		if delimiter != "" {
			if idx := strings.Index(remaining, delimiter); idx >= 0 {
				cp := prefix + remaining[:idx+len(delimiter)]
				commonSet[cp] = true
				continue
			}
		}
		contentKeys = append(contentKeys, key)
	}
	items := make([]listItem, 0, len(contentKeys)+len(commonSet))
	for _, key := range contentKeys {
		items = append(items, listItem{value: key})
	}
	for cp := range commonSet {
		items = append(items, listItem{value: cp, isPrefix: true})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].value == items[j].value {
			return !items[i].isPrefix && items[j].isPrefix
		}
		return items[i].value < items[j].value
	})

	offset := 0
	if token != "" {
		parsed, err := strconv.Atoi(token)
		if err != nil || parsed < 0 || parsed > len(items) {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidArgument", "invalid continuation token")
			return
		}
		offset = parsed
	}
	end := offset + maxKeys
	if end > len(items) {
		end = len(items)
	}
	page := items[offset:end]
	truncated := end < len(items)
	nextToken := ""
	if truncated {
		nextToken = strconv.Itoa(end)
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	b.WriteString("<Name>" + xmlEscapeString(f.bucket) + "</Name>")
	b.WriteString("<Prefix>" + xmlEscapeString(s3ListXMLValue(prefix, encoding)) + "</Prefix>")
	if delimiter != "" {
		b.WriteString("<Delimiter>" + xmlEscapeString(s3ListXMLValue(delimiter, encoding)) + "</Delimiter>")
	}
	if encoding {
		b.WriteString("<EncodingType>url</EncodingType>")
	}
	b.WriteString("<KeyCount>" + strconv.Itoa(len(page)) + "</KeyCount>")
	b.WriteString("<MaxKeys>" + strconv.Itoa(maxKeys) + "</MaxKeys>")
	b.WriteString("<IsTruncated>" + strconv.FormatBool(truncated) + "</IsTruncated>")
	if nextToken != "" {
		b.WriteString("<NextContinuationToken>" + xmlEscapeString(nextToken) + "</NextContinuationToken>")
	}
	for _, item := range page {
		if item.isPrefix {
			b.WriteString("<CommonPrefixes><Prefix>" + xmlEscapeString(s3ListXMLValue(item.value, encoding)) + "</Prefix></CommonPrefixes>")
			continue
		}
		obj := f.objects[item.value]
		b.WriteString("<Contents><Key>" + xmlEscapeString(s3ListXMLValue(item.value, encoding)) + "</Key>")
		b.WriteString("<LastModified>" + obj.mod.UTC().Format("2006-01-02T15:04:05.000Z") + "</LastModified>")
		b.WriteString("<ETag>" + xmlEscapeString(obj.etag) + "</ETag>")
		b.WriteString("<Size>" + strconv.Itoa(len(obj.data)) + "</Size>")
		b.WriteString("<StorageClass>STANDARD</StorageClass></Contents>")
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

func (f *fakeS3Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requestURIs = append(f.requestURIs, r.RequestURI)
	if !f.checkAuth(w, r) {
		return
	}

	bucketPath := "/" + f.bucket
	p := r.URL.Path
	if p != bucketPath && !strings.HasPrefix(p, bucketPath+"/") {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchBucket", "unexpected bucket path")
		return
	}
	key := strings.TrimPrefix(strings.TrimPrefix(p, bucketPath), "/")

	switch r.Method {
	case http.MethodHead:
		if key == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		obj, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", obj.etag)
		w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)

	case http.MethodPut:
		if copySource := r.Header.Get("X-Amz-Copy-Source"); copySource != "" {
			decodedSource, err := url.PathUnescape(copySource)
			if err != nil {
				writeFakeS3Error(w, http.StatusBadRequest, "InvalidArgument", "bad copy source")
				return
			}
			srcPrefix := "/" + f.bucket + "/"
			if !strings.HasPrefix(decodedSource, srcPrefix) {
				writeFakeS3Error(w, http.StatusBadRequest, "InvalidArgument", "copy source outside bucket")
				return
			}
			srcKey := strings.TrimPrefix(decodedSource, srcPrefix)
			src, ok := f.objects[srcKey]
			if !ok {
				writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "copy source not found")
				return
			}
			if srcKey == key {
				writeFakeS3Error(w, http.StatusBadRequest, "InvalidRequest", "copy to self")
				return
			}
			copied := *src
			copied.data = append([]byte(nil), src.data...)
			copied.etag = f.nextETag()
			f.objects[key] = &copied
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><CopyObjectResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><ETag>`+
				xmlEscapeString(copied.etag)+`</ETag></CopyObjectResult>`)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			writeFakeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error())
			return
		}
		if r.Header.Get("If-None-Match") == "*" {
			if _, exists := f.objects[key]; exists {
				writeFakeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed", "object exists")
				return
			}
		}
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		obj := &fakeS3Object{
			data:        append([]byte(nil), data...),
			mod:         fakeS3FixedTime(),
			contentType: contentType,
			etag:        f.nextETag(),
		}
		f.objects[key] = obj
		f.lastPut = fakeS3PutInfo{
			key:           key,
			uri:           r.RequestURI,
			sha:           r.Header.Get("X-Amz-Content-Sha256"),
			contentType:   contentType,
			contentLength: r.ContentLength,
		}
		w.Header().Set("ETag", obj.etag)
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		if r.URL.Query().Get("list-type") == "2" {
			if key != "" {
				writeFakeS3Error(w, http.StatusBadRequest, "InvalidRequest", "unexpected object key for list")
				return
			}
			f.listObjectsLocked(w, r)
			return
		}
		obj, ok := f.objects[key]
		if !ok {
			writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "object not found")
			return
		}
		data := obj.data
		rangeHeader := r.Header.Get("Range")
		ignoreRange := strings.Contains(key, "ignore-range")
		if rangeHeader != "" && !ignoreRange {
			start, end, ok := parseTestRange(rangeHeader, len(data))
			if !ok {
				writeFakeS3Error(w, http.StatusBadRequest, "InvalidRange", "bad range")
				return
			}
			if start >= len(data) {
				writeFakeS3Error(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "range outside object")
				return
			}
			if end >= len(data) {
				end = len(data) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.Header().Set("Content-Type", obj.contentType)
			w.Header().Set("ETag", obj.etag)
			w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[start : end+1])
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", obj.etag)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case http.MethodDelete:
		if key == "" {
			writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "must not delete bucket")
			return
		}
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)

	case http.MethodPost:
		if !r.URL.Query().Has("delete") {
			writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "unsupported POST")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeFakeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error())
			return
		}
		sum := md5.Sum(body)
		wantMD5 := base64.StdEncoding.EncodeToString(sum[:])
		if r.Header.Get("Content-MD5") != wantMD5 {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidDigest", "Content-MD5 mismatch")
			return
		}
		var deleteReq struct {
			Objects []struct {
				Key string `xml:"Key"`
			} `xml:"Object"`
		}
		if err := xml.Unmarshal(body, &deleteReq); err != nil {
			writeFakeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error())
			return
		}
		var deleted strings.Builder
		for _, obj := range deleteReq.Objects {
			delete(f.objects, obj.Key)
			deleted.WriteString("<Deleted><Key>" + xmlEscapeString(obj.Key) + "</Key></Deleted>")
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`+deleted.String()+`</DeleteResult>`)

	default:
		writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "unsupported method")
	}
}

func openS3ForTest(t *testing.T, endpoint, prefix string) Provider {
	t.Helper()
	p, err := Open(model.Account{
		ID:       "acc_s3",
		Provider: "s3",
		Name:     "S3 test",
		Config: map[string]string{
			"endpoint": endpoint,
			"region":   "us-east-1",
			"bucket":   "test-bucket",
			"prefix":   prefix,
		},
	}, map[string]string{
		"accessKey": "test-access",
		"secretKey": "test-secret",
	})
	if err != nil {
		t.Fatalf("Open s3: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestS3SpecAndFactory(t *testing.T) {
	spec, ok := Spec("s3")
	if !ok {
		t.Fatal("s3 provider is not registered")
	}
	if spec.Name != "S3 compatible storage" || spec.Glyph != "server" {
		t.Fatalf("unexpected spec: %+v", spec)
	}
	for _, want := range []string{"Amazon S3", "Cloudflare R2", "MinIO", "Backblaze B2", "Wasabi"} {
		if !strings.Contains(spec.Description, want) {
			t.Fatalf("description missing %q: %s", want, spec.Description)
		}
	}
	fields := map[string]model.FieldSpec{}
	for _, f := range spec.Fields {
		fields[f.Key] = f
	}
	wantKeys := []string{"endpoint", "region", "bucket", "accessKey", "secretKey", "prefix"}
	for _, key := range wantKeys {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing field %q", key)
		}
	}
	if f := fields["endpoint"]; f.Type != "url" || f.Required {
		t.Fatalf("endpoint field mismatch: %+v", f)
	}
	if f := fields["region"]; !f.Required || f.Default != "us-east-1" {
		t.Fatalf("region field mismatch: %+v", f)
	}
	if f := fields["accessKey"]; !f.Secret || !f.Required {
		t.Fatalf("accessKey field mismatch: %+v", f)
	}
	if f := fields["secretKey"]; !f.Secret || !f.Required || f.Type != "secret" {
		t.Fatalf("secretKey field mismatch: %+v", f)
	}

	secrets := map[string]string{"accessKey": "ak", "secretKey": "sk"}
	baseCfg := func() map[string]string {
		return map[string]string{"bucket": "my-bucket", "region": "us-west-2"}
	}

	if _, err := newS3Provider(model.Account{}, nil); err == nil {
		t.Fatal("expected missing config error")
	}
	cfgNoBucket := baseCfg()
	delete(cfgNoBucket, "bucket")
	if _, err := newS3Provider(model.Account{Config: cfgNoBucket}, secrets); err == nil {
		t.Fatal("expected missing bucket error")
	}
	if _, err := newS3Provider(model.Account{Config: baseCfg()}, map[string]string{"secretKey": "sk"}); err == nil {
		t.Fatal("expected missing access key error")
	}
	if _, err := newS3Provider(model.Account{Config: baseCfg()}, map[string]string{"accessKey": "ak"}); err == nil {
		t.Fatal("expected missing secret key error")
	}
	cfgBadScheme := baseCfg()
	cfgBadScheme["endpoint"] = "ftp://example.com"
	if _, err := newS3Provider(model.Account{Config: cfgBadScheme}, secrets); err == nil {
		t.Fatal("expected invalid endpoint scheme error")
	}

	// AWS default endpoint: virtual-hosted style.
	prov, err := newS3Provider(model.Account{Config: baseCfg()}, secrets)
	if err != nil {
		t.Fatalf("newS3Provider virtual hosted: %v", err)
	}
	aws := prov.(*S3Provider)
	if aws.scheme != "https" || aws.host != "my-bucket.s3.us-west-2.amazonaws.com" || !aws.virtualHost || aws.basePath != "" {
		t.Fatalf("unexpected virtual-hosted provider: %+v", aws)
	}
	u := aws.buildURL("dir/a b+c.txt", map[string]string{"prefix": "x y/z", "delimiter": "/"})
	if got := u.String(); got != "https://my-bucket.s3.us-west-2.amazonaws.com/dir/a%20b%2Bc.txt?delimiter=%2F&prefix=x%20y%2Fz" {
		t.Fatalf("virtual-host URL = %s", got)
	}

	// Custom endpoint: path-style, with an endpoint base path and normalized prefix.
	cfgPathStyle := baseCfg()
	cfgPathStyle["endpoint"] = "http://localhost:9000/api"
	cfgPathStyle["prefix"] = "/backups//sky/"
	prov, err = newS3Provider(model.Account{Config: cfgPathStyle}, secrets)
	if err != nil {
		t.Fatalf("newS3Provider path style: %v", err)
	}
	pathStyle := prov.(*S3Provider)
	if pathStyle.virtualHost || pathStyle.prefix != "backups/sky" {
		t.Fatalf("unexpected path-style provider: %+v", pathStyle)
	}
	if got := pathStyle.buildURL("dir/a b.txt", nil).String(); got != "http://localhost:9000/api/my-bucket/dir/a%20b.txt" {
		t.Fatalf("path-style URL = %s", got)
	}
	if got := pathStyle.buildURL("", nil).String(); got != "http://localhost:9000/api/my-bucket" {
		t.Fatalf("path-style bucket URL = %s", got)
	}

	// Keys and prefixes are normalised with model.NormalizePath.
	if got := pathStyle.keyForRemote("/Docs/My File.txt"); got != "backups/sky/Docs/My File.txt" {
		t.Fatalf("keyForRemote = %q", got)
	}
	if got := pathStyle.keyForRemote("/"); got != "backups/sky" {
		t.Fatalf("keyForRemote root = %q", got)
	}
	if got := pathStyle.listPrefix("/"); got != "backups/sky/" {
		t.Fatalf("listPrefix root = %q", got)
	}
	if got := pathStyle.listPrefix("/Docs/"); got != "backups/sky/Docs/" {
		t.Fatalf("listPrefix Docs = %q", got)
	}
}

func TestS3SigV4KnownVectorAndEncoding(t *testing.T) {
	// Official AWS Signature Version 4 "get-vanilla" test vector.
	req, err := http.NewRequest(http.MethodGet, "http://example.amazonaws.com/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	err = sigV4Sign(req, "us-east-1", "service", "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", s3EmptyPayloadSHA256, now)
	if err != nil {
		t.Fatalf("sigV4Sign: %v", err)
	}
	const wantAuth = "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != wantAuth {
		t.Fatalf("Authorization mismatch:\n got: %s\nwant: %s", got, wantAuth)
	}
	if got := req.Header.Get("X-Amz-Date"); got != "20150830T123600Z" {
		t.Fatalf("X-Amz-Date = %q", got)
	}

	// Signing is deterministic for identical inputs.
	req2, _ := http.NewRequest(http.MethodGet, "http://example.amazonaws.com/", nil)
	if err := sigV4Sign(req2, "us-east-1", "service", "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", s3EmptyPayloadSHA256, now); err != nil {
		t.Fatalf("sigV4Sign second: %v", err)
	}
	if req2.Header.Get("Authorization") != req.Header.Get("Authorization") {
		t.Fatal("signature is not deterministic")
	}

	if got := awsURIEncode("a b+c/d~ü", false); got != "a%20b%2Bc/d~%C3%BC" {
		t.Fatalf("awsURIEncode(path) = %q", got)
	}
	if got := awsURIEncode("a b+c/ü", true); got != "a%20b%2Bc%2F%C3%BC" {
		t.Fatalf("awsURIEncode(query) = %q", got)
	}
	wantQuery := "a=x%20y&delete=&z=last"
	if got := canonicalQueryString(map[string]string{"z": "last", "a": "x y", "delete": ""}); got != wantQuery {
		t.Fatalf("canonicalQueryString = %q", got)
	}
	if got := canonicalizeRawQuery("z=last&a=x+y&delete="); got != wantQuery {
		t.Fatalf("canonicalizeRawQuery = %q", got)
	}
}

func TestS3ProviderRequestSigning(t *testing.T) {
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	prov := &S3Provider{
		scheme:    "http",
		host:      "localhost:9000",
		basePath:  "/my-bucket",
		region:    "us-east-1",
		bucket:    "my-bucket",
		accessKey: "ak",
		secretKey: "sk",
		now:       func() time.Time { return now },
	}
	req, err := prov.newRequest(
		context.Background(),
		http.MethodPut,
		"dir/a b+c%20d.txt",
		map[string]string{"prefix": "x y/z", "delimiter": "/"},
		strings.NewReader("x"),
		1,
		"UNSIGNED-PAYLOAD",
		map[string]string{"Content-Type": "text/plain"},
	)
	if err != nil {
		t.Fatalf("newRequest: %v", err)
	}
	if got := req.URL.EscapedPath(); got != "/my-bucket/dir/a%20b%2Bc%2520d.txt" {
		t.Fatalf("EscapedPath = %q", got)
	}
	if got := req.URL.RawQuery; got != "delimiter=%2F&prefix=x%20y%2Fz" {
		t.Fatalf("RawQuery = %q", got)
	}
	if req.ContentLength != 1 {
		t.Fatalf("ContentLength = %d, want 1", req.ContentLength)
	}
	const wantAuth = "AWS4-HMAC-SHA256 Credential=ak/20240601/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=27881b8156a7794214c09785b7cde7c675ae3752b70a136ef498f81158de68f4"
	if got := req.Header.Get("Authorization"); got != wantAuth {
		t.Fatalf("Authorization mismatch:\n got: %s\nwant: %s", got, wantAuth)
	}
	if got := req.Header.Get("X-Amz-Content-Sha256"); got != "UNSIGNED-PAYLOAD" {
		t.Fatalf("X-Amz-Content-Sha256 = %q", got)
	}
}

func TestS3ProviderCRUD(t *testing.T) {
	fake := newFakeS3Server(t, "test-bucket")
	fake.seed("outside.txt", []byte("keep me"), "text/plain")
	srv := httptest.NewServer(fake)
	defer srv.Close()

	p := openS3ForTest(t, srv.URL, "sky/files")
	ctx := context.Background()

	label, err := p.Test(ctx)
	if err != nil || label != "test-bucket" {
		t.Fatalf("Test = %q, %v; want test-bucket, nil", label, err)
	}

	root, err := p.Stat(ctx, "/")
	if err != nil || !root.IsDir || root.Path != "/" || root.Name != "" || root.Kind != "folder" {
		t.Fatalf("Stat / = %+v, %v", root, err)
	}

	if err := p.Mkdir(ctx, "/Docs"); err != nil {
		t.Fatalf("Mkdir /Docs: %v", err)
	}
	marker, ok := fake.object("sky/files/Docs/")
	if !ok || marker.contentType != "application/x-directory" || len(marker.data) != 0 {
		t.Fatalf("directory marker mismatch: %+v, exists=%v", marker, ok)
	}
	mkdirInfo := fake.lastPutInfo()
	if mkdirInfo.contentLength != 0 {
		t.Fatalf("Mkdir Content-Length = %d, want 0", mkdirInfo.contentLength)
	}
	if err := p.Mkdir(ctx, "/Docs"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Mkdir existing: err = %v, want ErrAlreadyExists", err)
	}
	if err := p.Mkdir(ctx, "/"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Mkdir root: err = %v, want ErrAlreadyExists", err)
	}

	name := "hello world+1.txt"
	remoteFile := "/Docs/" + name
	first := "hello world"
	if err := p.Upload(ctx, remoteFile, strings.NewReader(first), int64(len(first)), false); err != nil {
		t.Fatalf("Upload new: %v", err)
	}
	putInfo := fake.lastPutInfo()
	if putInfo.key != "sky/files/Docs/"+name {
		t.Fatalf("PUT key = %q", putInfo.key)
	}
	if putInfo.contentLength != int64(len(first)) {
		t.Fatalf("PUT Content-Length = %d, want %d", putInfo.contentLength, len(first))
	}
	if putInfo.sha != "UNSIGNED-PAYLOAD" {
		t.Fatalf("streaming upload payload hash = %q, want UNSIGNED-PAYLOAD", putInfo.sha)
	}
	if !strings.Contains(putInfo.uri, "hello%20world%2B1.txt") {
		t.Fatalf("PUT URI was not RFC3986 encoded: %q", putInfo.uri)
	}
	if err := p.Upload(ctx, remoteFile, strings.NewReader("other"), 5, false); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Upload overwrite=false existing: err = %v, want ErrAlreadyExists", err)
	}
	second := "hello brave world"
	if err := p.Upload(ctx, remoteFile, strings.NewReader(second), int64(len(second)), true); err != nil {
		t.Fatalf("Upload overwrite: %v", err)
	}
	obj, ok := fake.object("sky/files/Docs/" + name)
	if !ok || string(obj.data) != second {
		t.Fatalf("stored object after overwrite = %q, exists=%v", obj.data, ok)
	}
	if err := p.Upload(ctx, "/Docs/empty.txt", strings.NewReader(""), 0, false); err != nil {
		t.Fatalf("Upload empty: %v", err)
	}
	if obj, ok := fake.object("sky/files/Docs/empty.txt"); !ok || len(obj.data) != 0 {
		t.Fatalf("empty object mismatch: %+v, exists=%v", obj, ok)
	}
	if err := p.Upload(ctx, "/Docs/buffered.txt", strings.NewReader("buffered data"), -1, false); err != nil {
		t.Fatalf("Upload unknown size: %v", err)
	}
	bufferedInfo := fake.lastPutInfo()
	if bufferedInfo.contentLength != int64(len("buffered data")) {
		t.Fatalf("buffered upload Content-Length = %d", bufferedInfo.contentLength)
	}
	if bufferedInfo.sha != sha256Hex([]byte("buffered data")) {
		t.Fatalf("buffered upload payload hash = %q, want computed SHA-256", bufferedInfo.sha)
	}
	if err := p.Upload(ctx, "/", strings.NewReader("x"), 1, true); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("Upload root: err = %v, want ErrInvalidPath", err)
	}

	statFile, err := p.Stat(ctx, remoteFile)
	if err != nil {
		t.Fatalf("Stat file: %v", err)
	}
	if statFile.IsDir || statFile.Size != int64(len(second)) || statFile.Name != name || statFile.Path != remoteFile {
		t.Fatalf("unexpected file stat: %+v", statFile)
	}
	if statFile.ModifiedAt == nil || !statFile.ModifiedAt.Equal(fakeS3FixedTime()) {
		t.Fatalf("ModifiedAt = %v", statFile.ModifiedAt)
	}
	if statFile.ETag == "" || statFile.Kind != "text" || !strings.HasPrefix(statFile.MimeType, "text/plain") {
		t.Fatalf("unexpected file metadata: %+v", statFile)
	}
	statDir, err := p.Stat(ctx, "/Docs")
	if err != nil || !statDir.IsDir || statDir.Name != "Docs" || statDir.Path != "/Docs" || statDir.Kind != "folder" {
		t.Fatalf("Stat /Docs = %+v, %v", statDir, err)
	}
	if _, err := p.Stat(ctx, "/Docs/missing.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat missing: err = %v, want ErrNotFound", err)
	}

	entries, err := p.List(ctx, "/")
	if err != nil {
		t.Fatalf("List /: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "Docs" || !entries[0].IsDir || entries[0].Path != "/Docs" {
		t.Fatalf("unexpected root list (prefix isolation/self marker): %+v", entries)
	}
	entries, err = p.List(ctx, "/Docs")
	if err != nil {
		t.Fatalf("List /Docs: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("List /Docs len = %d, want 3: %+v", len(entries), entries)
	}
	byName := map[string]model.RemoteFile{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	helloEntry, ok := byName[name]
	if !ok || helloEntry.IsDir || helloEntry.Size != int64(len(second)) || helloEntry.Path != remoteFile {
		t.Fatalf("listed hello entry mismatch: %+v", entries)
	}
	if helloEntry.ModifiedAt == nil || !helloEntry.ModifiedAt.Equal(fakeS3FixedTime()) || helloEntry.Kind != "text" {
		t.Fatalf("listed hello metadata mismatch: %+v", helloEntry)
	}
	if emptyEntry, ok := byName["empty.txt"]; !ok || emptyEntry.Size != 0 || emptyEntry.IsDir {
		t.Fatalf("listed empty entry mismatch: %+v", entries)
	}

	got, err := p.ReadRange(ctx, remoteFile, 1, 4)
	if err != nil || string(got) != "ello" {
		t.Fatalf("ReadRange = %q, %v; want ello", got, err)
	}
	got, err = p.ReadRange(ctx, remoteFile, 0, 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadRange zero length = %q, %v", got, err)
	}
	got, err = p.ReadRange(ctx, remoteFile, 1000, 5)
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadRange past EOF = %q, %v", got, err)
	}
	if _, err := p.ReadRange(ctx, "/", 0, 4); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("ReadRange root: err = %v, want ErrNotFile", err)
	}

	if err := p.Upload(ctx, "/Docs/ignore-range.bin", strings.NewReader("abcdefghij"), 10, true); err != nil {
		t.Fatalf("Upload ignore-range.bin: %v", err)
	}
	got, err = p.ReadRange(ctx, "/Docs/ignore-range.bin", 2, 3)
	if err != nil || string(got) != "cde" {
		t.Fatalf("ReadRange 200 slicing = %q, %v; want cde", got, err)
	}

	if err := p.Copy(ctx, remoteFile, "/Docs/copy.txt"); err != nil {
		t.Fatalf("Copy file: %v", err)
	}
	copiedObj, ok := fake.object("sky/files/Docs/copy.txt")
	if !ok || string(copiedObj.data) != second {
		t.Fatalf("copied object mismatch: %+v, exists=%v", copiedObj, ok)
	}
	if err := p.Copy(ctx, "/Docs", "/Archive"); err != nil {
		t.Fatalf("Copy dir: %v", err)
	}
	if archiveObj, ok := fake.object("sky/files/Archive/" + name); !ok || string(archiveObj.data) != second {
		t.Fatalf("copied directory file mismatch: %+v, exists=%v", archiveObj, ok)
	}
	if _, ok := fake.object("sky/files/Docs/" + name); !ok {
		t.Fatal("Copy dir removed source objects")
	}
	if archiveStat, err := p.Stat(ctx, "/Archive"); err != nil || !archiveStat.IsDir {
		t.Fatalf("Stat /Archive = %+v, %v", archiveStat, err)
	}

	if err := p.Move(ctx, "/Docs/copy.txt", "/Docs/moved.txt"); err != nil {
		t.Fatalf("Move file: %v", err)
	}
	if _, ok := fake.object("sky/files/Docs/copy.txt"); ok {
		t.Fatal("Move file left source object behind")
	}
	if movedObj, ok := fake.object("sky/files/Docs/moved.txt"); !ok || string(movedObj.data) != second {
		t.Fatalf("moved object mismatch: %+v, exists=%v", movedObj, ok)
	}
	if err := p.Move(ctx, "/Archive", "/MovedDir"); err != nil {
		t.Fatalf("Move dir: %v", err)
	}
	if keys := fake.objectKeys(); len(keys) > 0 {
		for _, key := range keys {
			if strings.HasPrefix(key, "sky/files/Archive/") {
				t.Fatalf("Move dir left source object: %s", key)
			}
		}
	}
	if movedDirObj, ok := fake.object("sky/files/MovedDir/" + name); !ok || string(movedDirObj.data) != second {
		t.Fatalf("moved directory file mismatch: %+v, exists=%v", movedDirObj, ok)
	}
	if _, err := p.Stat(ctx, "/Archive"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat moved-away dir: err = %v, want ErrNotFound", err)
	}
	if movedDirStat, err := p.Stat(ctx, "/MovedDir"); err != nil || !movedDirStat.IsDir {
		t.Fatalf("Stat /MovedDir = %+v, %v", movedDirStat, err)
	}

	if err := p.Delete(ctx, "/Docs/moved.txt"); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	if _, err := p.Stat(ctx, "/Docs/moved.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat deleted file: err = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "/Docs"); err != nil {
		t.Fatalf("Delete dir: %v", err)
	}
	for _, key := range fake.objectKeys() {
		if strings.HasPrefix(key, "sky/files/Docs/") {
			t.Fatalf("Delete dir left object: %s", key)
		}
	}
	if _, err := p.Stat(ctx, "/Docs"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat deleted dir: err = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "/Missing"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Delete missing: err = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "/"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Delete root: err = %v, want ErrNotSupported", err)
	}
	if _, ok := fake.object("outside.txt"); !ok {
		t.Fatal("operations touched object outside configured prefix")
	}

	quota, err := p.Quota(ctx)
	if err != nil || quota.Used != -1 || quota.Total != 0 {
		t.Fatalf("Quota = %+v, %v; want {-1,0}, nil", quota, err)
	}
	if _, err := p.Search(ctx, "/", "hello", 10); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Search err = %v, want ErrNotSupported", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestS3ListPagination(t *testing.T) {
	fake := newFakeS3Server(t, "test-bucket")
	fake.setPageSize(2)
	fake.seed("p/a.txt", []byte("a"), "text/plain")
	fake.seed("p/b.txt", []byte("b"), "text/plain")
	fake.seed("p/c.txt", []byte("c"), "text/plain")
	fake.seed("p/e.txt", []byte("e"), "text/plain")
	fake.seed("p/dir/file.txt", []byte("file"), "text/plain")
	fake.seed("p/dir/nested/deep.txt", []byte("deep"), "text/plain")
	srv := httptest.NewServer(fake)
	defer srv.Close()

	p := openS3ForTest(t, srv.URL, "p")
	ctx := context.Background()

	entries, err := p.List(ctx, "/")
	if err != nil {
		t.Fatalf("List paginated: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("List paginated len = %d, want 5: %+v", len(entries), entries)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
		if e.Name == "dir" && !e.IsDir {
			t.Fatalf("dir entry is not a directory: %+v", e)
		}
	}
	want := []string{"a.txt", "b.txt", "c.txt", "dir", "e.txt"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("List names = %v, want %v", names, want)
	}

	subEntries, err := p.List(ctx, "/dir")
	if err != nil {
		t.Fatalf("List /dir: %v", err)
	}
	subNames := make([]string, 0, len(subEntries))
	for _, e := range subEntries {
		subNames = append(subNames, e.Name)
	}
	if strings.Join(subNames, ",") != "file.txt,nested" {
		t.Fatalf("List /dir names = %v, want file.txt,nested", subNames)
	}

	foundToken := false
	for _, uri := range fake.uris() {
		if strings.Contains(uri, "continuation-token=") {
			foundToken = true
			break
		}
	}
	if !foundToken {
		t.Fatal("expected List to follow continuation tokens")
	}

	// Deleting the directory must traverse all pages too.
	if err := p.Delete(ctx, "/dir"); err != nil {
		t.Fatalf("Delete paginated dir: %v", err)
	}
	for _, key := range fake.objectKeys() {
		if strings.HasPrefix(key, "p/dir/") {
			t.Fatalf("Delete left key %s", key)
		}
	}
}

func TestS3ErrorMapping(t *testing.T) {
	const emptyList = `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated></ListBucketResult>`

	newProvider := func(t *testing.T, handler http.HandlerFunc) Provider {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return openS3ForTest(t, srv.URL, "")
	}

	ctx := context.Background()

	t.Run("list access denied", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusForbidden, "AccessDenied", "denied")
		})
		if _, err := p.List(ctx, "/"); !errors.Is(err, model.ErrPermission) {
			t.Fatalf("List 403 AccessDenied: err = %v, want ErrPermission", err)
		}
	})

	t.Run("list invalid access key", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusForbidden, "InvalidAccessKeyId", "bad key")
		})
		if _, err := p.List(ctx, "/"); !errors.Is(err, model.ErrAuth) {
			t.Fatalf("List 403 InvalidAccessKeyId: err = %v, want ErrAuth", err)
		}
	})

	t.Run("list slow down", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusServiceUnavailable, "SlowDown", "retry later")
		})
		if _, err := p.List(ctx, "/"); !errors.Is(err, model.ErrUnavailable) {
			t.Fatalf("List 503 SlowDown: err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("test unauthorized", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
		if _, err := p.Test(ctx); !errors.Is(err, model.ErrAuth) {
			t.Fatalf("Test 401: err = %v, want ErrAuth", err)
		}
	})

	t.Run("test unavailable", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "down")
		})
		if _, err := p.Test(ctx); !errors.Is(err, model.ErrUnavailable) {
			t.Fatalf("Test 503: err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("test list fallback", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = io.WriteString(w, emptyList)
				return
			}
			http.Error(w, "unexpected", http.StatusBadRequest)
		})
		label, err := p.Test(ctx)
		if err != nil || label != "test-bucket" {
			t.Fatalf("Test fallback = %q, %v", label, err)
		}
	})

	t.Run("test head 403 falls back to list error code", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			writeFakeS3Error(w, http.StatusForbidden, "InvalidAccessKeyId", "bad key")
		})
		if _, err := p.Test(ctx); !errors.Is(err, model.ErrAuth) {
			t.Fatalf("Test HEAD 403 fallback: err = %v, want ErrAuth", err)
		}
	})

	t.Run("stat and delete missing", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = io.WriteString(w, emptyList)
				return
			}
			writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "missing")
		})
		if _, err := p.Stat(ctx, "/missing.txt"); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("Stat missing: err = %v, want ErrNotFound", err)
		}
		if err := p.Delete(ctx, "/missing.txt"); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("Delete missing: err = %v, want ErrNotFound", err)
		}
		if err := p.Copy(ctx, "/missing.txt", "/copy.txt"); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("Copy missing source: err = %v, want ErrNotFound", err)
		}
	})

	t.Run("upload precondition existing", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			http.Error(w, "unexpected", http.StatusBadRequest)
		})
		err := p.Upload(ctx, "/exists.txt", strings.NewReader("x"), 1, false)
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("Upload overwrite=false: err = %v, want ErrAlreadyExists", err)
		}
	})

	t.Run("put insufficient storage", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusInsufficientStorage, "InsufficientStorage", "full")
		})
		err := p.Upload(ctx, "/full.bin", strings.NewReader("x"), 1, true)
		if !errors.Is(err, model.ErrInsufficientStorage) {
			t.Fatalf("Upload 507: err = %v, want ErrInsufficientStorage", err)
		}
	})

	t.Run("put locked", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusLocked, "Locked", "object locked")
		})
		err := p.Upload(ctx, "/locked.bin", strings.NewReader("x"), 1, true)
		if !errors.Is(err, model.ErrLocked) {
			t.Fatalf("Upload 423: err = %v, want ErrLocked", err)
		}
		var lockedErr *model.LockedError
		if errors.As(err, &lockedErr) {
			t.Fatalf("423 should be a simple wrapped error, got LockedError: %v", err)
		}
	})

	t.Run("put conflict", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			writeFakeS3Error(w, http.StatusConflict, "OperationAborted", "conflict")
		})
		err := p.Upload(ctx, "/conflict.bin", strings.NewReader("x"), 1, true)
		if !errors.Is(err, model.ErrConflict) {
			t.Fatalf("Upload 409: err = %v, want ErrConflict", err)
		}
	})

	t.Run("copy response error body", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodHead:
				w.Header().Set("Content-Length", "3")
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusOK)
			case http.MethodPut:
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, fakeS3ErrorXML("AccessDenied", "cannot copy"))
			default:
				http.Error(w, "unexpected", http.StatusBadRequest)
			}
		})
		err := p.Copy(ctx, "/src.txt", "/dst.txt")
		if !errors.Is(err, model.ErrPermission) {
			t.Fatalf("Copy 200 Error body: err = %v, want ErrPermission", err)
		}
	})

	t.Run("read range missing after stat race", func(t *testing.T) {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodHead:
				w.Header().Set("Content-Length", "10")
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusOK)
			case http.MethodGet:
				writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "gone")
			default:
				http.Error(w, "unexpected", http.StatusBadRequest)
			}
		})
		if _, err := p.ReadRange(ctx, "/race.txt", 0, 4); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("ReadRange 404: err = %v, want ErrNotFound", err)
		}
	})
}
