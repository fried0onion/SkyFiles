// Package mount implements the in-process mount manager used by skyfilesd:
// FUSE drives (when built with the skyfuse tag) and loopback WebDAV servers.
//
// Mounts live only as long as the daemon process; records are kept in memory
// and dead mounts are reconciled lazily by List/Unmount.
package mount

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/ops"
)

// Manager owns all active mounts created by this daemon process. It is safe
// for concurrent use, lazily reconciles mounts whose serving goroutine has
// exited, and rejects new mounts after Shutdown begins.
type Manager struct {
	engine *ops.Engine

	mu     sync.Mutex
	mounts map[string]*activeMount
	closed bool
}

type activeMount struct {
	record  model.MountRecord
	cancel  context.CancelFunc
	closer  func() error
	scope   string
	done    <-chan struct{}
	cleanup func()
}

// NewManager creates a mount manager backed by engine.
func NewManager(engine *ops.Engine) *Manager {
	return &Manager{
		engine: engine,
		mounts: map[string]*activeMount{},
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// List returns live mount records. Mounts whose serving goroutine has died are
// dropped and cleaned up first.
func (m *Manager) List() []model.MountRecord {
	m.mu.Lock()
	m.reconcileLocked()
	out := make([]model.MountRecord, 0, len(m.mounts))
	for _, am := range m.mounts {
		out = append(out, am.record)
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// reconcileLocked drops mounts that are no longer serving. Cleanup callbacks
// are run after the caller releases the lock by being invoked via defer in the
// wrapper below.
func (m *Manager) reconcileLocked() {
	for id, am := range m.mounts {
		if am.done == nil {
			continue
		}
		select {
		case <-am.done:
			delete(m.mounts, id)
			if am.cancel != nil {
				am.cancel()
			}
			if am.cleanup != nil {
				go am.cleanup()
			}
		default:
		}
	}
}

// Mount creates a new mount for scope using mode ("auto", "fuse" or "webdav").
// For FUSE, target is the mountpoint (empty derives one under the configured
// mount base). WebDAV ignores target and always listens on 127.0.0.1:0 with a
// random Basic-auth token. Auto mode prefers FUSE when compiled in and falls
// back to WebDAV if mounting is unavailable in this environment.
func (m *Manager) Mount(ctx context.Context, scope, mode, target string) (model.MountRecord, error) {
	if m.engine == nil {
		return model.MountRecord{}, errors.New("mount manager has no engine")
	}
	if err := ctx.Err(); err != nil {
		return model.MountRecord{}, err
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "auto", "fuse", "webdav":
	default:
		return model.MountRecord{}, fmt.Errorf("invalid mount mode %q (expected auto, fuse or webdav)", mode)
	}

	resolvedScope, scopeName, err := m.resolveScope(scope)
	if err != nil {
		debuglog.Warnf("mount", "mount resolve scope failed scope=%s mode=%s err=%v", scope, mode, err)
		return model.MountRecord{}, err
	}
	debuglog.Logf("mount", "mount start scope=%s resolvedScope=%s mode=%s target=%s", scope, resolvedScope, mode, target)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return model.MountRecord{}, fmt.Errorf("%w: mount manager is shut down", model.ErrUnavailable)
	}
	m.mu.Unlock()

	var rec model.MountRecord
	switch mode {
	case "fuse":
		rec, err = m.mountFuse(resolvedScope, scopeName, target)
	case "webdav":
		rec, err = m.mountWebDAV(resolvedScope, scopeName)
	case "auto":
		if fuseErr := fuseAvailable(); fuseErr == nil {
			rec, err = m.mountFuse(resolvedScope, scopeName, target)
			if err == nil {
				break
			}
			// FUSE is compiled in but could not be mounted in this
			// environment; fall back to the always-available WebDAV mode.
			debuglog.Logf("mount", "fuse mount failed, falling back to webdav scope=%s err=%v", resolvedScope, err)
			rec, err = m.mountWebDAV(resolvedScope, scopeName)
		} else {
			rec, err = m.mountWebDAV(resolvedScope, scopeName)
		}
	}
	if err != nil {
		debuglog.Warnf("mount", "mount failed scope=%s mode=%s err=%v", resolvedScope, mode, err)
		return model.MountRecord{}, err
	}
	debuglog.Logf("mount", "mount created id=%s scope=%s mode=%s location=%s pid=%d", rec.ID, rec.Scope, rec.Mode, rec.Location, rec.PID)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		// Shutdown raced with Mount; stop the freshly created mount.
		_ = m.stopMount(rec.ID)
		return model.MountRecord{}, fmt.Errorf("%w: mount manager is shut down", model.ErrUnavailable)
	}
	m.mu.Unlock()

	// Persist the setup as a reusable mount configuration (one per scope)
	// so the mount can be restarted later without re-entering settings.
	// A save failure must not fail an otherwise healthy mount.
	if st := m.store(); st != nil {
		target := ""
		if rec.Mode == "fuse" {
			target = rec.Location
		}
		if cfg, err := st.SaveMountConfig(model.MountConfig{
			Scope:     resolvedScope,
			ScopeName: scopeName,
			Mode:      rec.Mode,
			Target:    target,
		}); err == nil {
			rec.ConfigID = cfg.ID
			m.mu.Lock()
			if am := m.mounts[rec.ID]; am != nil {
				am.record.ConfigID = cfg.ID
			}
			m.mu.Unlock()
		} else {
			debuglog.Warnf("mount", "save mount config failed scope=%s err=%v", resolvedScope, err)
		}
	}
	return rec, nil
}

func (m *Manager) store() *config.Store {
	if m.engine == nil {
		return nil
	}
	return m.engine.Store()
}

// Configs returns the saved mount configurations (one per scope).
func (m *Manager) Configs() []model.MountConfig {
	st := m.store()
	if st == nil {
		return []model.MountConfig{}
	}
	return st.MountConfigs()
}

// StartConfig mounts the scope saved in the given mount configuration.
// If that configuration is already live, its record is returned as-is.
func (m *Manager) StartConfig(ctx context.Context, configID string) (model.MountRecord, error) {
	st := m.store()
	if st == nil {
		return model.MountRecord{}, fmt.Errorf("%w: mount manager has no config store", model.ErrUnavailable)
	}
	cfg, ok := st.MountConfig(configID)
	if !ok {
		return model.MountRecord{}, fmt.Errorf("%w: no mount configuration %q", model.ErrNotFound, configID)
	}
	m.mu.Lock()
	m.reconcileLocked()
	for _, am := range m.mounts {
		if am.record.ConfigID == configID {
			rec := am.record
			m.mu.Unlock()
			return rec, nil
		}
	}
	m.mu.Unlock()
	return m.Mount(ctx, cfg.Scope, cfg.Mode, cfg.Target)
}

// EnsureAccountMounted mounts an account unless it is already covered by
// a live mount. Drives are mounted by default: files hydrate on demand, so
// there is no reason to make the user mount a cloud before it works.
func (m *Manager) EnsureAccountMounted(ctx context.Context, accountID string) error {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil
	}
	m.mu.Lock()
	m.reconcileLocked()
	for _, am := range m.mounts {
		if am.scope == accountID {
			m.mu.Unlock()
			return nil
		}
	}
	m.mu.Unlock()
	if st := m.store(); st != nil {
		if cfg, ok := st.MountConfigByScope(accountID); ok {
			_, err := m.StartConfig(ctx, cfg.ID)
			return err
		}
	}
	_, err := m.Mount(ctx, accountID, "auto", "")
	return err
}

// EnsureDefaultMounts restores the default mounted state at startup: one
// mount per cloud. Every saved per-account configuration is started, and
// any account without one gets a fresh mount (and configuration). A legacy
// combined "all" configuration is left dormant — mounts are per cloud.
func (m *Manager) EnsureDefaultMounts(ctx context.Context) {
	st := m.store()
	if st == nil || m.engine == nil {
		return
	}
	liveScopes := map[string]bool{}
	for _, rec := range m.List() {
		liveScopes[rec.Scope] = true
	}
	configured := map[string]bool{}
	for _, cfg := range m.Configs() {
		if cfg.Scope == "all" {
			continue
		}
		configured[cfg.Scope] = true
		if liveScopes[cfg.Scope] {
			continue
		}
		if _, err := m.StartConfig(ctx, cfg.ID); err != nil {
			debuglog.Warnf("mount", "restore mount config failed id=%s scope=%s err=%v", cfg.ID, cfg.Scope, err)
		}
	}
	for _, acc := range st.Accounts() {
		if liveScopes[acc.ID] || configured[acc.ID] {
			continue
		}
		if _, err := m.Mount(ctx, acc.ID, "auto", ""); err != nil {
			debuglog.Warnf("mount", "default mount failed account=%s err=%v", acc.ID, err)
		}
	}
}

// UpdateConfig changes a saved mount configuration's mode/target. It
// refuses while that configuration is mounted — unmount first, like
// DeleteConfig. Mode "auto" keeps the previously resolved mode so a later
// start does not silently flip drivers.
func (m *Manager) UpdateConfig(_ context.Context, configID, mode, target string) (model.MountConfig, error) {
	st := m.store()
	if st == nil {
		return model.MountConfig{}, fmt.Errorf("%w: mount manager has no config store", model.ErrUnavailable)
	}
	cfg, ok := st.MountConfig(configID)
	if !ok {
		return model.MountConfig{}, fmt.Errorf("%w: no mount configuration %q", model.ErrNotFound, configID)
	}
	m.mu.Lock()
	m.reconcileLocked()
	for _, am := range m.mounts {
		if am.record.ConfigID == configID {
			m.mu.Unlock()
			return model.MountConfig{}, fmt.Errorf("%w: unmount %q before editing its mount configuration", model.ErrConflict, am.record.ScopeName)
		}
	}
	m.mu.Unlock()

	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "auto", "":
		// Keep the resolved mode already saved.
		mode = cfg.Mode
	case "fuse", "webdav":
	default:
		return model.MountConfig{}, fmt.Errorf("invalid mount mode %q (expected auto, fuse or webdav)", mode)
	}
	if mode == "webdav" {
		target = ""
	} else if strings.TrimSpace(target) == "" {
		target = cfg.Target
	}
	cfg.Mode = mode
	cfg.Target = target
	saved, err := st.SaveMountConfig(cfg)
	if err != nil {
		return model.MountConfig{}, err
	}
	debuglog.Logf("mount", "mount config updated id=%s scope=%s mode=%s target=%s", saved.ID, saved.Scope, saved.Mode, saved.Target)
	return saved, nil
}

// DeleteConfig removes a saved mount configuration. It refuses while the
// configuration is mounted — unmount first — and never touches cloud files.
func (m *Manager) DeleteConfig(_ context.Context, configID string) error {
	m.mu.Lock()
	m.reconcileLocked()
	for _, am := range m.mounts {
		if am.record.ConfigID == configID || am.record.ID == configID {
			m.mu.Unlock()
			return fmt.Errorf("%w: unmount %q before deleting its mount configuration", model.ErrConflict, am.record.ScopeName)
		}
	}
	m.mu.Unlock()
	st := m.store()
	if st == nil {
		return fmt.Errorf("%w: mount manager has no config store", model.ErrUnavailable)
	}
	deleted, err := st.DeleteMountConfig(configID)
	if err != nil {
		return err
	}
	if !deleted {
		return fmt.Errorf("%w: no mount configuration %q", model.ErrNotFound, configID)
	}
	return nil
}

func (m *Manager) resolveScope(scope string) (resolvedScope, name string, err error) {
	s := strings.TrimSpace(scope)
	if s == "" || strings.EqualFold(s, "all") {
		_, name, err = m.engine.ResolveScope("all")
		if err != nil {
			return "", "", fmt.Errorf("resolve scope %q: %w", s, err)
		}
		if name == "" {
			name = "All clouds"
		}
		return "all", name, nil
	}
	_, name, err = m.engine.ResolveScope(s)
	if err != nil {
		return "", "", fmt.Errorf("unknown mount scope %q: %w", s, err)
	}
	acc, aerr := m.engine.Store().Account(s)
	if aerr != nil {
		// ResolveScope accepted it, so keep the input as the scope key.
		if name == "" {
			name = s
		}
		return s, name, nil
	}
	if name == "" {
		name = acc.Name
	}
	return acc.ID, name, nil
}

// register stores a new active mount. The registration is done after the
// mount is ready so callers never observe a half-started mount.
func (m *Manager) register(am *activeMount) {
	m.mu.Lock()
	m.mounts[am.record.ID] = am
	m.mu.Unlock()
}

func (m *Manager) mountFuse(scope, scopeName, target string) (model.MountRecord, error) {
	if err := fuseAvailable(); err != nil {
		return model.MountRecord{}, err
	}
	mountpoint, createdDir, err := prepareFuseTarget(m.engine, scopeName, target)
	if err != nil {
		return model.MountRecord{}, err
	}
	cleanupDir := func() {
		if createdDir != "" {
			// Only removes an empty directory; never deletes user data.
			_ = os.Remove(createdDir)
		}
	}
	sessionID, err := randomHex(6)
	if err != nil {
		cleanupDir()
		return model.MountRecord{}, err
	}
	closeFn, done, err := startFuse(m.engine, scope, "fuse-"+sessionID, mountpoint)
	if err != nil {
		debuglog.Warnf("mount", "fuse start failed scope=%s target=%s err=%v", scope, mountpoint, err)
		cleanupDir()
		return model.MountRecord{}, err
	}
	id, err := randomHex(8)
	if err != nil {
		_ = closeFn()
		cleanupDir()
		return model.MountRecord{}, err
	}
	rec := model.MountRecord{
		ID:        "mnt_" + id,
		Scope:     scope,
		ScopeName: scopeName,
		Mode:      "fuse",
		Location:  mountpoint,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC(),
		Status:    "mounted",
	}
	am := &activeMount{
		record:  rec,
		cancel:  func() {},
		closer:  closeFn,
		scope:   scope,
		done:    done,
		cleanup: cleanupDir,
	}
	m.register(am)
	return rec, nil
}

func (m *Manager) mountWebDAV(scope, scopeName string) (model.MountRecord, error) {
	token, err := randomHex(16)
	if err != nil {
		return model.MountRecord{}, err
	}
	sessionSuffix, err := randomHex(6)
	if err != nil {
		return model.MountRecord{}, err
	}
	location, cancel, closer, done, err := startWebDAV(m.engine, scope, "webdav-"+sessionSuffix, token)
	if err != nil {
		return model.MountRecord{}, err
	}
	id, err := randomHex(8)
	if err != nil {
		cancel()
		_ = closer()
		return model.MountRecord{}, err
	}
	rec := model.MountRecord{
		ID:        "mnt_" + id,
		Scope:     scope,
		ScopeName: scopeName,
		Mode:      "webdav",
		Location:  location,
		PID:       os.Getpid(),
		Username:  "skyfiles",
		Token:     token,
		StartedAt: time.Now().UTC(),
		Status:    "mounted",
	}
	am := &activeMount{
		record: rec,
		cancel: cancel,
		closer: closer,
		scope:  scope,
		done:   done,
	}
	m.register(am)
	return rec, nil
}

func canonicalLocation(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

// Unmount stops the mount identified by id or location. It waits for the
// mount's closer to finish gracefully or for ctx to expire; cancellation and
// cleanup callbacks always run so a timed-out caller does not leak resources.
func (m *Manager) Unmount(ctx context.Context, idOrLocation string) error {
	key := strings.TrimSpace(idOrLocation)
	if key == "" {
		return errors.New("mount id or location is required")
	}
	m.mu.Lock()
	m.reconcileLocked()
	var am *activeMount
	for id, candidate := range m.mounts {
		if id == key || candidate.record.Location == key ||
			canonicalLocation(candidate.record.Location) == canonicalLocation(key) {
			am = candidate
			delete(m.mounts, id)
			break
		}
	}
	m.mu.Unlock()
	if am == nil {
		debuglog.Warnf("mount", "unmount not found key=%s", idOrLocation)
		return fmt.Errorf("%w: no mount matches %q", model.ErrNotFound, idOrLocation)
	}
	debuglog.Logf("mount", "unmount start id=%s mode=%s location=%s", am.record.ID, am.record.Mode, am.record.Location)
	return m.stopActive(ctx, am)
}

func (m *Manager) stopActive(ctx context.Context, am *activeMount) error {
	var err error
	if am.closer != nil {
		done := make(chan error, 1)
		go func() { done <- am.closer() }()
		select {
		case err = <-done:
		case <-ctx.Done():
			// Force cleanup in the background; report why we stopped waiting.
			go func() { <-done }()
			err = ctx.Err()
		}
	}
	if am.cancel != nil {
		am.cancel()
	}
	if am.cleanup != nil {
		am.cleanup()
	}
	if err != nil {
		debuglog.Warnf("mount", "mount stop failed id=%s mode=%s location=%s err=%v", am.record.ID, am.record.Mode, am.record.Location, err)
	} else {
		debuglog.Logf("mount", "mount stopped id=%s mode=%s location=%s", am.record.ID, am.record.Mode, am.record.Location)
	}
	return err
}

func (m *Manager) stopMount(id string) error {
	m.mu.Lock()
	am := m.mounts[id]
	delete(m.mounts, id)
	m.mu.Unlock()
	if am == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return m.stopActive(ctx, am)
}

// Shutdown unmounts every active mount and prevents new mounts. Each mount is
// stopped through the same graceful-then-force cleanup path as Unmount and all
// errors are joined.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	debuglog.Infof("mount", "mount manager shutdown mounts=%d", len(m.mounts))
	list := make([]*activeMount, 0, len(m.mounts))
	for id, am := range m.mounts {
		list = append(list, am)
		delete(m.mounts, id)
	}
	m.mu.Unlock()
	var errs []error
	for _, am := range list {
		if err := m.stopActive(ctx, am); err != nil {
			errs = append(errs, fmt.Errorf("unmount %s: %w", am.record.ID, err))
		}
	}
	return errors.Join(errs...)
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func sanitizeMountName(name string) string {
	name = strings.TrimSpace(name)
	repl := func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '-'
		}
		if r < 32 {
			return '-'
		}
		return r
	}
	name = strings.Map(repl, name)
	name = strings.Join(strings.Fields(name), " ")
	name = strings.Trim(name, " .-")
	if name == "" {
		name = "SkyFiles"
	}
	if len([]rune(name)) > 64 {
		name = string([]rune(name)[:64])
	}
	return name
}

// prepareFuseTarget validates or derives the FUSE mountpoint. It returns the
// absolute mountpoint and, when it created a new directory, that directory's
// path so it can be removed on unmount if it is still empty.
func prepareFuseTarget(engine *ops.Engine, scopeName, target string) (string, string, error) {
	target = strings.TrimSpace(target)
	if target != "" {
		abs, err := filepath.Abs(expandHome(target))
		if err != nil {
			return "", "", fmt.Errorf("resolve mountpoint: %w", err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				return "", "", fmt.Errorf("mountpoint %s does not exist", abs)
			}
			return "", "", fmt.Errorf("mountpoint %s: %w", abs, err)
		}
		if !st.IsDir() {
			return "", "", fmt.Errorf("mountpoint %s is not a directory", abs)
		}
		empty, err := dirIsEmpty(abs)
		if err != nil {
			return "", "", err
		}
		if !empty {
			return "", "", fmt.Errorf("mountpoint %s is not empty", abs)
		}
		return abs, "", nil
	}

	base := engine.Store().Settings().MountBase
	if strings.TrimSpace(base) == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, "SkyFiles")
		} else {
			base = filepath.Join(engine.Store().Layout().Root, "mounts")
		}
	}
	base = expandHome(base)
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", "", fmt.Errorf("resolve mount base: %w", err)
	}
	mountpoint := filepath.Join(absBase, sanitizeMountName(scopeName))
	if st, err := os.Stat(mountpoint); err == nil {
		if !st.IsDir() {
			return "", "", fmt.Errorf("mountpoint %s exists and is not a directory", mountpoint)
		}
		empty, err := dirIsEmpty(mountpoint)
		if err != nil {
			return "", "", err
		}
		if !empty {
			return "", "", fmt.Errorf("mountpoint %s is not empty", mountpoint)
		}
		return mountpoint, "", nil
	} else if !os.IsNotExist(err) {
		return "", "", fmt.Errorf("mountpoint %s: %w", mountpoint, err)
	}
	if err := os.MkdirAll(mountpoint, 0o755); err != nil {
		return "", "", fmt.Errorf("create mountpoint %s: %w", mountpoint, err)
	}
	return mountpoint, mountpoint, nil
}

func dirIsEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read mountpoint %s: %w", dir, err)
	}
	return len(entries) == 0, nil
}
