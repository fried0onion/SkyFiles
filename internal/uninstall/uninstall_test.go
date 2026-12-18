package uninstall

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func setupRoot(t *testing.T) (paths.Layout, *config.Store) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	store, err := config.Open(layout)
	if err != nil {
		t.Fatal(err)
	}
	// Populate every data class.
	write := func(p string, size int) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(layout.Content, "blob"), 100)
	write(filepath.Join(layout.Thumbs, "thumb.webp"), 50)
	write(filepath.Join(layout.Logs, "daemon.log"), 20)
	write(filepath.Join(layout.Tmp, "scratch"), 10)
	write(filepath.Join(layout.Updates, "update.zip"), 30)
	return layout, store
}

func TestPlanEverythingAndKeepModes(t *testing.T) {
	layout, store := setupRoot(t)
	acc, err := store.AddAccount("local", "Docs", "", map[string]string{"root": t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = acc
	plan, err := BuildPlan(layout, ModeEverything)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if plan.ReclaimSize < 210 || plan.Root != layout.Root {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	actions := map[string]string{}
	for _, it := range plan.Items {
		actions[it.Name] = it.Action
	}
	for _, name := range []string{"cache", "config", "secrets", "state", "logs", "tmp", "updates", "runtime"} {
		if actions[name] != "delete" {
			t.Errorf("everything mode: %s action = %q, want delete", name, actions[name])
		}
	}

	keep, err := BuildPlan(layout, ModeKeepSettings)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range keep.Items {
		want := "delete"
		switch it.Name {
		case "config", "secrets", "state":
			want = "keep"
		}
		if it.Action != want {
			t.Errorf("keep-settings: %s action = %q, want %q", it.Name, it.Action, want)
		}
	}
	keepData, _ := BuildPlan(layout, ModeKeepData)
	for _, it := range keepData.Items {
		if it.Action != "keep" {
			t.Errorf("keep-data: %s action = %q", it.Name, it.Action)
		}
	}
}

func TestExecuteEverythingRemovesRoot(t *testing.T) {
	layout, store := setupRoot(t)
	_, _ = store.AddAccount("local", "Docs", "", map[string]string{"root": t.TempDir()}, nil)
	res, err := Execute(context.Background(), layout, ModeEverything, false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.RemovedRoot || res.FreedBytes < 210 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(layout.Root); !os.IsNotExist(err) {
		t.Fatalf("data root still exists: %v", err)
	}
}

func TestExecuteKeepSettingsPreservesAccountsAndSecrets(t *testing.T) {
	layout, store := setupRoot(t)
	acc, _ := store.AddAccount("s3", "Archive", "", map[string]string{"bucket": "b"}, map[string]string{"secretKey": "s3cr3t"})
	res, err := Execute(context.Background(), layout, ModeKeepSettings, false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.RemovedRoot {
		t.Fatal("root should be kept")
	}
	if _, err := os.Stat(filepath.Join(layout.Content, "blob")); !os.IsNotExist(err) {
		t.Fatal("cache should be removed")
	}
	if _, err := os.Stat(filepath.Join(layout.Thumbs, "thumb.webp")); !os.IsNotExist(err) {
		t.Fatal("thumbnails should be removed")
	}
	reopened, err := config.Open(layout)
	if err != nil {
		t.Fatalf("config should survive: %v", err)
	}
	if _, err := reopened.Account(acc.ID); err != nil {
		t.Fatalf("account lost: %v", err)
	}
	creds, _ := reopened.Credentials(acc.ID)
	if creds["secretKey"] != "s3cr3t" {
		t.Fatalf("credentials lost: %v", creds)
	}
}

func TestDirtyStagingBlocksDeletionUnlessForced(t *testing.T) {
	layout, store := setupRoot(t)
	acc, _ := store.AddAccount("local", "Docs", "", map[string]string{"root": t.TempDir()}, nil)
	if err := os.MkdirAll(layout.Staging, 0o700); err != nil {
		t.Fatal(err)
	}
	info := model.StagingInfo{ID: "stg_1", AccountID: acc.ID, Path: "/important.docx", Size: 42, ModifiedAt: time.Now().UTC()}
	raw, _ := json.Marshal(info)
	if err := os.WriteFile(filepath.Join(layout.Staging, "stg_1.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), layout, ModeEverything, false)
	if !errors.Is(err, ErrDirtyStaging) {
		t.Fatalf("expected ErrDirtyStaging, got %v", err)
	}
	var dirty *DirtyStagingError
	if !errors.As(err, &dirty) || len(dirty.Files) != 1 || dirty.Files[0].Path != "/Docs/important.docx" {
		t.Fatalf("unexpected dirty files: %+v (%v)", dirty, err)
	}
	if _, statErr := os.Stat(layout.Root); statErr != nil {
		t.Fatal("root must not be removed when blocked")
	}
	// Keep-data mode never deletes staging, so it is allowed without force.
	if _, err := Execute(context.Background(), layout, ModeKeepData, false); err != nil {
		t.Fatalf("keep-data should be allowed: %v", err)
	}
	// Force discards staging and removes everything.
	res, err := Execute(context.Background(), layout, ModeEverything, true)
	if err != nil || !res.RemovedRoot {
		t.Fatalf("forced execute: %+v, %v", res, err)
	}
}

func TestIntegrationEntriesAreRemoved(t *testing.T) {
	layout, store := setupRoot(t)
	// Prepare integration entries before opening store, so it persists them.
	_ = store.RecordIntegration(model.OSIntegrationEntry{Kind: "desktop-entry", Location: filepath.Join(t.TempDir(), "skyfiles.desktop")})
	entries := store.IntegrationEntries()
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	if err := os.WriteFile(entries[0].Location, []byte("[Desktop Entry]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Execute(context.Background(), layout, ModeKeepData, false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if _, err := os.Stat(entries[0].Location); !os.IsNotExist(err) {
		t.Fatal("integration file should be removed")
	}
	if len(res.RemovedIntegration) != 1 {
		t.Fatalf("removedIntegration = %v", res.RemovedIntegration)
	}
	reopened, err := config.Open(layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.IntegrationEntries()) != 0 {
		t.Fatalf("manifest not cleared: %v", reopened.IntegrationEntries())
	}
}

func TestValidateDataRootRejectsDangerousRoots(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home dir")
	}
	dangerous := []string{"/", home, filepath.Dir(home)}
	for _, root := range dangerous {
		if err := validateDataRoot(root); err == nil {
			t.Errorf("validateDataRoot(%q) = nil, want refusal", root)
		}
		if _, err := BuildPlan(paths.New(root), ModeEverything); err == nil {
			t.Errorf("BuildPlan(%q) = nil error, want refusal", root)
		}
	}
	// A dedicated subdirectory of a temp dir (and of home) is fine.
	if err := validateDataRoot(filepath.Join(t.TempDir(), "skyfiles-data")); err != nil {
		t.Errorf("dedicated temp root refused: %v", err)
	}
	if err := validateDataRoot(filepath.Join(home, ".local", "share", "skyfiles")); err != nil {
		t.Errorf("default-style home data root refused: %v", err)
	}
}

func TestValidateIntegrationLocationRejectsArbitraryFiles(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home dir")
	}
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(sshDir, "skyfiles-id-testkey")) })
	sshFile := filepath.Join(sshDir, "skyfiles-id-testkey")
	if err := os.WriteFile(sshFile, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateIntegrationLocation(sshFile); err == nil {
		t.Fatal("file inside ~/.ssh must be refused even with a matching basename")
	}
	plain := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateIntegrationLocation(plain); err == nil {
		t.Fatal("arbitrary non-integration file must be refused")
	}
	desktop := filepath.Join(t.TempDir(), "skyfiles.desktop")
	if err := os.WriteFile(desktop, []byte("[Desktop Entry]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateIntegrationLocation(desktop); err != nil {
		t.Fatalf("desktop entry refused: %v", err)
	}
}
