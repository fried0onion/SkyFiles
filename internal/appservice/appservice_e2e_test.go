package appservice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

// TestServiceCallEndToEnd exercises the real Wails bridge method against a
// freshly spawned skyfilesd process: bootstrap → add demo cloud → list →
// upload → download → cleanup.
func TestServiceCallEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping daemon process test in short mode")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available to build skyfilesd")
	}
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	bin := filepath.Join(t.TempDir(), "skyfilesd")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "github.com/fried0onion/SkyFiles/cmd/skyfilesd")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build skyfilesd: %v\n%s", err, out)
	}
	t.Setenv("SKYFILES_DAEMON_BIN", bin)
	layout := paths.New(root)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = daemon.Stop(ctx, layout)
	})
	svc := New(layout)
	call := func(method, args string) (bool, json.RawMessage, *apiError) {
		t.Helper()
		ok, result, apiErr := decodeEnvelope(t, svc.Call(method, args))
		return ok, result, apiErr
	}

	ok, result, apiErr := call("bootstrap", "{}")
	if !ok || apiErr != nil {
		t.Fatalf("bootstrap: %+v", apiErr)
	}
	var boot struct {
		SessionID string `json:"sessionId"`
		Platform  struct {
			Skin string `json:"skin"`
		} `json:"platform"`
		ProviderSpecs []struct {
			ID string `json:"id"`
		} `json:"providerSpecs"`
	}
	_ = json.Unmarshal(result, &boot)
	if boot.SessionID == "" || boot.Platform.Skin == "" || len(boot.ProviderSpecs) < 5 {
		t.Fatalf("bootstrap payload incomplete: %s", result)
	}

	ok, result, apiErr = call("accounts.add", `{"provider":"demo","name":"Demo cloud","alias":"Demo","config":{},"credentials":{}}`)
	if !ok || apiErr != nil {
		t.Fatalf("accounts.add: %+v", apiErr)
	}
	var account struct {
		ID    string `json:"id"`
		Alias string `json:"alias"`
	}
	_ = json.Unmarshal(result, &account)
	if account.ID == "" || account.Alias != "Demo" {
		t.Fatalf("account = %s", result)
	}

	ok, result, apiErr = call("files.list", `{"path":"/Demo"}`)
	if !ok || apiErr != nil {
		t.Fatalf("files.list: %+v", apiErr)
	}
	var files []struct {
		Name  string `json:"name"`
		IsDir bool   `json:"isDir"`
	}
	_ = json.Unmarshal(result, &files)
	if len(files) == 0 {
		t.Fatal("demo cloud listing is empty")
	}

	payload := base64.StdEncoding.EncodeToString([]byte("bridge upload"))
	ok, result, apiErr = call("files.upload", `{"path":"/Demo/Documents/bridge.txt","data":"`+payload+`","overwrite":true}`)
	if !ok || apiErr != nil {
		t.Fatalf("files.upload: %+v", apiErr)
	}
	ok, result, apiErr = call("files.download", `{"path":"/Demo/Documents/bridge.txt"}`)
	if !ok || apiErr != nil {
		t.Fatalf("files.download: %+v", apiErr)
	}
	var dl struct {
		Data string `json:"data"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(result, &dl)
	got, _ := base64.StdEncoding.DecodeString(dl.Data)
	if string(got) != "bridge upload" || dl.Name != "bridge.txt" {
		t.Fatalf("download = %q %q", got, dl.Name)
	}

	// Account removal + daemon stop.
	ok, _, apiErr = call("accounts.remove", `{"id":"`+account.ID+`"}`)
	if !ok || apiErr != nil {
		t.Fatalf("accounts.remove: %+v", apiErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := daemon.Stop(ctx, layout); err != nil {
		t.Fatalf("stop daemon: %v", err)
	}
}
