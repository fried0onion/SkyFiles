package providers

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

type resumableFakeObject struct {
	data         []byte
	mod          time.Time
	contentType  string
	etag         string // raw ETag header value, normally quoted
	sha256Header string // base64, optional
	sha1Header   string // base64, optional
}

type resumableFakePart struct {
	data []byte
	etag string // raw ETag value, normally quoted
}

type resumableFakeUpload struct {
	key         string
	contentType string
	parts       map[int]*resumableFakePart
}

type resumableFakeS3 struct {
	t      *testing.T
	mu     sync.Mutex
	bucket string

	objects map[string]*resumableFakeObject
	uploads map[string]*resumableFakeUpload

	nextUploadID int
	creates      int
	completes    int
	aborts       int
	listParts    int
	partCalls    []int
	putCalls     int
	lastPutMD5   string
	lastPutSHA   string
	sigFailures  []string

	emitSHA256        bool
	partFailures      map[int]int
	partFailStatus    int
	partETagOverrides map[int]string
	completeWrongETag string
	headSizeOverride  map[string]int64
	partsPageSize     int
}

func newResumableFakeS3(t *testing.T) *resumableFakeS3 {
	t.Helper()
	return &resumableFakeS3{
		t:                 t,
		bucket:            "test-bucket",
		objects:           map[string]*resumableFakeObject{},
		uploads:           map[string]*resumableFakeUpload{},
		partFailures:      map[int]int{},
		partETagOverrides: map[int]string{},
		headSizeOverride:  map[string]int64{},
	}
}

func (f *resumableFakeS3) seedObject(key string, data []byte, contentType, etag, sha256Header, sha1Header string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = &resumableFakeObject{
		data:         append([]byte(nil), data...),
		mod:          fakeS3FixedTime(),
		contentType:  contentType,
		etag:         etag,
		sha256Header: sha256Header,
		sha1Header:   sha1Header,
	}
}

func (f *resumableFakeS3) object(key string) (resumableFakeObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.objects[key]
	if !ok {
		return resumableFakeObject{}, false
	}
	copied := *obj
	copied.data = append([]byte(nil), obj.data...)
	return copied, true
}

func (f *resumableFakeS3) resetLogs() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = 0
	f.completes = 0
	f.aborts = 0
	f.listParts = 0
	f.partCalls = nil
	f.putCalls = 0
	f.lastPutMD5 = ""
	f.lastPutSHA = ""
	f.sigFailures = nil
}

func (f *resumableFakeS3) uploadPartCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.partCalls...)
}

func (f *resumableFakeS3) counters() (creates, completes, aborts, listParts, puts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.creates, f.completes, f.aborts, f.listParts, f.putCalls
}

func (f *resumableFakeS3) signatureFailures() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sigFailures...)
}

func (f *resumableFakeS3) failPart(part, times, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partFailures[part] = times
	f.partFailStatus = status
}

func (f *resumableFakeS3) setPartETagOverride(part int, etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partETagOverrides[part] = etag
}

func (f *resumableFakeS3) setCompleteWrongETag(etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completeWrongETag = etag
}

func (f *resumableFakeS3) setHeadSizeOverride(key string, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headSizeOverride[key] = size
}

func (f *resumableFakeS3) removePart(uploadID string, part int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if up, ok := f.uploads[uploadID]; ok {
		delete(up.parts, part)
	}
}

func (f *resumableFakeS3) removeUpload(uploadID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.uploads, uploadID)
}

func (f *resumableFakeS3) setPartsPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partsPageSize = n
}

func (f *resumableFakeS3) verifyRequest(r *http.Request, body []byte) (int, string, bool) {
	auth := r.Header.Get("Authorization")
	const credPrefix = "AWS4-HMAC-SHA256 Credential=test-access/"
	if !strings.HasPrefix(auth, credPrefix) {
		return http.StatusForbidden, "InvalidAccessKeyId", false
	}
	rest := strings.TrimPrefix(auth, credPrefix)
	scope, rest, ok := strings.Cut(rest, ", SignedHeaders=")
	if !ok {
		return http.StatusForbidden, "AuthorizationHeaderMalformed", false
	}
	signedHeaders, signature, ok := strings.Cut(rest, ", Signature=")
	if !ok || len(signature) != 64 {
		return http.StatusForbidden, "AuthorizationHeaderMalformed", false
	}
	scopeParts := strings.Split(scope, "/")
	if len(scopeParts) != 4 || scopeParts[1] != "us-east-1" || scopeParts[2] != "s3" || scopeParts[3] != "aws4_request" {
		return http.StatusForbidden, "AuthorizationHeaderMalformed", false
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if len(amzDate) != 16 || amzDate[:8] != scopeParts[0] {
		return http.StatusForbidden, "AuthorizationHeaderMalformed", false
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		return http.StatusBadRequest, "MissingSecurityHeader", false
	}
	if payloadHash != "UNSIGNED-PAYLOAD" && payloadHash != sha256Hex(body) {
		return http.StatusBadRequest, "XAmzContentSHA256Mismatch", false
	}

	names := strings.Split(signedHeaders, ";")
	for i := 1; i < len(names); i++ {
		if names[i] <= names[i-1] {
			return http.StatusForbidden, "AuthorizationHeaderMalformed", false
		}
	}
	has := map[string]bool{}
	for _, name := range names {
		has[name] = true
	}
	if !has["host"] || !has["x-amz-content-sha256"] || !has["x-amz-date"] {
		return http.StatusForbidden, "AuthorizationHeaderMalformed", false
	}
	if md5Header := r.Header.Get("Content-MD5"); md5Header != "" {
		if !has["content-md5"] {
			return http.StatusForbidden, "AccessDenied", false
		}
		sum := md5.Sum(body)
		if md5Header != base64.StdEncoding.EncodeToString(sum[:]) {
			return http.StatusBadRequest, "InvalidDigest", false
		}
	}

	var canonicalHeaders strings.Builder
	for _, name := range names {
		var raw string
		if name == "host" {
			raw = r.Host
		} else {
			raw = strings.Join(r.Header.Values(http.CanonicalHeaderKey(name)), ",")
		}
		value := strings.Join(strings.Fields(raw), " ")
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(value)
		canonicalHeaders.WriteByte('\n')
	}
	uri := r.URL.EscapedPath()
	if uri == "" {
		uri = "/"
	}
	canonicalRequest := r.Method + "\n" +
		uri + "\n" +
		canonicalizeRawQuery(r.URL.RawQuery) + "\n" +
		canonicalHeaders.String() + "\n" +
		signedHeaders + "\n" +
		payloadHash
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	key := s3SigningKey("test-secret", scopeParts[0], "us-east-1", "s3")
	expected := hex.EncodeToString(hmacSHA256(key, stringToSign))
	if expected != signature {
		return http.StatusForbidden, "SignatureDoesNotMatch", false
	}
	return 0, "", true
}

func (f *resumableFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		writeFakeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if status, code, ok := f.verifyRequest(r, body); !ok {
		f.sigFailures = append(f.sigFailures, code)
		writeFakeS3Error(w, status, code, "request verification failed")
		return
	}

	bucketPath := "/" + f.bucket
	p := r.URL.Path
	if p != bucketPath && !strings.HasPrefix(p, bucketPath+"/") {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchBucket", "unexpected bucket path")
		return
	}
	key := strings.TrimPrefix(strings.TrimPrefix(p, bucketPath), "/")
	q := r.URL.Query()

	switch r.Method {
	case http.MethodHead:
		obj, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		size := len(obj.data)
		if override, ok := f.headSizeOverride[key]; ok {
			size = int(override)
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", obj.etag)
		w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
		if obj.sha256Header != "" {
			w.Header().Set("x-amz-checksum-sha256", obj.sha256Header)
		}
		if obj.sha1Header != "" {
			w.Header().Set("x-amz-checksum-sha1", obj.sha1Header)
		}
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		if q.Has("uploadId") {
			f.listPartsLocked(w, r, key)
			return
		}
		if q.Get("list-type") == "2" {
			f.listObjectsLocked(w, r)
			return
		}
		obj, ok := f.objects[key]
		if !ok {
			writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "object not found")
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", obj.etag)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.data)

	case http.MethodPut:
		if q.Has("uploadId") && q.Has("partNumber") {
			f.uploadPartLocked(w, r, key, body)
			return
		}
		if r.Header.Get("Content-MD5") == "" {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidDigest", "Content-MD5 required")
			return
		}
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		sum := md5.Sum(body)
		md5Hex := hex.EncodeToString(sum[:])
		obj := &resumableFakeObject{
			data:        append([]byte(nil), body...),
			mod:         fakeS3FixedTime(),
			contentType: contentType,
			etag:        `"` + md5Hex + `"`,
		}
		if f.emitSHA256 {
			sha := sha256Hex(body)
			raw, _ := hex.DecodeString(sha)
			obj.sha256Header = base64.StdEncoding.EncodeToString(raw)
		}
		f.objects[key] = obj
		f.putCalls++
		f.lastPutMD5 = r.Header.Get("Content-MD5")
		f.lastPutSHA = r.Header.Get("X-Amz-Content-Sha256")
		w.Header().Set("ETag", obj.etag)
		w.WriteHeader(http.StatusOK)

	case http.MethodPost:
		if q.Has("uploads") {
			f.createMultipartLocked(w, r, key)
			return
		}
		if q.Has("uploadId") {
			f.completeMultipartLocked(w, r, key, body)
			return
		}
		writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "unsupported POST")

	case http.MethodDelete:
		if q.Has("uploadId") {
			f.abortMultipartLocked(w, r, key)
			return
		}
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)

	default:
		writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "unsupported method")
	}
}

func (f *resumableFakeS3) listObjectsLocked(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	maxKeys := 1000
	if raw := q.Get("max-keys"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < maxKeys {
			maxKeys = n
		}
	}
	if len(keys) > maxKeys {
		keys = keys[:maxKeys]
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	b.WriteString("<Name>" + xmlEscapeString(f.bucket) + "</Name>")
	b.WriteString("<Prefix>" + xmlEscapeString(prefix) + "</Prefix>")
	b.WriteString("<IsTruncated>false</IsTruncated>")
	for _, key := range keys {
		obj := f.objects[key]
		b.WriteString("<Contents><Key>" + xmlEscapeString(key) + "</Key>")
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

func (f *resumableFakeS3) createMultipartLocked(w http.ResponseWriter, r *http.Request, key string) {
	f.nextUploadID++
	id := fmt.Sprintf("upload-%d", f.nextUploadID)
	f.uploads[id] = &resumableFakeUpload{
		key:         key,
		contentType: r.Header.Get("Content-Type"),
		parts:       map[int]*resumableFakePart{},
	}
	f.creates++
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Bucket>`+
		xmlEscapeString(f.bucket)+`</Bucket><Key>`+xmlEscapeString(key)+`</Key><UploadId>`+id+`</UploadId></InitiateMultipartUploadResult>`)
}

func (f *resumableFakeS3) uploadPartLocked(w http.ResponseWriter, r *http.Request, key string, body []byte) {
	query := r.URL.Query()
	uploadID := query.Get("uploadId")
	partNumber, err := strconv.Atoi(query.Get("partNumber"))
	up, ok := f.uploads[uploadID]
	if !ok || up.key != key || err != nil || partNumber <= 0 {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchUpload", "multipart upload not found")
		return
	}
	if r.Header.Get("Content-MD5") == "" {
		writeFakeS3Error(w, http.StatusBadRequest, "InvalidDigest", "Content-MD5 required for UploadPart")
		return
	}
	if remaining := f.partFailures[partNumber]; remaining > 0 {
		f.partFailures[partNumber] = remaining - 1
		status := f.partFailStatus
		if status == 0 {
			status = http.StatusInternalServerError
		}
		code := "InternalError"
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			code = "SlowDown"
		}
		writeFakeS3Error(w, status, code, "injected upload part failure")
		return
	}
	sum := md5.Sum(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	if override := f.partETagOverrides[partNumber]; override != "" {
		etag = override
		if !strings.HasPrefix(etag, `"`) {
			etag = `"` + etag + `"`
		}
	}
	up.parts[partNumber] = &resumableFakePart{data: append([]byte(nil), body...), etag: etag}
	f.partCalls = append(f.partCalls, partNumber)
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

func (f *resumableFakeS3) listPartsLocked(w http.ResponseWriter, r *http.Request, key string) {
	query := r.URL.Query()
	f.listParts++
	uploadID := query.Get("uploadId")
	up, ok := f.uploads[uploadID]
	if !ok || up.key != key {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchUpload", "multipart upload not found")
		return
	}
	marker := 0
	if raw := query.Get("part-number-marker"); raw != "" {
		marker, _ = strconv.Atoi(raw)
	}
	nums := make([]int, 0, len(up.parts))
	for n := range up.parts {
		if n > marker {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	pageSize := f.partsPageSize
	if pageSize <= 0 {
		pageSize = 1000
	}
	truncated := len(nums) > pageSize
	next := 0
	if truncated {
		nums = nums[:pageSize]
		if len(nums) > 0 {
			next = nums[len(nums)-1]
		}
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListPartsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	b.WriteString("<Bucket>" + xmlEscapeString(f.bucket) + "</Bucket>")
	b.WriteString("<Key>" + xmlEscapeString(key) + "</Key>")
	b.WriteString("<UploadId>" + xmlEscapeString(uploadID) + "</UploadId>")
	b.WriteString("<PartNumberMarker>" + strconv.Itoa(marker) + "</PartNumberMarker>")
	b.WriteString("<NextPartNumberMarker>" + strconv.Itoa(next) + "</NextPartNumberMarker>")
	b.WriteString("<MaxParts>" + strconv.Itoa(pageSize) + "</MaxParts>")
	b.WriteString("<IsTruncated>" + strconv.FormatBool(truncated) + "</IsTruncated>")
	for _, n := range nums {
		part := up.parts[n]
		b.WriteString("<Part><PartNumber>" + strconv.Itoa(n) + "</PartNumber>")
		b.WriteString("<LastModified>" + fakeS3FixedTime().Format("2006-01-02T15:04:05.000Z") + "</LastModified>")
		b.WriteString("<ETag>" + xmlEscapeString(part.etag) + "</ETag>")
		b.WriteString("<Size>" + strconv.Itoa(len(part.data)) + "</Size></Part>")
	}
	b.WriteString("</ListPartsResult>")
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

func (f *resumableFakeS3) completeMultipartLocked(w http.ResponseWriter, r *http.Request, key string, body []byte) {
	query := r.URL.Query()
	uploadID := query.Get("uploadId")
	up, ok := f.uploads[uploadID]
	if !ok || up.key != key {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchUpload", "multipart upload not found")
		return
	}
	var req struct {
		Parts []struct {
			PartNumber int    `xml:"PartNumber"`
			ETag       string `xml:"ETag"`
		} `xml:"Part"`
	}
	if err := xml.Unmarshal(body, &req); err != nil {
		writeFakeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error())
		return
	}
	if len(req.Parts) == 0 {
		writeFakeS3Error(w, http.StatusBadRequest, "MalformedXML", "no parts in completion")
		return
	}
	var data []byte
	h := md5.New()
	for i, rp := range req.Parts {
		if rp.PartNumber != i+1 {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidPartOrder", "parts must be in ascending order")
			return
		}
		part, ok := up.parts[rp.PartNumber]
		if !ok || !strings.EqualFold(s3NormalizeETag(rp.ETag), s3NormalizeETag(part.etag)) {
			writeFakeS3Error(w, http.StatusBadRequest, "InvalidPart", "part missing or ETag mismatch")
			return
		}
		data = append(data, part.data...)
		sum := md5.Sum(part.data)
		_, _ = h.Write(sum[:])
	}
	etag := `"` + hex.EncodeToString(h.Sum(nil)) + "-" + strconv.Itoa(len(req.Parts)) + `"`
	if f.completeWrongETag != "" {
		etag = f.completeWrongETag
		if !strings.HasPrefix(etag, `"`) {
			etag = `"` + etag + `"`
		}
	}
	contentType := up.contentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	obj := &resumableFakeObject{
		data:        append([]byte(nil), data...),
		mod:         fakeS3FixedTime(),
		contentType: contentType,
		etag:        etag,
	}
	if f.emitSHA256 {
		raw, _ := hex.DecodeString(sha256Hex(data))
		obj.sha256Header = base64.StdEncoding.EncodeToString(raw)
	}
	f.objects[key] = obj
	delete(f.uploads, uploadID)
	f.completes++
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Location>http://example/`+
		xmlEscapeString(key)+`</Location><Bucket>`+xmlEscapeString(f.bucket)+`</Bucket><Key>`+xmlEscapeString(key)+`</Key><ETag>`+
		xmlEscapeString(etag)+`</ETag></CompleteMultipartUploadResult>`)
}

func (f *resumableFakeS3) abortMultipartLocked(w http.ResponseWriter, r *http.Request, key string) {
	query := r.URL.Query()
	uploadID := query.Get("uploadId")
	up, ok := f.uploads[uploadID]
	if !ok || up.key != key {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchUpload", "multipart upload not found")
		return
	}
	delete(f.uploads, uploadID)
	f.aborts++
	w.WriteHeader(http.StatusNoContent)
}

func resumableTestProvider(t *testing.T, fake *resumableFakeS3) (*S3Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	prov := openS3ForTest(t, srv.URL, "sky/files")
	p := prov.(*S3Provider)
	p.partSize = 8
	return p, srv
}

func checkpointUploadID(t *testing.T, data []byte) string {
	t.Helper()
	var cp s3Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	return cp.UploadID
}

func expectedMultipartETagForPartSize(data []byte, partSize int) string {
	h := md5.New()
	for offset := 0; offset < len(data); offset += partSize {
		end := offset + partSize
		if end > len(data) {
			end = len(data)
		}
		sum := md5.Sum(data[offset:end])
		_, _ = h.Write(sum[:])
	}
	parts := (len(data) + partSize - 1) / partSize
	return hex.EncodeToString(h.Sum(nil)) + "-" + strconv.Itoa(parts)
}

func TestS3ResumableFullMultipartUpload(t *testing.T) {
	fake := newResumableFakeS3(t)
	p, _ := resumableTestProvider(t, fake)

	data := []byte("abcdefghijklmnopqrstuvwxy") // 25 bytes => 8+8+8+1
	sha := sha256Hex(data)
	var checkpoints [][]byte
	var progress []int64
	result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
		Path:      "/Docs/big file.bin",
		Size:      int64(len(data)),
		Overwrite: false,
		SHA256:    sha,
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
		OnProgress: func(done int64) {
			progress = append(progress, done)
		},
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if result == nil || !result.Verified || result.Resumed {
		t.Fatalf("unexpected result flags: %+v", result)
	}
	if result.Verification != "size+multipart_etag" {
		t.Fatalf("Verification = %q, want size+multipart_etag", result.Verification)
	}
	if result.File.Name != "big file.bin" || result.File.Path != "/Docs/big file.bin" || result.File.IsDir ||
		result.File.Size != int64(len(data)) || result.File.Kind != "file" {
		t.Fatalf("unexpected result file: %+v", result.File)
	}
	wantETag := expectedMultipartETagForPartSize(data, 8)
	if got := s3NormalizeETag(result.Checksum.ETag); got != wantETag {
		t.Fatalf("checksum ETag = %q, want %q", got, wantETag)
	}
	if result.Checksum.Size != int64(len(data)) || result.Checksum.MD5 != "" {
		t.Fatalf("unexpected checksum: %+v", result.Checksum)
	}

	obj, ok := fake.object("sky/files/Docs/big file.bin")
	if !ok {
		t.Fatal("uploaded object missing")
	}
	if !bytes.Equal(obj.data, data) {
		t.Fatalf("uploaded data = %q, want %q", obj.data, data)
	}
	if got := s3NormalizeETag(obj.etag); got != wantETag {
		t.Fatalf("stored ETag = %q, want %q", got, wantETag)
	}

	if got := fake.uploadPartCalls(); len(got) != 4 || got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 4 {
		t.Fatalf("UploadPart calls = %v, want [1 2 3 4]", got)
	}
	creates, completes, aborts, _, _ := fake.counters()
	if creates != 1 || completes != 1 || aborts != 0 {
		t.Fatalf("counters = creates %d completes %d aborts %d", creates, completes, aborts)
	}
	if fails := fake.signatureFailures(); len(fails) > 0 {
		t.Fatalf("signature failures: %v", fails)
	}

	if len(checkpoints) != 5 {
		t.Fatalf("OnCheckpoint calls = %d, want 5 (create + 4 parts)", len(checkpoints))
	}
	var first, last s3Checkpoint
	if err := json.Unmarshal(checkpoints[0], &first); err != nil {
		t.Fatalf("decode first checkpoint: %v", err)
	}
	if err := json.Unmarshal(checkpoints[len(checkpoints)-1], &last); err != nil {
		t.Fatalf("decode last checkpoint: %v", err)
	}
	if first.Version != 1 || first.Path != "/Docs/big file.bin" || first.Size != 25 || first.SHA256 != sha ||
		first.UploadID == "" || first.PartSize != 8 || len(first.Parts) != 0 || first.CreatedAt.IsZero() {
		t.Fatalf("unexpected first checkpoint: %+v", first)
	}
	if len(last.Parts) != 4 || last.Parts[3].PartNumber != 4 || last.Parts[3].Size != 1 {
		t.Fatalf("unexpected last checkpoint: %+v", last)
	}
	wantProgress := []int64{8, 16, 24, 25}
	if len(progress) != len(wantProgress) {
		t.Fatalf("progress = %v, want %v", progress, wantProgress)
	}
	for i := range wantProgress {
		if progress[i] != wantProgress[i] {
			t.Fatalf("progress = %v, want %v", progress, wantProgress)
		}
	}
}

func TestS3ResumableResume(t *testing.T) {
	oldBackoff := s3RetryBackoff
	s3RetryBackoff = time.Millisecond
	t.Cleanup(func() { s3RetryBackoff = oldBackoff })

	data := []byte("abcdefghijklmnopqrstuvwxy")
	sha := sha256Hex(data)

	t.Run("resumes after failed part", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.failPart(2, 3, http.StatusInternalServerError)

		var firstCheckpoints [][]byte
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:      "/resume.bin",
			Size:      int64(len(data)),
			Overwrite: false,
			SHA256:    sha,
			OnCheckpoint: func(cp []byte) error {
				firstCheckpoints = append(firstCheckpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err == nil || !errors.Is(err, model.ErrUnavailable) {
			t.Fatalf("first run err = %v, want ErrUnavailable", err)
		}
		if len(firstCheckpoints) != 2 {
			t.Fatalf("first run checkpoints = %d, want 2", len(firstCheckpoints))
		}
		if _, ok := fake.object("sky/files/resume.bin"); ok {
			t.Fatal("object became visible after failed upload")
		}
		if got := fake.uploadPartCalls(); len(got) != 1 || got[0] != 1 {
			t.Fatalf("first run part calls = %v, want [1]", got)
		}
		cp := firstCheckpoints[len(firstCheckpoints)-1]

		fake.resetLogs()
		var secondCheckpoints [][]byte
		var progress []int64
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:       "/resume.bin",
			Size:       int64(len(data)),
			Overwrite:  false,
			SHA256:     sha,
			Checkpoint: cp,
			OnCheckpoint: func(cp []byte) error {
				secondCheckpoints = append(secondCheckpoints, append([]byte(nil), cp...))
				return nil
			},
			OnProgress: func(done int64) {
				progress = append(progress, done)
			},
		})
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
		if result == nil || !result.Verified || !result.Resumed {
			t.Fatalf("unexpected resume result: %+v", result)
		}
		creates, completes, _, listParts, _ := fake.counters()
		if creates != 0 || completes != 1 || listParts == 0 {
			t.Fatalf("resume counters creates=%d completes=%d listParts=%d", creates, completes, listParts)
		}
		if got := fake.uploadPartCalls(); len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 4 {
			t.Fatalf("resume part calls = %v, want [2 3 4]", got)
		}
		if len(secondCheckpoints) != 3 {
			t.Fatalf("resume checkpoints = %d, want 3", len(secondCheckpoints))
		}
		wantProgress := []int64{8, 16, 24, 25}
		if len(progress) != len(wantProgress) {
			t.Fatalf("resume progress = %v, want %v", progress, wantProgress)
		}
		for i := range wantProgress {
			if progress[i] != wantProgress[i] {
				t.Fatalf("resume progress = %v, want %v", progress, wantProgress)
			}
		}
		obj, ok := fake.object("sky/files/resume.bin")
		if !ok || !bytes.Equal(obj.data, data) {
			t.Fatalf("resumed object mismatch: %+v", obj)
		}
	})

	t.Run("list parts gap re-uploads missing and following parts", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.failPart(4, 3, http.StatusInternalServerError)

		var checkpoints [][]byte
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:      "/gap.bin",
			Size:      int64(len(data)),
			Overwrite: false,
			SHA256:    sha,
			OnCheckpoint: func(cp []byte) error {
				checkpoints = append(checkpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err == nil {
			t.Fatal("expected first run to fail")
		}
		cp := checkpoints[len(checkpoints)-1]
		uploadID := checkpointUploadID(t, cp)
		fake.removePart(uploadID, 2)

		fake.resetLogs()
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:       "/gap.bin",
			Size:       int64(len(data)),
			Overwrite:  false,
			SHA256:     sha,
			Checkpoint: cp,
		})
		if err != nil {
			t.Fatalf("resume after lost part: %v", err)
		}
		if !result.Resumed || !result.Verified {
			t.Fatalf("unexpected result: %+v", result)
		}
		if got := fake.uploadPartCalls(); len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 4 {
			t.Fatalf("part calls after lost part = %v, want [2 3 4]", got)
		}
		obj, ok := fake.object("sky/files/gap.bin")
		if !ok || !bytes.Equal(obj.data, data) {
			t.Fatalf("object mismatch after gap resume: %+v", obj)
		}
	})

	t.Run("no such upload starts a fresh session", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.failPart(2, 3, http.StatusInternalServerError)

		var checkpoints [][]byte
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:      "/expired.bin",
			Size:      int64(len(data)),
			Overwrite: false,
			SHA256:    sha,
			OnCheckpoint: func(cp []byte) error {
				checkpoints = append(checkpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err == nil {
			t.Fatal("expected first run to fail")
		}
		cp := checkpoints[len(checkpoints)-1]
		fake.removeUpload(checkpointUploadID(t, cp))

		fake.resetLogs()
		var secondCheckpoints [][]byte
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:       "/expired.bin",
			Size:       int64(len(data)),
			Overwrite:  false,
			SHA256:     sha,
			Checkpoint: cp,
			OnCheckpoint: func(cp []byte) error {
				secondCheckpoints = append(secondCheckpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err != nil {
			t.Fatalf("resume with expired upload: %v", err)
		}
		if result.Resumed {
			t.Fatal("expired upload should not be reported as resumed")
		}
		if !result.Verified {
			t.Fatal("fresh session result is not verified")
		}
		creates, completes, _, listParts, _ := fake.counters()
		if creates != 1 || completes != 1 || listParts != 1 {
			t.Fatalf("counters creates=%d completes=%d listParts=%d", creates, completes, listParts)
		}
		if got := fake.uploadPartCalls(); len(got) != 4 || got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 4 {
			t.Fatalf("part calls after restart = %v, want [1 2 3 4]", got)
		}
		if len(secondCheckpoints) != 5 {
			t.Fatalf("fresh-session checkpoints = %d, want 5", len(secondCheckpoints))
		}
		obj, ok := fake.object("sky/files/expired.bin")
		if !ok || !bytes.Equal(obj.data, data) {
			t.Fatalf("object mismatch after restart: %+v", obj)
		}
	})

	t.Run("list parts pagination", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		p.partSize = 4
		fake.setPartsPageSize(2)
		fake.failPart(5, 3, http.StatusInternalServerError)

		var checkpoints [][]byte
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:      "/paged.bin",
			Size:      int64(len(data)),
			Overwrite: false,
			SHA256:    sha,
			OnCheckpoint: func(cp []byte) error {
				checkpoints = append(checkpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err == nil {
			t.Fatal("expected first run to fail")
		}
		fake.resetLogs()
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path:       "/paged.bin",
			Size:       int64(len(data)),
			Overwrite:  false,
			SHA256:     sha,
			Checkpoint: checkpoints[len(checkpoints)-1],
		})
		if err != nil {
			t.Fatalf("paged resume: %v", err)
		}
		if !result.Resumed || !result.Verified {
			t.Fatalf("unexpected result: %+v", result)
		}
		if got := fake.uploadPartCalls(); len(got) != 3 || got[0] != 5 || got[1] != 6 || got[2] != 7 {
			t.Fatalf("paged resume part calls = %v, want [5 6 7]", got)
		}
		_, _, _, listParts, _ := fake.counters()
		if listParts < 2 {
			t.Fatalf("ListParts pages requested = %d, want >= 2", listParts)
		}
	})
}

func TestS3ResumableIntegrityFailures(t *testing.T) {
	oldBackoff := s3RetryBackoff
	s3RetryBackoff = time.Millisecond
	t.Cleanup(func() { s3RetryBackoff = oldBackoff })

	data := []byte("abcdefghijklmnopqrstuvwxy")
	sha := sha256Hex(data)

	t.Run("upload part ETag mismatch", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.setPartETagOverride(2, "00000000000000000000000000000000")
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/part-bad.bin", Size: int64(len(data)), Overwrite: false, SHA256: sha,
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
		_, completes, aborts, _, _ := fake.counters()
		if completes != 0 || aborts != 1 {
			t.Fatalf("completes=%d aborts=%d, want 0/1", completes, aborts)
		}
		if _, ok := fake.object("sky/files/part-bad.bin"); ok {
			t.Fatal("object stored despite part ETag failure")
		}
	})

	t.Run("complete response ETag mismatch", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.setCompleteWrongETag("00000000000000000000000000000000-4")
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/complete-bad.bin", Size: int64(len(data)), Overwrite: false, SHA256: sha,
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
		_, completes, _, _, _ := fake.counters()
		if completes != 1 {
			t.Fatalf("completes = %d, want 1", completes)
		}
		if _, ok := fake.object("sky/files/complete-bad.bin"); !ok {
			t.Fatal("client must not delete completed object on integrity failure")
		}
	})

	t.Run("remote size mismatch", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		fake.setHeadSizeOverride("sky/files/size-bad.bin", int64(len(data)+1))
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/size-bad.bin", Size: int64(len(data)), Overwrite: false, SHA256: sha,
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
	})

	t.Run("remote sha256 mismatch", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		fake.emitSHA256 = true
		p, _ := resumableTestProvider(t, fake)
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/sha-bad.bin", Size: int64(len(data)), Overwrite: false, SHA256: strings.Repeat("0", 64),
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
	})
}

func TestS3ResumableOverwriteAndZeroByte(t *testing.T) {
	oldBackoff := s3RetryBackoff
	s3RetryBackoff = time.Millisecond
	t.Cleanup(func() { s3RetryBackoff = oldBackoff })

	data := []byte("abcdefghijklmnopqrstuvwxy")
	sha := sha256Hex(data)

	t.Run("overwrite false existing fails before create", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		fake.seedObject("sky/files/old.bin", []byte("old"), "application/octet-stream", `"old"`, "", "")
		p, _ := resumableTestProvider(t, fake)
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/old.bin", Size: int64(len(data)), Overwrite: false, SHA256: sha,
		})
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("err = %v, want ErrAlreadyExists", err)
		}
		creates, _, _, _, puts := fake.counters()
		if creates != 0 || puts != 0 || len(fake.uploadPartCalls()) != 0 {
			t.Fatalf("unexpected writes: creates=%d puts=%d parts=%v", creates, puts, fake.uploadPartCalls())
		}
		obj, ok := fake.object("sky/files/old.bin")
		if !ok || string(obj.data) != "old" {
			t.Fatalf("existing object was modified: %+v", obj)
		}
	})

	t.Run("destination prefix is rejected", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		fake.seedObject("sky/files/Dir/child.txt", []byte("x"), "text/plain", `"child"`, "", "")
		p, _ := resumableTestProvider(t, fake)
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/Dir", Size: int64(len(data)), Overwrite: true, SHA256: sha,
		})
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("err = %v, want ErrAlreadyExists", err)
		}
		creates, _, _, _, _ := fake.counters()
		if creates != 0 {
			t.Fatalf("CreateMultipartUpload called for destination prefix")
		}
	})

	t.Run("overwrite true keeps old object until completion", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		fake.seedObject("sky/files/over.bin", []byte("old data"), "application/octet-stream", `"old"`, "", "")
		fake.failPart(2, 3, http.StatusInternalServerError)
		p, _ := resumableTestProvider(t, fake)
		var checkpoints [][]byte
		_, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/over.bin", Size: int64(len(data)), Overwrite: true, SHA256: sha,
			OnCheckpoint: func(cp []byte) error {
				checkpoints = append(checkpoints, append([]byte(nil), cp...))
				return nil
			},
		})
		if err == nil {
			t.Fatal("expected injected failure")
		}
		obj, ok := fake.object("sky/files/over.bin")
		if !ok || string(obj.data) != "old data" {
			t.Fatalf("old object changed before completion: %+v", obj)
		}
		fake.resetLogs()
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(data), ResumableUploadOptions{
			Path: "/over.bin", Size: int64(len(data)), Overwrite: true, SHA256: sha,
			Checkpoint: checkpoints[len(checkpoints)-1],
		})
		if err != nil || !result.Verified || !result.Resumed {
			t.Fatalf("overwrite resume = %+v, %v", result, err)
		}
		obj, ok = fake.object("sky/files/over.bin")
		if !ok || !bytes.Equal(obj.data, data) {
			t.Fatalf("overwritten object mismatch: %+v", obj)
		}
	})

	t.Run("zero byte upload uses single put with Content-MD5", func(t *testing.T) {
		fake := newResumableFakeS3(t)
		p, _ := resumableTestProvider(t, fake)
		var checkpoints int
		result, err := p.ResumableUpload(context.Background(), bytes.NewReader(nil), ResumableUploadOptions{
			Path:      "/Zero File.txt",
			Size:      0,
			Overwrite: false,
			SHA256:    sha256Hex(nil),
			OnCheckpoint: func(cp []byte) error {
				checkpoints++
				return nil
			},
		})
		if err != nil {
			t.Fatalf("zero-byte upload: %v", err)
		}
		if result == nil || !result.Verified || result.Resumed {
			t.Fatalf("unexpected zero-byte result: %+v", result)
		}
		if result.Verification != "size+etag" {
			t.Fatalf("Verification = %q, want size+etag", result.Verification)
		}
		if result.File.Size != 0 || result.File.Name != "Zero File.txt" || result.File.IsDir {
			t.Fatalf("unexpected zero-byte file: %+v", result.File)
		}
		if checkpoints != 0 {
			t.Fatalf("zero-byte OnCheckpoint calls = %d, want 0", checkpoints)
		}
		creates, completes, _, _, puts := fake.counters()
		if creates != 0 || completes != 0 || puts != 1 {
			t.Fatalf("zero-byte counters creates=%d completes=%d puts=%d", creates, completes, puts)
		}
		emptySum := md5.Sum(nil)
		wantMD5 := base64.StdEncoding.EncodeToString(emptySum[:])
		if fake.lastPutMD5 != wantMD5 {
			t.Fatalf("zero-byte Content-MD5 = %q, want %q", fake.lastPutMD5, wantMD5)
		}
		if fake.lastPutSHA != sha256Hex(nil) {
			t.Fatalf("zero-byte payload hash = %q, want %q", fake.lastPutSHA, sha256Hex(nil))
		}
		obj, ok := fake.object("sky/files/Zero File.txt")
		if !ok || len(obj.data) != 0 {
			t.Fatalf("zero-byte object mismatch: %+v, ok=%v", obj, ok)
		}
		if got := s3NormalizeETag(obj.etag); got != hex.EncodeToString(emptySum[:]) {
			t.Fatalf("zero-byte ETag = %q", obj.etag)
		}
		if fails := fake.signatureFailures(); len(fails) > 0 {
			t.Fatalf("signature failures: %v", fails)
		}
	})
}

func TestS3RemoteChecksum(t *testing.T) {
	fake := newResumableFakeS3(t)
	p, _ := resumableTestProvider(t, fake)
	ctx := context.Background()

	data := []byte("hello")
	md5sum := md5.Sum(data)
	md5Hex := hex.EncodeToString(md5sum[:])
	sha256raw, _ := hex.DecodeString(sha256Hex(data))
	sha1sum := sha1.Sum(data)
	sha1Hex := hex.EncodeToString(sha1sum[:])

	fake.seedObject("sky/files/md5.txt", data, "text/plain", `"`+md5Hex+`"`, "", "")
	fake.seedObject("sky/files/multi.bin", data, "application/octet-stream", `"0123456789abcdef0123456789abcdef-3"`, "", "")
	fake.seedObject("sky/files/sha.txt", data, "text/plain", `"`+md5Hex+`"`,
		base64.StdEncoding.EncodeToString(sha256raw), base64.StdEncoding.EncodeToString(sha1sum[:]))
	fake.seedObject("sky/files/Dir/a b+c.txt", data, "text/plain", `"`+md5Hex+`"`, "", "")

	cs, err := p.RemoteChecksum(ctx, "/md5.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum md5: %v", err)
	}
	if cs.Size != 5 || cs.MD5 != md5Hex || s3NormalizeETag(cs.ETag) != md5Hex || cs.SHA256 != "" || cs.SHA1 != "" {
		t.Fatalf("unexpected md5 checksum: %+v", cs)
	}

	cs, err = p.RemoteChecksum(ctx, "/multi.bin")
	if err != nil {
		t.Fatalf("RemoteChecksum multipart: %v", err)
	}
	if cs.Size != 5 || cs.MD5 != "" || s3NormalizeETag(cs.ETag) != "0123456789abcdef0123456789abcdef-3" {
		t.Fatalf("unexpected multipart checksum: %+v", cs)
	}

	cs, err = p.RemoteChecksum(ctx, "/sha.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum sha: %v", err)
	}
	if cs.SHA256 != sha256Hex(data) || cs.SHA1 != sha1Hex || cs.MD5 != md5Hex || cs.Size != 5 {
		t.Fatalf("unexpected sha checksum: %+v", cs)
	}

	cs, err = p.RemoteChecksum(ctx, "/Dir/a b+c.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum encoded key: %v", err)
	}
	if cs.Size != 5 || cs.MD5 != md5Hex {
		t.Fatalf("unexpected encoded-key checksum: %+v", cs)
	}

	if _, err := p.RemoteChecksum(ctx, "/missing.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("RemoteChecksum missing: err = %v, want ErrNotFound", err)
	}
	if _, err := p.RemoteChecksum(ctx, "/"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("RemoteChecksum root: err = %v, want ErrNotFile", err)
	}
	if fails := fake.signatureFailures(); len(fails) > 0 {
		t.Fatalf("signature failures: %v", fails)
	}
}

func TestS3SigV4SignsContentMD5(t *testing.T) {
	now := fakeS3FixedTime()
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
	body := []byte("hello")
	sum := md5.Sum(body)
	md5b64 := base64.StdEncoding.EncodeToString(sum[:])
	payloadHash := sha256Hex(body)
	req, err := prov.newRequest(
		context.Background(),
		http.MethodPut,
		"part.bin",
		map[string]string{"partNumber": "2", "uploadId": "up-1"},
		bytes.NewReader(body),
		int64(len(body)),
		payloadHash,
		map[string]string{"Content-MD5": md5b64, "Content-Type": "application/octet-stream"},
	)
	if err != nil {
		t.Fatalf("newRequest: %v", err)
	}
	wantSigned := "content-md5;host;x-amz-content-sha256;x-amz-date"
	wantAuthPrefix := "AWS4-HMAC-SHA256 Credential=ak/20240601/us-east-1/s3/aws4_request, SignedHeaders=" + wantSigned + ", Signature="
	if got := req.Header.Get("Authorization"); !strings.HasPrefix(got, wantAuthPrefix) {
		t.Fatalf("Authorization = %q, want prefix %q", got, wantAuthPrefix)
	}
	// Recompute the signature independently of sigV4Sign.
	canonicalHeaders := "content-md5:" + md5b64 + "\n" +
		"host:localhost:9000\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:20240601T120000Z\n"
	canonicalRequest := "PUT\n" +
		"/my-bucket/part.bin\n" +
		"partNumber=2&uploadId=up-1\n" +
		canonicalHeaders + "\n" +
		wantSigned + "\n" +
		payloadHash
	stringToSign := "AWS4-HMAC-SHA256\n20240601T120000Z\n20240601/us-east-1/s3/aws4_request\n" + sha256Hex([]byte(canonicalRequest))
	key := s3SigningKey("sk", "20240601", "us-east-1", "s3")
	wantSig := hex.EncodeToString(hmacSHA256(key, stringToSign))
	if got := req.Header.Get("Authorization"); got != wantAuthPrefix+wantSig {
		t.Fatalf("Authorization mismatch:\n got: %s\nwant: %s", got, wantAuthPrefix+wantSig)
	}
}
