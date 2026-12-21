// Package config implements SkyFiles' persistent configuration, encrypted
// credential vault, favorites, recent files and OS-integration manifest.
//
// Every file written by this package lives inside the SkyFiles data root.
package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const (
	configVersion = 1
	// GiB is the number of bytes in one gibibyte, used by cache defaults.
	GiB = int64(1024 * 1024 * 1024)
	// DefaultCache is the default content cache size limit.
	DefaultCache = 10 * GiB
	// DefaultThumbs is the default thumbnail cache size limit.
	DefaultThumbs = 1 * GiB
	// DefaultMinFree is the free-space reserve that cache eviction must leave
	// available on the data-root volume.
	DefaultMinFree = 2 * GiB
	// DefaultHotDays is how many days downloaded content stays hot before
	// becoming eligible for eviction.
	DefaultHotDays = 14
)

// Settings are the user-configurable cache and behaviour settings.
type Settings struct {
	// CacheLimitBytes and ThumbnailLimitBytes bound the content cache and the
	// thumbnail cache inside it; ThumbnailLimitBytes must not exceed the total
	// cache limit.
	CacheLimitBytes     int64 `json:"cacheLimitBytes"`
	ThumbnailLimitBytes int64 `json:"thumbnailLimitBytes"`
	// HotRetentionDays controls how long recently used content remains hot,
	// while MinFreeBytes is the free-space reserve eviction must preserve.
	HotRetentionDays int   `json:"hotRetentionDays"`
	MinFreeBytes     int64 `json:"minFreeBytes"`
	// MountBase is the directory under which virtual drives are mounted.
	MountBase string `json:"mountBase"`
	// Theme is "system", "light" or "dark" for the application window.
	Theme string `json:"theme"`
	// AutoStart controls launch at login.
	AutoStart bool `json:"autoStart"`
	// ThumbnailsEnabled controls local preview generation and
	// ReduceTransparency requests opaque window materials.
	ThumbnailsEnabled  bool `json:"thumbnailsEnabled"`
	ReduceTransparency bool `json:"reduceTransparency"`
	// MountOnlyTray prefers running mounts from the tray without a visible
	// main window.
	MountOnlyTray bool `json:"mountOnlyTray"`
	// VideoPlayerEngine selects playback strategy: auto (OS/WebView with
	// in-app fallback), mpv, or transcode.
	VideoPlayerEngine string `json:"videoPlayerEngine"`
}

type fileData struct {
	Version      int                        `json:"version"`
	Accounts     []model.Account            `json:"accounts"`
	Favorites    []string                   `json:"favorites"`
	Recent       []model.RecentEntry        `json:"recent"`
	Settings     Settings                   `json:"settings"`
	Integr       []model.OSIntegrationEntry `json:"osIntegration"`
	MountConfigs []model.MountConfig        `json:"mountConfigs,omitempty"`
}

type vaultFile struct {
	Version int               `json:"version"`
	Items   map[string]string `json:"items"`
}

// Store is the thread-safe configuration and secret store.
type Store struct {
	layout paths.Layout
	mu     sync.RWMutex
	data   fileData
	vault  vaultFile
	gcm    cipher.AEAD
}

// DefaultSettings returns settings suitable for a new installation.
func DefaultSettings() Settings {
	home, _ := os.UserHomeDir()
	return Settings{
		CacheLimitBytes:     DefaultCache,
		ThumbnailLimitBytes: DefaultThumbs,
		HotRetentionDays:    DefaultHotDays,
		MinFreeBytes:        DefaultMinFree,
		MountBase:           filepath.Join(home, "SkyFiles"),
		Theme:               "system",
		AutoStart:           false,
		ThumbnailsEnabled:   true,
		ReduceTransparency:  false,
		MountOnlyTray:       true,
		VideoPlayerEngine:   "auto",
	}
}

// Open loads (or initializes) the store under layout.
func Open(layout paths.Layout) (*Store, error) {
	if layout.Root == "" {
		layout = paths.New("")
	}
	if err := paths.Ensure(layout); err != nil {
		return nil, err
	}
	s := &Store{layout: layout, data: fileData{Version: configVersion, Settings: DefaultSettings()}, vault: vaultFile{Version: 1, Items: map[string]string{}}}
	if err := s.loadKey(); err != nil {
		return nil, err
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	debuglog.Logf("config", "open root=%s accounts=%d favorites=%d", layout.Root, len(s.data.Accounts), len(s.data.Favorites))
	return s, nil
}

// Layout returns the data root layout used by the store.
func (s *Store) Layout() paths.Layout { return s.layout }

func (s *Store) loadKey() error {
	keyPath := filepath.Join(s.layout.Secrets, "vault.key")
	var key []byte
	if raw, err := os.ReadFile(keyPath); err == nil {
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decErr == nil && len(decoded) == 32 {
			key = decoded
		}
	}
	if key == nil {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		if err := paths.WriteFileAtomic(s.layout, keyPath, []byte(base64.StdEncoding.EncodeToString(key)), 0o600); err != nil {
			return err
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	s.gcm = gcm
	return nil
}

func (s *Store) load() error {
	cfgPath := filepath.Join(s.layout.Config, "config.json")
	if raw, err := os.ReadFile(cfgPath); err == nil {
		var d fileData
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("read config: %w", err)
		}
		defaults := DefaultSettings()
		if d.Settings.CacheLimitBytes <= 0 {
			d.Settings.CacheLimitBytes = defaults.CacheLimitBytes
		}
		if d.Settings.ThumbnailLimitBytes < 0 {
			d.Settings.ThumbnailLimitBytes = defaults.ThumbnailLimitBytes
		}
		if d.Settings.HotRetentionDays < 0 {
			d.Settings.HotRetentionDays = defaults.HotRetentionDays
		}
		if d.Settings.MountBase == "" {
			d.Settings.MountBase = defaults.MountBase
		}
		if d.Settings.Theme == "" {
			d.Settings.Theme = "system"
		}
		if d.Settings.VideoPlayerEngine == "" {
			d.Settings.VideoPlayerEngine = "auto"
		}
		// New fields default to enabled when absent from older config files.
		rawText := string(raw)
		if !strings.Contains(rawText, `"thumbnailsEnabled"`) {
			d.Settings.ThumbnailsEnabled = true
		}
		if !strings.Contains(rawText, `"mountOnlyTray"`) {
			d.Settings.MountOnlyTray = true
		}
		if d.Version == 0 {
			d.Version = configVersion
		}
		if d.Accounts == nil {
			d.Accounts = []model.Account{}
		}
		if d.Favorites == nil {
			d.Favorites = []string{}
		}
		if d.Recent == nil {
			d.Recent = []model.RecentEntry{}
		}
		if d.Integr == nil {
			d.Integr = []model.OSIntegrationEntry{}
		}
		s.data = d
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read config: %w", err)
	}
	vaultPath := filepath.Join(s.layout.Secrets, "vault.enc")
	if raw, err := os.ReadFile(vaultPath); err == nil {
		var v vaultFile
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("read credential vault: %w", err)
		}
		if v.Items == nil {
			v.Items = map[string]string{}
		}
		s.vault = v
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read credential vault: %w", err)
	}
	return nil
}

func (s *Store) saveLocked() error {
	s.data.Version = configVersion
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteFileAtomic(s.layout, filepath.Join(s.layout.Config, "config.json"), raw, 0o600)
}

func (s *Store) saveVaultLocked() error {
	raw, err := json.MarshalIndent(s.vault, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteFileAtomic(s.layout, filepath.Join(s.layout.Secrets, "vault.enc"), raw, 0o600)
}

// ----------------------------------------------------------------- accounts

func sanitizeAlias(name string) string {
	name = strings.TrimSpace(name)
	repl := func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return -1
		}
		if r < 32 {
			return -1
		}
		return r
	}
	name = strings.Map(repl, name)
	name = strings.Join(strings.Fields(name), " ")
	name = strings.Trim(name, " .")
	if name == "" {
		name = "cloud"
	}
	if len([]rune(name)) > 64 {
		name = string([]rune(name)[:64])
	}
	return name
}

func (s *Store) uniqueAliasLocked(desired, excludeID string) string {
	base := sanitizeAlias(desired)
	used := map[string]bool{}
	for _, a := range s.data.Accounts {
		if a.ID != excludeID {
			used[strings.ToLower(a.Alias)] = true
		}
	}
	cand := base
	for i := 2; used[strings.ToLower(cand)]; i++ {
		cand = fmt.Sprintf("%s %d", base, i)
	}
	return cand
}

// Accounts returns a copy of all configured accounts.
func (s *Store) Accounts() []model.Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Account, len(s.data.Accounts))
	for i, a := range s.data.Accounts {
		out[i] = cloneAccount(a)
	}
	return out
}

func cloneAccount(a model.Account) model.Account {
	c := a
	c.Config = map[string]string{}
	for k, v := range a.Config {
		c.Config[k] = v
	}
	return c
}

// Account looks up an account by ID, alias or case-insensitive name.
func (s *Store) Account(idOrAlias string) (model.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accountLocked(idOrAlias)
}

func (s *Store) accountLocked(key string) (model.Account, error) {
	key = strings.TrimSpace(key)
	for _, a := range s.data.Accounts {
		if a.ID == key {
			return cloneAccount(a), nil
		}
	}
	for _, a := range s.data.Accounts {
		if a.Alias == key {
			return cloneAccount(a), nil
		}
	}
	for _, a := range s.data.Accounts {
		if strings.EqualFold(a.Name, key) {
			return cloneAccount(a), nil
		}
	}
	return model.Account{}, fmt.Errorf("%w: account %q", model.ErrNotFound, key)
}

// AddAccount creates an account, encrypts secrets and persists configuration.
func (s *Store) AddAccount(provider, name, alias string, cfg, credentials map[string]string) (model.Account, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.Account{}, errors.New("account name cannot be empty")
	}
	if strings.TrimSpace(provider) == "" {
		return model.Account{}, errors.New("provider is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var idBytes [6]byte
	_, _ = rand.Read(idBytes[:])
	acc := model.Account{
		ID:        "acc_" + hex.EncodeToString(idBytes[:]),
		Provider:  provider,
		Name:      name,
		Alias:     s.uniqueAliasLocked(aliasOr(alias, name), ""),
		Config:    cloneMap(cfg),
		CreatedAt: time.Now().UTC(),
	}
	if len(credentials) > 0 {
		if err := s.setSecretLocked(acc.ID, credentials); err != nil {
			return model.Account{}, err
		}
	}
	s.data.Accounts = append(s.data.Accounts, acc)
	if err := s.saveLocked(); err != nil {
		s.data.Accounts = s.data.Accounts[:len(s.data.Accounts)-1]
		delete(s.vault.Items, acc.ID)
		_ = s.saveVaultLocked()
		return model.Account{}, err
	}
	debuglog.Logf("config", "account added id=%s provider=%s alias=%s configKeys=%d credentialKeys=%d", acc.ID, acc.Provider, acc.Alias, len(cfg), len(credentials))
	return cloneAccount(acc), nil
}

func aliasOr(alias, name string) string {
	if strings.TrimSpace(alias) != "" {
		return alias
	}
	return name
}

func cloneMap(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// UpdateAccount updates name/config/credentials. Nil arguments leave values
// unchanged; credentials, when non-nil, replaces the stored secret map.
func (s *Store) UpdateAccount(id string, name *string, cfg, credentials map[string]string) (model.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.data.Accounts {
		if s.data.Accounts[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		acc, err := s.accountLocked(id)
		if err != nil {
			return model.Account{}, err
		}
		id = acc.ID
		for i := range s.data.Accounts {
			if s.data.Accounts[i].ID == id {
				idx = i
				break
			}
		}
	}
	prev := cloneAccount(s.data.Accounts[idx])
	acc := &s.data.Accounts[idx]
	if name != nil {
		clean := strings.TrimSpace(*name)
		if clean == "" {
			return model.Account{}, errors.New("account name cannot be empty")
		}
		acc.Name = clean
		acc.Alias = s.uniqueAliasLocked(clean, acc.ID)
	}
	if cfg != nil {
		acc.Config = cloneMap(cfg)
	}
	prevVault, hadPrevVault := s.vault.Items[acc.ID]
	restoreVault := func() {
		if credentials == nil {
			return
		}
		if hadPrevVault {
			s.vault.Items[acc.ID] = prevVault
		} else {
			delete(s.vault.Items, acc.ID)
		}
		_ = s.saveVaultLocked()
	}
	if credentials != nil {
		if err := s.setSecretLocked(acc.ID, credentials); err != nil {
			restoreVault()
			return model.Account{}, err
		}
	}
	if err := s.saveLocked(); err != nil {
		s.data.Accounts[idx] = prev
		// Keep account metadata and vault entries transactional: if the config
		// write failed, restore the previous credential entry as well.
		restoreVault()
		return model.Account{}, err
	}
	debuglog.Logf("config", "account updated id=%s provider=%s alias=%s nameChanged=%t configProvided=%t credentialsProvided=%t", acc.ID, acc.Provider, acc.Alias, name != nil, cfg != nil, credentials != nil)
	return cloneAccount(*acc), nil
}

// RemoveAccount deletes an account, its credentials and its favorites/recent.
func (s *Store) RemoveAccount(id string) (model.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, err := s.accountLocked(id)
	if err != nil {
		return model.Account{}, err
	}
	out := make([]model.Account, 0, len(s.data.Accounts))
	for _, a := range s.data.Accounts {
		if a.ID != acc.ID {
			out = append(out, a)
		}
	}
	s.data.Accounts = out
	prefix := acc.Alias + "/"
	favs := s.data.Favorites[:0]
	for _, f := range s.data.Favorites {
		if !strings.HasPrefix(strings.TrimPrefix(f, "/"), prefix) {
			favs = append(favs, f)
		}
	}
	s.data.Favorites = favs
	rec := s.data.Recent[:0]
	for _, r := range s.data.Recent {
		if r.AccountID != acc.ID {
			rec = append(rec, r)
		}
	}
	s.data.Recent = rec
	delete(s.vault.Items, acc.ID)
	if err := s.saveLocked(); err != nil {
		return model.Account{}, err
	}
	_ = s.saveVaultLocked()
	debuglog.Logf("config", "account removed id=%s provider=%s alias=%s vaultDeleted=true", acc.ID, acc.Provider, acc.Alias)
	return acc, nil
}

// ------------------------------------------------------------------ secrets

func (s *Store) setSecretLocked(accountID string, values map[string]string) error {
	clean := map[string]string{}
	for k, v := range values {
		if v != "" {
			clean[k] = v
		}
	}
	plain, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	nonce := make([]byte, s.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := s.gcm.Seal(nonce, nonce, plain, []byte(accountID))
	s.vault.Items[accountID] = base64.StdEncoding.EncodeToString(sealed)
	return s.saveVaultLocked()
}

// Credentials decrypts and returns the secret fields of an account.
func (s *Store) Credentials(accountID string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.credentialsLocked(accountID)
}

func (s *Store) credentialsLocked(accountID string) (map[string]string, error) {
	enc, ok := s.vault.Items[accountID]
	if !ok {
		return map[string]string{}, nil
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, fmt.Errorf("decode credentials: %w", err)
	}
	ns := s.gcm.NonceSize()
	if len(raw) < ns {
		return nil, errors.New("credential vault entry is corrupt")
	}
	plain, err := s.gcm.Open(nil, raw[:ns], raw[ns:], []byte(accountID))
	if err != nil {
		return nil, fmt.Errorf("decrypt credentials: %w", err)
	}
	out := map[string]string{}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("decode credentials: %w", err)
	}
	return out, nil
}

// SetCredentials replaces the stored secrets for an account.
func (s *Store) SetCredentials(accountID string, values map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.accountLocked(accountID); err != nil {
		return err
	}
	if err := s.setSecretLocked(accountID, values); err != nil {
		return err
	}
	debuglog.Logf("config", "vault updated account=%s credentialKeys=%d", accountID, len(values))
	return nil
}

// ----------------------------------------------------------------- settings

// Settings returns a copy of the current settings.
func (s *Store) Settings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Settings
}

// SaveSettings validates and persists settings.
func (s *Store) SaveSettings(in Settings) (Settings, error) {
	if in.CacheLimitBytes <= 0 {
		return Settings{}, errors.New("cache limit must be greater than zero")
	}
	if in.ThumbnailLimitBytes < 0 {
		return Settings{}, errors.New("thumbnail limit cannot be negative")
	}
	if in.ThumbnailLimitBytes > in.CacheLimitBytes {
		return Settings{}, errors.New("thumbnail limit cannot exceed total cache limit")
	}
	if in.HotRetentionDays < 0 || in.HotRetentionDays > 3650 {
		return Settings{}, errors.New("hot retention days must be between 0 and 3650")
	}
	if in.MinFreeBytes < 0 {
		return Settings{}, errors.New("minimum free space cannot be negative")
	}
	if strings.TrimSpace(in.MountBase) == "" {
		return Settings{}, errors.New("mount base directory cannot be empty")
	}
	switch in.Theme {
	case "", "system", "light", "dark":
	default:
		return Settings{}, errors.New("theme must be system, light or dark")
	}
	if in.Theme == "" {
		in.Theme = "system"
	}
	switch in.VideoPlayerEngine {
	case "", "auto", "mpv", "transcode":
		if in.VideoPlayerEngine == "" {
			in.VideoPlayerEngine = "auto"
		}
	default:
		return Settings{}, errors.New("video player engine must be auto, mpv or transcode")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.data.Settings
	s.data.Settings = in
	if err := s.saveLocked(); err != nil {
		s.data.Settings = prev
		return Settings{}, err
	}
	debuglog.Logf("config", "settings saved cacheLimitBytes=%d thumbnailLimitBytes=%d hotRetentionDays=%d minFreeBytes=%d theme=%s engine=%s thumbnailsEnabled=%t autoStart=%t", in.CacheLimitBytes, in.ThumbnailLimitBytes, in.HotRetentionDays, in.MinFreeBytes, in.Theme, in.VideoPlayerEngine, in.ThumbnailsEnabled, in.AutoStart)
	return in, nil
}

// ResetDaemonToken generates a fresh random 256-bit hex token for the
// daemon/client pair. It is not persisted; the caller writes it into
// runtime/daemon.json for each daemon run.
func (s *Store) ResetDaemonToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b[:])
	debuglog.Logf("config", "daemon token reset")
	return tok, nil
}

// --------------------------------------------------------- favorites/recent

// Favorites returns configured favorite unified paths.
func (s *Store) Favorites() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.data.Favorites...)
}

// AddFavorite adds a favorite; returns false when already present.
func (s *Store) AddFavorite(path string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path = cleanVfs(path)
	for _, f := range s.data.Favorites {
		if f == path {
			return false, nil
		}
	}
	s.data.Favorites = append(s.data.Favorites, path)
	sort.Strings(s.data.Favorites)
	err := s.saveLocked()
	if err == nil {
		debuglog.Logf("config", "favorite added path=%s", path)
	}
	return true, err
}

// RemoveFavorite removes a favorite; returns false when it was not present.
func (s *Store) RemoveFavorite(path string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path = cleanVfs(path)
	for i, f := range s.data.Favorites {
		if f == path {
			s.data.Favorites = append(s.data.Favorites[:i], s.data.Favorites[i+1:]...)
			err := s.saveLocked()
			if err == nil {
				debuglog.Logf("config", "favorite removed path=%s", path)
			}
			return true, err
		}
	}
	return false, nil
}

// IsFavorite reports whether path is a favorite.
func (s *Store) IsFavorite(path string) bool {
	path = cleanVfs(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.data.Favorites {
		if f == path {
			return true
		}
	}
	return false
}

// ----------------------------------------------------------------- mount configs

// MountConfigs returns a copy of all saved mount configurations.
func (s *Store) MountConfigs() []model.MountConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]model.MountConfig(nil), s.data.MountConfigs...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// MountConfig returns the saved mount configuration with the given ID.
func (s *Store) MountConfig(id string) (model.MountConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.data.MountConfigs {
		if c.ID == id {
			return c, true
		}
	}
	return model.MountConfig{}, false
}

// MountConfigByScope returns the saved mount configuration for a scope
// ("all" or an account ID), if any.
func (s *Store) MountConfigByScope(scope string) (model.MountConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.data.MountConfigs {
		if c.Scope == scope {
			return c, true
		}
	}
	return model.MountConfig{}, false
}

// SaveMountConfig upserts the saved mount configuration for cfg.Scope
// (one config per scope), preserving its ID and creation time on update.
func (s *Store) SaveMountConfig(cfg model.MountConfig) (model.MountConfig, error) {
	cfg.Scope = strings.TrimSpace(cfg.Scope)
	if cfg.Scope == "" {
		return model.MountConfig{}, errors.New("mount config scope cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i := range s.data.MountConfigs {
		if s.data.MountConfigs[i].Scope == cfg.Scope {
			cfg.ID = s.data.MountConfigs[i].ID
			cfg.CreatedAt = s.data.MountConfigs[i].CreatedAt
			cfg.UpdatedAt = now
			s.data.MountConfigs[i] = cfg
			if err := s.saveLocked(); err != nil {
				return model.MountConfig{}, err
			}
			return cfg, nil
		}
	}
	if cfg.ID == "" {
		var idBytes [6]byte
		_, _ = rand.Read(idBytes[:])
		cfg.ID = "mntcfg_" + hex.EncodeToString(idBytes[:])
	}
	cfg.CreatedAt = now
	cfg.UpdatedAt = now
	s.data.MountConfigs = append(s.data.MountConfigs, cfg)
	if err := s.saveLocked(); err != nil {
		s.data.MountConfigs = s.data.MountConfigs[:len(s.data.MountConfigs)-1]
		return model.MountConfig{}, err
	}
	debuglog.Logf("config", "mount config saved id=%s scope=%s mode=%s", cfg.ID, cfg.Scope, cfg.Mode)
	return cfg, nil
}

// DeleteMountConfig permanently removes a saved mount configuration. It
// only touches local configuration — never the cloud files it pointed at.
func (s *Store) DeleteMountConfig(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.data.MountConfigs {
		if c.ID == id {
			s.data.MountConfigs = append(s.data.MountConfigs[:i], s.data.MountConfigs[i+1:]...)
			if err := s.saveLocked(); err != nil {
				return false, err
			}
			debuglog.Logf("config", "mount config deleted id=%s scope=%s", c.ID, c.Scope)
			return true, nil
		}
	}
	return false, nil
}

// Recent returns recently opened entries, newest first.
func (s *Store) Recent() []model.RecentEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]model.RecentEntry(nil), s.data.Recent...)
}

// AddRecent records a recent action, de-duplicating by account/path.
func (s *Store) AddRecent(path, accountID, name, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path = cleanVfs(path)
	out := make([]model.RecentEntry, 0, len(s.data.Recent)+1)
	out = append(out, model.RecentEntry{Path: path, AccountID: accountID, Name: name, Action: action, At: time.Now().UTC()})
	for _, r := range s.data.Recent {
		if r.Path == path && r.AccountID == accountID {
			continue
		}
		out = append(out, r)
		if len(out) >= 40 {
			break
		}
	}
	s.data.Recent = out
	err := s.saveLocked()
	if err == nil {
		debuglog.Logf("config", "recent added path=%s account=%s action=%s", path, accountID, action)
	}
	return err
}

// ClearRecent removes all recent entries.
func (s *Store) ClearRecent() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Recent = []model.RecentEntry{}
	err := s.saveLocked()
	if err == nil {
		debuglog.Logf("config", "recent cleared")
	}
	return err
}

func cleanVfs(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

// ------------------------------------------------------- OS integration log

// RecordIntegration records an external OS side effect once (deduplicated).
func (s *Store) RecordIntegration(e model.OSIntegrationEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.data.Integr {
		if x.Kind == e.Kind && x.Location == e.Location {
			return nil
		}
	}
	s.data.Integr = append(s.data.Integr, e)
	return s.saveLocked()
}

// IntegrationEntries lists recorded external OS side effects.
func (s *Store) IntegrationEntries() []model.OSIntegrationEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]model.OSIntegrationEntry(nil), s.data.Integr...)
}

// ClearIntegration forgets all recorded OS integration entries.
func (s *Store) ClearIntegration() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Integr = []model.OSIntegrationEntry{}
	return s.saveLocked()
}
