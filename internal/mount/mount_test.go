package mount

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const readmeContent = "hello from skyfiles"

func testEnv(t *testing.T) (*ops.Engine, *Manager, model.Account, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SKYFILES_HOME", home)
	layout := paths.New(home)
	if err := paths.Ensure(layout); err != nil {
		t.Fatalf("ensure layout: %v", err)
	}
	store, err := config.Open(layout)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte(readmeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Docs", "note.txt"), []byte("note"), 0o644); err != nil {
		t.Fatal(err)
	}
	acc, err := store.AddAccount("local", "Local Test", "Drive", map[string]string{"root": root}, nil)
	if err != nil {
		t.Fatalf("add account: %v", err)
	}
	engine, err := ops.New(store)
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	mm := NewManager(engine)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = mm.Shutdown(ctx)
	})
	return engine, mm, acc, root
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func engineContent(t *testing.T, engine *ops.Engine, unified string) string {
	t.Helper()
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := engine.Download(ctx, unified, &buf, "test", "test-session"); err != nil {
		t.Fatalf("download %s: %v", unified, err)
	}
	return buf.String()
}

func engineStat(t *testing.T, engine *ops.Engine, unified string) model.RemoteFile {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rf, err := engine.Stat(ctx, unified)
	if err != nil {
		t.Fatalf("stat %s: %v", unified, err)
	}
	return rf
}

func davRequest(t *testing.T, method, url, token, body string, headers map[string]string, withAuth bool) (*http.Response, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if withAuth {
		req.SetBasicAuth("skyfiles", token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, raw
}

func TestWebDAVFlow(t *testing.T) {
	engine, mm, _, _ := testEnv(t)
	rec, err := mm.Mount(testCtx(t), "all", "webdav", "")
	if err != nil {
		t.Fatalf("mount webdav: %v", err)
	}
	if !strings.HasPrefix(rec.ID, "mnt_") {
		t.Errorf("unexpected mount id %q", rec.ID)
	}
	if rec.Scope != "all" || rec.ScopeName == "" {
		t.Errorf("unexpected scope %q / %q", rec.Scope, rec.ScopeName)
	}
	if rec.Mode != "webdav" {
		t.Errorf("mode = %q", rec.Mode)
	}
	if !strings.HasPrefix(rec.Location, "http://127.0.0.1:") {
		t.Errorf("unexpected location %q", rec.Location)
	}
	if rec.Username != "skyfiles" || rec.Token == "" {
		t.Errorf("unexpected credentials username=%q token-empty=%v", rec.Username, rec.Token == "")
	}
	if rec.PID != os.Getpid() {
		t.Errorf("pid = %d, want %d", rec.PID, os.Getpid())
	}
	if rec.Status != "mounted" {
		t.Errorf("status = %q", rec.Status)
	}
	list := mm.List()
	if len(list) != 1 || list[0].ID != rec.ID {
		t.Fatalf("List() = %+v", list)
	}

	base := rec.Location
	propfindBody := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`

	// Unauthenticated and wrong-password requests are rejected.
	resp, _ := davRequest(t, "PROPFIND", base+"/", rec.Token, propfindBody, map[string]string{"Depth": "1"}, false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-auth PROPFIND status = %d, want 401", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("missing Basic challenge: %q", resp.Header.Get("WWW-Authenticate"))
	}
	resp, _ = davRequest(t, "PROPFIND", base+"/", "wrong-token", propfindBody, map[string]string{"Depth": "1"}, true)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-auth PROPFIND status = %d, want 401", resp.StatusCode)
	}

	// Depth 1 PROPFIND on the root lists the account alias.
	resp, body := davRequest(t, "PROPFIND", base+"/", rec.Token, propfindBody, map[string]string{"Depth": "1"}, true)
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND status = %d, body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "Drive") {
		t.Errorf("PROPFIND response does not mention account alias: %s", body)
	}

	// GET file.
	resp, body = davRequest(t, "GET", base+"/Drive/readme.txt", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, body=%s", resp.StatusCode, body)
	}
	if string(body) != readmeContent {
		t.Errorf("GET body = %q, want %q", body, readmeContent)
	}

	// Range GET.
	resp, body = davRequest(t, "GET", base+"/Drive/readme.txt", rec.Token, "", map[string]string{"Range": "bytes=0-4"}, true)
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("range GET status = %d, body=%s", resp.StatusCode, body)
	}
	if string(body) != "hello" {
		t.Errorf("range GET body = %q", body)
	}
	if cr := resp.Header.Get("Content-Range"); !strings.HasPrefix(cr, "bytes 0-4/") {
		t.Errorf("Content-Range = %q", cr)
	}

	// GET of missing file returns 404.
	resp, _ = davRequest(t, "GET", base+"/Drive/nope.txt", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing GET status = %d, want 404", resp.StatusCode)
	}

	// MKCOL.
	resp, body = davRequest(t, "MKCOL", base+"/Drive/NewDir", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL status = %d, body=%s", resp.StatusCode, body)
	}
	if st := engineStat(t, engine, "/Drive/NewDir"); !st.IsDir {
		t.Errorf("NewDir is not a directory")
	}

	// PUT new file.
	const uploaded = "uploaded via webdav"
	resp, body = davRequest(t, "PUT", base+"/Drive/NewDir/new.txt", rec.Token, uploaded, nil, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, body=%s", resp.StatusCode, body)
	}
	st := engineStat(t, engine, "/Drive/NewDir/new.txt")
	if st.IsDir || st.Size != int64(len(uploaded)) {
		t.Errorf("stat after PUT = %+v", st)
	}
	if got := engineContent(t, engine, "/Drive/NewDir/new.txt"); got != uploaded {
		t.Errorf("content after PUT = %q", got)
	}

	// Overwrite via PUT.
	const replaced = "replaced content"
	resp, body = davRequest(t, "PUT", base+"/Drive/NewDir/new.txt", rec.Token, replaced, nil, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT overwrite status = %d, body=%s", resp.StatusCode, body)
	}
	if got := engineContent(t, engine, "/Drive/NewDir/new.txt"); got != replaced {
		t.Errorf("content after overwrite = %q", got)
	}

	// COPY.
	resp, body = davRequest(t, "COPY", base+"/Drive/NewDir/new.txt", rec.Token, "", map[string]string{
		"Destination": base + "/Drive/NewDir/copied.txt",
		"Overwrite":   "T",
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("COPY status = %d, body=%s", resp.StatusCode, body)
	}
	if got := engineContent(t, engine, "/Drive/NewDir/copied.txt"); got != replaced {
		t.Errorf("content after COPY = %q", got)
	}

	// MOVE.
	resp, body = davRequest(t, "MOVE", base+"/Drive/NewDir/new.txt", rec.Token, "", map[string]string{
		"Destination": base + "/Drive/NewDir/moved.txt",
		"Overwrite":   "T",
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MOVE status = %d, body=%s", resp.StatusCode, body)
	}
	if got := engineContent(t, engine, "/Drive/NewDir/moved.txt"); got != replaced {
		t.Errorf("content after MOVE = %q", got)
	}
	ctx := testCtx(t)
	if _, err := engine.Stat(ctx, "/Drive/NewDir/new.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("old path still exists after MOVE: %v", err)
	}

	// DELETE.
	resp, body = davRequest(t, "DELETE", base+"/Drive/NewDir", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, body=%s", resp.StatusCode, body)
	}
	if _, err := engine.Stat(ctx, "/Drive/NewDir"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("directory still exists after DELETE: %v", err)
	}

	// Unmount stops the server.
	if err := mm.Unmount(testCtx(t), rec.ID); err != nil {
		t.Fatalf("unmount: %v", err)
	}
	if got := mm.List(); len(got) != 0 {
		t.Errorf("List() after unmount = %+v", got)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequest("GET", base+"/Drive/readme.txt", nil)
	req.SetBasicAuth("skyfiles", rec.Token)
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("request after unmount succeeded with status %d", resp.StatusCode)
	}
	if err := mm.Unmount(testCtx(t), rec.ID); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("unmount missing = %v, want ErrNotFound", err)
	}
}

func TestWebDAVAccountScope(t *testing.T) {
	_, mm, acc, _ := testEnv(t)
	rec, err := mm.Mount(testCtx(t), acc.ID, "webdav", "")
	if err != nil {
		t.Fatalf("mount account webdav: %v", err)
	}
	if rec.Scope != acc.ID {
		t.Errorf("scope = %q, want account id %q", rec.Scope, acc.ID)
	}
	if rec.ScopeName != acc.Name {
		t.Errorf("scope name = %q, want %q", rec.ScopeName, acc.Name)
	}
	propfindBody := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`
	resp, body := davRequest(t, "PROPFIND", rec.Location+"/", rec.Token, propfindBody, map[string]string{"Depth": "1"}, true)
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND status = %d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "readme.txt") || !strings.Contains(string(body), "Docs") {
		t.Errorf("account root listing missing entries: %s", body)
	}
	resp, body = davRequest(t, "GET", rec.Location+"/readme.txt", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusOK || string(body) != readmeContent {
		t.Fatalf("GET account-scoped file: status=%d body=%q", resp.StatusCode, body)
	}
	resp, body = davRequest(t, "GET", rec.Location+"/Docs/note.txt", rec.Token, "", nil, true)
	if resp.StatusCode != http.StatusOK || string(body) != "note" {
		t.Fatalf("GET account-scoped nested file: status=%d body=%q", resp.StatusCode, body)
	}
	if err := mm.Unmount(testCtx(t), rec.Location); err != nil {
		t.Fatalf("unmount by location: %v", err)
	}
}

func TestAutoFallbackAndValidation(t *testing.T) {
	_, mm, _, _ := testEnv(t)
	ctx := testCtx(t)

	if _, err := mm.Mount(ctx, "no-such-scope", "webdav", ""); err == nil {
		t.Error("expected error for unknown scope")
	}
	if _, err := mm.Mount(ctx, "all", "bogus", ""); err == nil {
		t.Error("expected error for invalid mode")
	}
	if err := fuseAvailable(); err != nil {
		if _, err := mm.Mount(ctx, "all", "fuse", ""); err == nil {
			t.Error("expected clear error mounting fuse in non-skyfuse build")
		} else if !strings.Contains(strings.ToLower(err.Error()), "fuse") {
			t.Errorf("fuse error is not clear: %v", err)
		}
	}

	rec, err := mm.Mount(ctx, "all", "auto", "")
	if err != nil {
		t.Fatalf("auto mount: %v", err)
	}
	if fuseAvailable() != nil && rec.Mode != "webdav" {
		t.Errorf("auto without FUSE support chose mode %q, want webdav", rec.Mode)
	}
	if rec.Mode != "webdav" && rec.Mode != "fuse" {
		t.Errorf("auto chose unexpected mode %q", rec.Mode)
	}
	if err := mm.Unmount(ctx, rec.Location); err != nil {
		t.Fatalf("unmount auto: %v", err)
	}
	if got := mm.List(); len(got) != 0 {
		t.Errorf("List() after unmount = %+v", got)
	}
}

func TestShutdownUnmountsAll(t *testing.T) {
	_, mm, _, _ := testEnv(t)
	rec, err := mm.Mount(testCtx(t), "all", "webdav", "")
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mm.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if got := mm.List(); len(got) != 0 {
		t.Errorf("List() after shutdown = %+v", got)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequest("GET", rec.Location+"/Drive/readme.txt", nil)
	req.SetBasicAuth("skyfiles", rec.Token)
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("request after shutdown succeeded with status %d", resp.StatusCode)
	}
	if _, err := mm.Mount(ctx, "all", "webdav", ""); err == nil {
		t.Error("expected mount after shutdown to fail")
	}
}

// Mounting saves a reusable configuration: unmount keeps it, deleting it
// is refused while live and succeeds once unmounted.
func TestMountConfigLifecycle(t *testing.T) {
	_, mm, acc, _ := testEnv(t)
	ctx := testCtx(t)

	rec, err := mm.Mount(ctx, acc.ID, "webdav", "")
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	if rec.ConfigID == "" {
		t.Fatal("mounted record has no ConfigID")
	}
	cfgs := mm.Configs()
	if len(cfgs) != 1 || cfgs[0].Scope != acc.ID || cfgs[0].ID != rec.ConfigID {
		t.Fatalf("Configs() = %+v, want one for scope %s id %s", cfgs, acc.ID, rec.ConfigID)
	}
	if err := mm.DeleteConfig(ctx, rec.ConfigID); err == nil {
		t.Fatal("DeleteConfig while mounted succeeded, want refusal")
	}

	if err := mm.Unmount(ctx, rec.ID); err != nil {
		t.Fatalf("unmount: %v", err)
	}
	if got := mm.List(); len(got) != 0 {
		t.Fatalf("List() after unmount = %+v", got)
	}
	if got := mm.Configs(); len(got) != 1 {
		t.Fatalf("Configs() after unmount = %+v, want config kept", got)
	}

	rec2, err := mm.StartConfig(ctx, rec.ConfigID)
	if err != nil {
		t.Fatalf("start config: %v", err)
	}
	if rec2.ConfigID != rec.ConfigID || len(mm.List()) != 1 {
		t.Fatalf("remounted record = %+v, want same config live", rec2)
	}
	if err := mm.Unmount(ctx, rec2.ID); err != nil {
		t.Fatalf("unmount 2: %v", err)
	}
	if err := mm.DeleteConfig(ctx, rec.ConfigID); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	if got := mm.Configs(); len(got) != 0 {
		t.Fatalf("Configs() after delete = %+v", got)
	}
	if _, err := mm.StartConfig(ctx, rec.ConfigID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("start deleted config err = %v, want ErrNotFound", err)
	}
}
