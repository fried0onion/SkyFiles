package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/mount"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

type testEnv struct {
	layout paths.Layout
	store  *config.Store
	engine *ops.Engine
	mounts *mount.Manager
	srv    *daemon.Server
	client *daemon.Client
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	store, err := config.Open(layout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddAccount("demo", "Demo cloud", "Demo", nil, nil); err != nil {
		t.Fatal(err)
	}
	engine, err := ops.New(store)
	if err != nil {
		t.Fatal(err)
	}
	mm := mount.NewManager(engine)
	srv := daemon.NewServer(engine, mm, layout)
	info, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	})
	return &testEnv{layout: layout, store: store, engine: engine, mounts: mm, srv: srv, client: daemon.NewClient(info)}
}

func (e *testEnv) call(t *testing.T, method string, args, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := e.client.Call(ctx, method, args, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func TestDaemonEndToEndWithWebDAVMount(t *testing.T) {
	env := newTestEnv(t)

	var boot map[string]any
	env.call(t, "bootstrap", nil, &boot)
	for _, key := range []string{"accounts", "providerSpecs", "settings", "favorites", "recent", "mounts", "cache", "pinned", "recovery", "dataRoot"} {
		if _, ok := boot[key]; !ok {
			t.Errorf("bootstrap missing %q", key)
		}
	}
	specs, _ := boot["providerSpecs"].([]any)
	if len(specs) < 5 {
		t.Errorf("expected at least 5 provider specs (local, demo, webdav, s3, cloud), got %d", len(specs))
	}

	var files []model.RemoteFile
	env.call(t, "files.list", map[string]any{"path": "/"}, &files)
	if len(files) != 1 || files[0].Path != "/Demo" {
		t.Fatalf("root listing = %+v", files)
	}
	env.call(t, "files.list", map[string]any{"path": "/Demo/Photos"}, &files)
	if len(files) != 3 || files[0].Kind != "image" {
		t.Fatalf("Photos listing = %+v", files)
	}

	// Upload via daemon API and read it back in ranges.
	up := base64.StdEncoding.EncodeToString([]byte("hello daemon world"))
	var uploaded model.RemoteFile
	env.call(t, "files.upload", map[string]any{"path": "/Demo/Documents/api.txt", "data": up, "overwrite": true}, &uploaded)
	if uploaded.Path != "/Demo/Documents/api.txt" || uploaded.Size != 18 {
		t.Fatalf("uploaded = %+v", uploaded)
	}
	var readRes struct {
		Data   string `json:"data"`
		Length int    `json:"length"`
		Size   int64  `json:"size"`
	}
	env.call(t, "files.read", map[string]any{"path": "/Demo/Documents/api.txt", "offset": 0, "length": 5}, &readRes)
	raw, _ := base64.StdEncoding.DecodeString(readRes.Data)
	if string(raw) != "hello" || readRes.Size != 18 {
		t.Fatalf("files.read = %+v (%q)", readRes, raw)
	}

	// Thumbnail is generated locally at 720p tier and cached. Requires
	// ffmpeg on PATH (the Linux CI job installs it; Windows/macOS core CI
	// jobs do not), so skip just this section when it is unavailable
	// instead of failing the whole end-to-end test.
	_, ffmpegErr := exec.LookPath("ffmpeg")
	if ffmpegErr != nil {
		t.Log("ffmpeg not available; skipping thumbnail assertions")
	} else {
		var thumb struct {
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		}
		env.call(t, "files.thumbnail", map[string]any{"path": "/Demo/Photos/Sunrise.png"}, &thumb)
		thumbBytes, _ := base64.StdEncoding.DecodeString(thumb.Data)
		if len(thumbBytes) == 0 || (!strings.Contains(thumb.MimeType, "webp") && !strings.Contains(thumb.MimeType, "jpeg")) {
			t.Fatalf("thumbnail mime=%q len=%d", thumb.MimeType, len(thumbBytes))
		}
	}

	// Make folder, copy, move, delete.
	env.call(t, "files.mkdir", map[string]any{"path": "/Demo/New Folder"}, nil)
	env.call(t, "files.copy", map[string]any{"src": "/Demo/Documents/api.txt", "dst": "/Demo/New Folder/copy.txt"}, nil)
	env.call(t, "files.move", map[string]any{"src": "/Demo/New Folder/copy.txt", "dst": "/Demo/New Folder/moved.txt"}, nil)
	var st model.RemoteFile
	env.call(t, "files.stat", map[string]any{"path": "/Demo/New Folder/moved.txt"}, &st)
	if st.Size != 18 {
		t.Fatalf("moved stat = %+v", st)
	}
	env.call(t, "files.delete", map[string]any{"path": "/Demo/New Folder"}, nil)

	// WebDAV mount with basic auth.
	var rec model.MountRecord
	env.call(t, "mounts.mount", map[string]any{"scope": "all", "mode": "webdav"}, &rec)
	if rec.Mode != "webdav" || rec.Token == "" || !strings.HasPrefix(rec.Location, "http://127.0.0.1:") {
		t.Fatalf("mount record = %+v", rec)
	}
	doDAV := func(method, path, body string, headers map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, rec.Location+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("skyfiles", rec.Token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("webdav %s %s: %v", method, path, err)
		}
		return resp
	}
	// No auth -> 401.
	unauth, _ := http.Get(rec.Location + "/Demo/README.md")
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("webdav without auth = %d", unauth.StatusCode)
	}
	_ = unauth.Body.Close()
	resp := doDAV(http.MethodGet, "/Demo/Documents/api.txt", "", nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello daemon world" {
		t.Fatalf("webdav GET = %d %q", resp.StatusCode, body)
	}
	// Range read.
	resp = doDAV(http.MethodGet, "/Demo/Documents/api.txt", "", map[string]string{"Range": "bytes=6-11"})
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "daemon" {
		t.Fatalf("webdav Range = %d %q", resp.StatusCode, body)
	}
	// PUT through WebDAV shows up in SkyFiles API.
	resp = doDAV(http.MethodPut, "/Demo/Documents/dav.txt", "from webdav", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("webdav PUT = %d", resp.StatusCode)
	}
	env.call(t, "files.stat", map[string]any{"path": "/Demo/Documents/dav.txt"}, &st)
	if st.Size != 11 {
		t.Fatalf("webdav uploaded file stat = %+v", st)
	}

	// Cross-surface lease: a UI write handle blocks WebDAV PUT and delete, but
	// WebDAV GET still reads the last committed version.
	var handle map[string]any
	env.call(t, "handles.open", map[string]any{"path": "/Demo/Documents/api.txt", "mode": "w", "surface": "ui", "sessionId": "ui-test", "owner": "SkyFiles UI"}, &handle)
	hid, _ := handle["id"].(string)
	if hid == "" {
		t.Fatalf("handles.open = %+v", handle)
	}
	writeData := base64.StdEncoding.EncodeToString([]byte("new content from ui"))
	env.call(t, "handles.write", map[string]any{"id": hid, "offset": 0, "data": writeData}, nil)
	resp = doDAV(http.MethodPut, "/Demo/Documents/api.txt", "conflicting write", nil)
	_ = resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("webdav PUT should be blocked by UI write lease, got %d", resp.StatusCode)
	}
	resp = doDAV(http.MethodGet, "/Demo/README.md", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("foreign reads must stay allowed, got %d", resp.StatusCode)
	}
	env.call(t, "handles.close", map[string]any{"id": hid}, nil)
	env.call(t, "files.read", map[string]any{"path": "/Demo/Documents/api.txt", "offset": 0, "length": 64}, &readRes)
	raw, _ = base64.StdEncoding.DecodeString(readRes.Data)
	if string(raw) != "new content from ui" {
		t.Fatalf("content after close = %q", raw)
	}

	// A read handle from the UI blocks a WebDAV write but allows another read.
	env.call(t, "handles.open", map[string]any{"path": "/Demo/Documents/api.txt", "mode": "r", "surface": "ui", "sessionId": "ui-test"}, &handle)
	rid, _ := handle["id"].(string)
	resp = doDAV(http.MethodPut, "/Demo/Documents/api.txt", "blocked", nil)
	_ = resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("webdav PUT should be blocked by UI read lease, got %d", resp.StatusCode)
	}
	resp = doDAV(http.MethodGet, "/Demo/Documents/api.txt", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("webdav GET should be allowed under UI read lease, got %d", resp.StatusCode)
	}
	env.call(t, "handles.close", map[string]any{"id": rid}, nil)

	// leases list reflects active handles.
	env.call(t, "handles.open", map[string]any{"path": "/Demo/README.md", "mode": "r", "surface": "ui", "sessionId": "ui-test"}, &handle)
	var leases []model.LeaseInfo
	env.call(t, "locks.list", nil, &leases)
	if len(leases) != 1 || leases[0].Mode != "read" || leases[0].Path != "/Demo/README.md" {
		t.Fatalf("leases = %+v", leases)
	}
	env.call(t, "handles.close", map[string]any{"id": handle["id"]}, nil)

	// Pin makes a file offline and reports cache stats.
	env.call(t, "files.pin", map[string]any{"path": "/Demo/Photos/Ocean.png"}, nil)
	var boot2 map[string]any
	env.call(t, "bootstrap", nil, &boot2)
	pinned, _ := boot2["pinned"].([]any)
	if len(pinned) != 1 {
		t.Fatalf("pinned = %+v", pinned)
	}
	var stats model.CacheStats
	env.call(t, "cache.stats", nil, &stats)
	// ThumbnailCount is only expected when ffmpeg generated the thumbnail
	// above; without ffmpeg there can be no cached thumbnails.
	if stats.PinnedCount != 1 || stats.PinnedBytes <= 0 || (ffmpegErr == nil && stats.ThumbnailCount < 1) {
		t.Fatalf("cache stats = %+v", stats)
	}

	// Ephemeral media proxy streaming with Range support.
	var media struct {
		URL string `json:"url"`
	}
	env.call(t, "media.url", map[string]any{"path": "/Demo/Documents/api.txt"}, &media)
	if media.URL == "" {
		t.Fatal("media.url returned empty URL")
	}
	req, _ := http.NewRequest(http.MethodGet, media.URL, nil)
	req.Header.Set("Range", "bytes=0-4")
	mresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("media GET: %v", err)
	}
	mbody, _ := io.ReadAll(mresp.Body)
	_ = mresp.Body.Close()
	if mresp.StatusCode != http.StatusPartialContent || string(mbody) != "new c" && !strings.HasPrefix(string(mbody), "hello") {
		t.Fatalf("media proxy = %d %q", mresp.StatusCode, mbody)
	}

	// Unmount and clean shutdown.
	env.call(t, "mounts.unmount", map[string]any{"id": rec.ID}, nil)
	_, err = http.Get(rec.Location + "/Demo/README.md")
	if err == nil {
		t.Fatal("webdav server should be stopped after unmount")
	}
	var mounts []model.MountRecord
	env.call(t, "mounts.list", nil, &mounts)
	if len(mounts) != 0 {
		t.Fatalf("mounts after unmount = %+v", mounts)
	}
}

func TestChunkedResumableUploadIntegrityAndActivity(t *testing.T) {
	env := newTestEnv(t)
	payload := []byte(strings.Repeat("skyfiles-integrity-", 1024))
	full := sha256.Sum256(payload)
	fullHex := hex.EncodeToString(full[:])
	chunk1, chunk2 := payload[:1000], payload[1000:]
	sum1 := sha256.Sum256(chunk1)
	sum2 := sha256.Sum256(chunk2)

	var sess struct {
		ID       string `json:"id"`
		Received int64  `json:"received"`
		Size     int64  `json:"size"`
	}
	env.call(t, "uploads.create", map[string]any{
		"path": "/Demo/Documents/chunked.bin", "size": len(payload), "overwrite": true, "sha256": fullHex,
		"surface": "ui", "sessionId": "ui-chunk",
	}, &sess)
	if sess.ID == "" || sess.Received != 0 {
		t.Fatalf("uploads.create = %+v", sess)
	}
	// Wrong offset must be rejected without corrupting the staged file.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := env.client.Call(ctx, "uploads.append", map[string]any{
		"id": sess.ID, "offset": 10, "data": base64.StdEncoding.EncodeToString(chunk1), "sha256": hex.EncodeToString(sum1[:]),
	}, nil)
	if err == nil {
		t.Fatal("expected offset conflict")
	}
	// Bad chunk checksum must be rejected.
	err = env.client.Call(ctx, "uploads.append", map[string]any{
		"id": sess.ID, "offset": 0, "data": base64.StdEncoding.EncodeToString(chunk1), "sha256": strings.Repeat("0", 64),
	}, nil)
	if err == nil {
		t.Fatal("expected checksum rejection")
	}
	env.call(t, "uploads.append", map[string]any{
		"id": sess.ID, "offset": 0, "data": base64.StdEncoding.EncodeToString(chunk1), "sha256": hex.EncodeToString(sum1[:]),
	}, &sess)
	if sess.Received != int64(len(chunk1)) {
		t.Fatalf("received after chunk1 = %d", sess.Received)
	}
	// Simulate a daemon-client reload: list sessions must show the pending offset.
	var pending []struct {
		ID       string `json:"id"`
		Received int64  `json:"received"`
	}
	env.call(t, "uploads.list", nil, &pending)
	if len(pending) != 1 || pending[0].ID != sess.ID || pending[0].Received != int64(len(chunk1)) {
		t.Fatalf("uploads.list = %+v", pending)
	}
	env.call(t, "uploads.append", map[string]any{
		"id": sess.ID, "offset": int64(len(chunk1)), "data": base64.StdEncoding.EncodeToString(chunk2), "sha256": hex.EncodeToString(sum2[:]),
	}, &sess)
	if sess.Received != int64(len(payload)) {
		t.Fatalf("received after chunk2 = %d", sess.Received)
	}
	var fin struct {
		File struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"file"`
		SHA256       string `json:"sha256"`
		Verified     bool   `json:"verified"`
		Verification string `json:"verification"`
	}
	env.call(t, "uploads.finish", map[string]any{"id": sess.ID, "surface": "ui", "sessionId": "ui-chunk"}, &fin)
	if !fin.Verified || fin.SHA256 != fullHex || fin.File.Size != int64(len(payload)) || fin.File.Path != "/Demo/Documents/chunked.bin" {
		t.Fatalf("uploads.finish = %+v", fin)
	}
	// Verify the stored content by downloading through the resumable downloader.
	dest := t.TempDir() + "/chunked.bin"
	var dl struct {
		Destination  string `json:"destination"`
		Size         int64  `json:"size"`
		SHA256       string `json:"sha256"`
		Verified     bool   `json:"verified"`
		Verification string `json:"verification"`
	}
	env.call(t, "transfers.download", map[string]any{"path": "/Demo/Documents/chunked.bin", "destination": dest}, &dl)
	got, _ := os.ReadFile(dest)
	if !dl.Verified || dl.SHA256 != fullHex || string(got) != string(payload) {
		t.Fatalf("transfers.download = %+v (len=%d)", dl, len(got))
	}
	// Activity history must include both verified transfers.
	var summary model.TransferSummary
	env.call(t, "transfers.summary", nil, &summary)
	if summary.ActiveCount != 0 || summary.CompletedCount < 2 {
		t.Fatalf("transfers.summary = %+v", summary)
	}
	var list []model.TransferRecord
	env.call(t, "transfers.list", map[string]any{"limit": 10}, &list)
	if len(list) < 2 || !list[0].Verified {
		t.Fatalf("transfers.list = %+v", list)
	}
	env.call(t, "transfers.clearHistory", nil, nil)
	env.call(t, "transfers.summary", nil, &summary)
	if summary.CompletedCount != 0 {
		t.Fatalf("history not cleared: %+v", summary)
	}
}

func TestMediaInfoAndInAppTranscode(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	env := newTestEnv(t)
	mediaDir := t.TempDir()
	videoPath := filepath.Join(mediaDir, "test.mp4")
	gen := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", videoPath)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot generate h264/aac test video: %v (%s)", err, out)
	}
	if _, err := env.store.AddAccount("local", "Videos", "Videos", map[string]string{"root": mediaDir}, nil); err != nil {
		t.Fatal(err)
	}
	env.engine.Reload()

	var info struct {
		MediaURL     string `json:"mediaUrl"`
		TranscodeURL string `json:"transcodeUrl"`
		Engine       string `json:"engine"`
		Playback     struct {
			WebViewCompatible bool    `json:"webViewCompatible"`
			RecommendedEngine string  `json:"recommendedEngine"`
			VideoCodec        string  `json:"videoCodec"`
			AudioCodec        string  `json:"audioCodec"`
			Width             int     `json:"width"`
			DurationSec       float64 `json:"durationSec"`
		} `json:"playback"`
	}
	env.call(t, "media.info", map[string]any{"path": "/Videos/test.mp4", "sessionId": "ui-media"}, &info)
	if info.MediaURL == "" || info.TranscodeURL == "" || !strings.HasPrefix(info.MediaURL, "http://127.0.0.1:") {
		t.Fatalf("media.info URLs = %+v", info)
	}
	if !info.Playback.WebViewCompatible || info.Playback.RecommendedEngine != "webview" || info.Playback.VideoCodec != "h264" || info.Playback.AudioCodec != "aac" || info.Playback.Width != 160 {
		t.Fatalf("playback info = %+v", info.Playback)
	}
	// Direct range stream.
	req, _ := http.NewRequest(http.MethodGet, info.MediaURL, nil)
	req.Header.Set("Range", "bytes=0-15")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("direct media range: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// In-app transcode fallback must produce a playable fragmented MP4 stream.
	tresp, err := http.Get(info.TranscodeURL + "?quality=480&start=0")
	if err != nil || tresp.StatusCode != http.StatusOK {
		t.Fatalf("transcode stream: resp=%v err=%v", tresp, err)
	}
	head := make([]byte, 4096)
	n, _ := io.ReadFull(tresp.Body, head)
	_ = tresp.Body.Close()
	if n < 16 {
		t.Fatalf("transcode stream too short: %d bytes", n)
	}
	// Fragmented MP4 starts with an ftyp box ("ftyp" at offset 4).
	if string(head[4:8]) != "ftyp" {
		t.Fatalf("transcode output is not MP4 (first bytes % x)", head[:12])
	}
	// Transcoding probe/direct playback must not leave a queued activity record.
	var summary model.TransferSummary
	env.call(t, "transfers.summary", nil, &summary)
	if summary.ActiveCount != 0 {
		t.Fatalf("media playback left active transfers behind: %+v", summary)
	}
}

func TestDaemonSettingsAndUninstallPlan(t *testing.T) {
	env := newTestEnv(t)
	var settings config.Settings
	env.call(t, "settings.get", nil, &settings)
	settings.CacheLimitBytes = 5 * config.GiB
	settings.ThumbnailLimitBytes = 512 * 1024 * 1024
	settings.HotRetentionDays = 21
	env.call(t, "settings.save", map[string]any{"settings": settings}, &settings)
	if settings.CacheLimitBytes != 5*config.GiB || settings.HotRetentionDays != 21 {
		t.Fatalf("saved settings = %+v", settings)
	}
	reopened, err := config.Open(env.layout)
	if err != nil || reopened.Settings().CacheLimitBytes != 5*config.GiB {
		t.Fatalf("settings not persisted: %+v %v", reopened.Settings(), err)
	}
	// Invalid settings should be rejected.
	bad := settings
	bad.CacheLimitBytes = 0
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.client.Call(ctx, "settings.save", map[string]any{"settings": bad}, nil); err == nil {
		t.Fatal("expected invalid settings to fail")
	}
	// Unknown method yields a structured error.
	err = env.client.Call(ctx, "nope.nope", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("unknown method err = %v", err)
	}
	// Ensure binary file writes stay inside data root.
	entries, _ := os.ReadDir(env.layout.Root)
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	for _, want := range []string{"config", "secrets", "state", "cache", "runtime", "staging", "tmp", "logs"} {
		if !names[want] {
			t.Errorf("data root missing %q (have %v)", want, names)
		}
	}
}
