package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func openTestStore(t *testing.T) (*Store, paths.Layout) {
	t.Helper()
	t.Setenv("SKYFILES_HOME", t.TempDir())
	layout := paths.New("")
	store, err := Open(layout)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return store, layout
}

func TestAccountsAndCredentialsRoundTrip(t *testing.T) {
	store, layout := openTestStore(t)
	a, err := store.AddAccount("s3", "Studio Archive", "", map[string]string{"bucket": "studio"}, map[string]string{"secretKey": "super-secret-value"})
	if err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	if a.ID == "" || a.Alias != "Studio Archive" {
		t.Fatalf("unexpected account: %+v", a)
	}
	// Second account with the same name gets a unique alias.
	b, err := store.AddAccount("s3", "Studio Archive", "", map[string]string{"bucket": "backup"}, nil)
	if err != nil {
		t.Fatalf("AddAccount second: %v", err)
	}
	if b.Alias != "Studio Archive 2" {
		t.Fatalf("alias = %q, want 'Studio Archive 2'", b.Alias)
	}
	// Secrets are encrypted at rest and never written into config.json.
	vaultBytes, _ := os.ReadFile(filepath.Join(layout.Secrets, "vault.enc"))
	if strings.Contains(string(vaultBytes), "super-secret-value") {
		t.Fatal("secret plaintext found in vault")
	}
	cfgBytes, _ := os.ReadFile(filepath.Join(layout.Config, "config.json"))
	if strings.Contains(string(cfgBytes), "super-secret-value") {
		t.Fatal("secret plaintext found in config.json")
	}
	// Reopen and check decryption.
	reopened, err := Open(layout)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	creds, err := reopened.Credentials(a.ID)
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	if creds["secretKey"] != "super-secret-value" {
		t.Fatalf("secretKey = %q", creds["secretKey"])
	}
	if got := len(reopened.Accounts()); got != 2 {
		t.Fatalf("accounts = %d, want 2", got)
	}
	// Lookup by id, alias and name.
	for _, key := range []string{a.ID, a.Alias, "studio archive"} {
		got, err := reopened.Account(key)
		if err != nil || got.ID != a.ID {
			t.Fatalf("Account(%q) = %+v, %v", key, got, err)
		}
	}
	// Update name + credentials.
	updated, err := reopened.UpdateAccount(a.ID, strPtr("Creative Archive"), nil, map[string]string{"secretKey": "rotated"})
	if err != nil {
		t.Fatalf("UpdateAccount: %v", err)
	}
	if updated.Name != "Creative Archive" || updated.Alias != "Creative Archive" {
		t.Fatalf("updated = %+v", updated)
	}
	creds, _ = reopened.Credentials(a.ID)
	if creds["secretKey"] != "rotated" {
		t.Fatalf("credentials not rotated: %v", creds)
	}
}

func strPtr(s string) *string { return &s }

func TestFavoritesRecentAndRemoval(t *testing.T) {
	store, _ := openTestStore(t)
	a, _ := store.AddAccount("local", "Docs", "", map[string]string{"root": "/tmp"}, nil)
	if added, err := store.AddFavorite("/Docs/Projects"); err != nil || !added {
		t.Fatalf("AddFavorite: %v %v", added, err)
	}
	if added, _ := store.AddFavorite("/Docs/Projects"); added {
		t.Fatal("duplicate favorite accepted")
	}
	if !store.IsFavorite("Docs/Projects/") {
		t.Fatal("favorite lookup failed")
	}
	_ = store.AddRecent("/Docs/a.txt", a.ID, "a.txt", "opened")
	_ = store.AddRecent("/Docs/b.txt", a.ID, "b.txt", "opened")
	_ = store.AddRecent("/Docs/a.txt", a.ID, "a.txt", "opened")
	rec := store.Recent()
	if len(rec) != 2 || rec[0].Name != "a.txt" {
		t.Fatalf("recent = %+v", rec)
	}
	if _, err := store.RemoveAccount(a.ID); err != nil {
		t.Fatalf("RemoveAccount: %v", err)
	}
	if len(store.Favorites()) != 0 || len(store.Recent()) != 0 {
		t.Fatalf("account data not cleaned: fav=%v recent=%v", store.Favorites(), store.Recent())
	}
	if creds, err := store.Credentials(a.ID); err != nil || len(creds) != 0 {
		t.Fatalf("credentials not deleted: %v %v", creds, err)
	}
}

func TestSettingsValidationAndPersistence(t *testing.T) {
	store, layout := openTestStore(t)
	s := store.Settings()
	if s.CacheLimitBytes != DefaultCache || s.ThumbnailLimitBytes != DefaultThumbs || s.HotRetentionDays != DefaultHotDays {
		t.Fatalf("unexpected defaults: %+v", s)
	}
	s.HotRetentionDays = 30
	s.CacheLimitBytes = 5 * GiB
	s.ThumbnailLimitBytes = 512 * 1024 * 1024
	if _, err := store.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	reopened, _ := Open(layout)
	if got := reopened.Settings(); got.HotRetentionDays != 30 || got.CacheLimitBytes != 5*GiB {
		t.Fatalf("settings not persisted: %+v", got)
	}
	bad := s
	bad.ThumbnailLimitBytes = bad.CacheLimitBytes + 1
	if _, err := store.SaveSettings(bad); err == nil {
		t.Fatal("expected thumbnail > cache limit to fail")
	}
	bad = s
	bad.CacheLimitBytes = 0
	if _, err := store.SaveSettings(bad); err == nil {
		t.Fatal("expected zero cache limit to fail")
	}
}

func TestIntegrationManifest(t *testing.T) {
	store, layout := openTestStore(t)
	_ = store.RecordIntegration(model.OSIntegrationEntry{Kind: "desktop-entry", Location: "/tmp/x.desktop"})
	_ = store.RecordIntegration(model.OSIntegrationEntry{Kind: "desktop-entry", Location: "/tmp/x.desktop"})
	if got := len(store.IntegrationEntries()); got != 1 {
		t.Fatalf("manifest entries = %d, want 1", got)
	}
	reopened, _ := Open(layout)
	if got := len(reopened.IntegrationEntries()); got != 1 {
		t.Fatalf("manifest not persisted: %d", got)
	}
}
