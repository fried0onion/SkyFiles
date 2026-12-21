// Package ops is SkyFiles' operation layer: it combines the unified VFS,
// cross-surface lease manager, local cache and media service behind one
// thread-safe API used by the daemon, mounts and UI.
package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/activity"
	"github.com/fried0onion/SkyFiles/internal/cache"
	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/locks"
	"github.com/fried0onion/SkyFiles/internal/media"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/transfer"
	"github.com/fried0onion/SkyFiles/internal/vfs"
)

// Engine is the combined operation layer. It coordinates the unified VFS,
// cross-surface lease manager, local cache, media service and transfer manager
// behind one API, and tracks open file handles plus pending upload sessions.
type Engine struct {
	store     *config.Store
	layout    paths.Layout
	vfs       *vfs.Vfs
	locks     *locks.Manager
	cache     *cache.Manager
	media     *media.Service
	activity  *activity.Tracker
	transfers *transfer.Manager

	mu      sync.Mutex
	handles map[string]*handleState

	uploadMu           sync.Mutex
	uploadLeases       map[string]string // transfer upload session id -> lease id
	uploadExpectedETag map[string]string // transfer upload session id -> expected remote ETag
	uploadActivity     map[string]string // transfer upload session id -> activity record id

	thumbMu        sync.Mutex
	thumbsInflight map[string]*thumbCall

	ctlMu    sync.Mutex
	controls map[string]*transferControl // activity transfer id -> pause/cancel handle
}

// New builds an Engine around the configuration store. Accounts are not
// added automatically.
func New(store *config.Store) (*Engine, error) {
	if store == nil {
		return nil, errors.New("ops: nil store")
	}
	layout := store.Layout()
	settings := store.Settings()
	cacheMgr, err := cache.NewManager(layout, cache.Limits{
		ContentBytes:      settings.CacheLimitBytes,
		ThumbnailBytes:    settings.ThumbnailLimitBytes,
		MinFreeBytes:      settings.MinFreeBytes,
		HotRetentionDays:  settings.HotRetentionDays,
		ThumbnailsEnabled: settings.ThumbnailsEnabled,
	})
	if err != nil {
		return nil, err
	}
	act, err := activity.NewTracker(layout, 0)
	if err != nil {
		return nil, err
	}
	tm, err := transfer.NewManager(layout)
	if err != nil {
		return nil, err
	}
	debuglog.Logf("ops", "engine created root=%s accounts=%d cacheLimitBytes=%d", layout.Root, len(store.Accounts()), settings.CacheLimitBytes)
	return &Engine{
		store:              store,
		layout:             layout,
		vfs:                vfs.Open(store),
		locks:              locks.NewManager(),
		cache:              cacheMgr,
		media:              media.New(layout),
		activity:           act,
		transfers:          tm,
		handles:            map[string]*handleState{},
		uploadLeases:       map[string]string{},
		uploadExpectedETag: map[string]string{},
		uploadActivity:     map[string]string{},
		thumbsInflight:     map[string]*thumbCall{},
		controls:           map[string]*transferControl{},
	}, nil
}

// Store returns the underlying configuration store.
func (e *Engine) Store() *config.Store { return e.store }

// Vfs returns the unified virtual filesystem.
func (e *Engine) Vfs() *vfs.Vfs { return e.vfs }

// Locks returns the lease manager.
func (e *Engine) Locks() *locks.Manager { return e.locks }

// Cache returns the content/thumbnail cache manager.
func (e *Engine) Cache() *cache.Manager { return e.cache }

// Media returns the thumbnail/media service.
func (e *Engine) Media() *media.Service { return e.media }

// Activity returns the transfer progress/history tracker.
func (e *Engine) Activity() *activity.Tracker { return e.activity }

// Transfers returns the resumable transfer manager (downloads, staged uploads,
// chunked upload sessions).
func (e *Engine) Transfers() *transfer.Manager { return e.transfers }

// Reload drops cached provider instances after account/settings changes and
// refreshes cache limits from settings.
func (e *Engine) Reload() {
	debuglog.Logf("ops", "engine reload accounts=%d", len(e.store.Accounts()))
	e.vfs.Reload()
	settings := e.store.Settings()
	e.cache.SetLimits(cache.Limits{
		ContentBytes:      settings.CacheLimitBytes,
		ThumbnailBytes:    settings.ThumbnailLimitBytes,
		MinFreeBytes:      settings.MinFreeBytes,
		HotRetentionDays:  settings.HotRetentionDays,
		ThumbnailsEnabled: settings.ThumbnailsEnabled,
	})
}

// Close tries to flush dirty handles, releases all handles/leases and closes
// the VFS and cache. Dirty staging left by a failed flush is kept for crash
// recovery rather than discarded.
func (e *Engine) Close() error {
	e.mu.Lock()
	ids := make([]string, 0, len(e.handles))
	for id := range e.handles {
		ids = append(ids, id)
	}
	e.mu.Unlock()

	var errs []error
	for _, id := range ids {
		if err := e.CloseHandle(context.Background(), id); err != nil {
			errs = append(errs, err)
			// Force-release the handle but keep any dirty staging file intact.
			e.mu.Lock()
			if h, ok := e.handles[id]; ok {
				if h.file != nil {
					_ = h.file.Close()
					h.file = nil
				}
				_ = e.locks.Release(h.LeaseID)
				delete(e.handles, id)
			}
			e.mu.Unlock()
		}
	}
	debuglog.Logf("ops", "engine closing handles=%d", len(ids))
	e.vfs.Close()
	if err := e.cache.Close(); err != nil {
		errs = append(errs, err)
	}
	if e.activity != nil {
		if err := e.activity.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// List returns children of a unified path.
func (e *Engine) List(ctx context.Context, path string) ([]model.RemoteFile, error) {
	return e.vfs.List(ctx, path)
}

// Stat returns metadata for a unified path.
func (e *Engine) Stat(ctx context.Context, path string) (model.RemoteFile, error) {
	return e.vfs.Stat(ctx, path)
}

// Search searches files under path.
func (e *Engine) Search(ctx context.Context, path, query string, limit int) ([]model.RemoteFile, error) {
	return e.vfs.Search(ctx, path, query, limit)
}

// CacheStats returns current cache usage and limits.
func (e *Engine) CacheStats(ctx context.Context) (model.CacheStats, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return model.CacheStats{}, err
		}
	}
	return e.cache.Stats(time.Now()), nil
}

// ClearCache clears cached data by kind ("content", "thumbs", "all").
func (e *Engine) ClearCache(kind string) error {
	err := e.cache.Clear(kind)
	if err != nil {
		debuglog.Warnf("cache", "clear failed kind=%s err=%v", kind, err)
	} else {
		debuglog.Logf("cache", "clear kind=%s", kind)
	}
	return err
}

// RecoverStaging lists dirty staging entries discovered from the cache. Paths
// are mapped to unified VFS paths and sorted newest first.
func (e *Engine) RecoverStaging() []model.RecoveryFile {
	list := e.cache.ListStaging()
	accounts := map[string]model.Account{}
	for _, a := range e.store.Accounts() {
		accounts[a.ID] = a
	}
	out := make([]model.RecoveryFile, 0, len(list))
	for _, st := range list {
		path := model.NormalizePath(st.Path)
		if strings.TrimSpace(st.Path) == "" {
			if acc, ok := accounts[st.AccountID]; ok && acc.Alias != "" {
				path = "/" + acc.Alias
			} else {
				path = "/"
			}
		} else if acc, ok := accounts[st.AccountID]; ok && acc.Alias != "" {
			prefix := "/" + acc.Alias
			if path != prefix && !strings.HasPrefix(path, prefix+"/") {
				// Some staging records may only store a remote-relative path.
				path = model.NormalizePath(prefix + "/" + strings.TrimPrefix(path, "/"))
			}
		} else if st.AccountID != "" {
			// Account was removed; keep a best-effort synthetic unified path.
			if path == "/" {
				path = "/?"
			} else if !strings.HasPrefix(path, "/?/") && !hasKnownAliasPrefix(path, accounts) {
				path = model.NormalizePath("/?" + "/" + strings.TrimPrefix(path, "/"))
			}
		}
		out = append(out, model.RecoveryFile{
			Path:       path,
			Size:       st.Size,
			ModifiedAt: st.ModifiedAt,
			StagingID:  st.ID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ModifiedAt.Equal(out[j].ModifiedAt) {
			return out[i].ModifiedAt.After(out[j].ModifiedAt)
		}
		return out[i].StagingID < out[j].StagingID
	})
	return out
}

func hasKnownAliasPrefix(path string, accounts map[string]model.Account) bool {
	for _, a := range accounts {
		if a.Alias != "" {
			p := "/" + a.Alias
			if path == p || strings.HasPrefix(path, p+"/") {
				return true
			}
		}
	}
	return false
}

// DiscardRecovered removes recovery staging data for stagingID.
func (e *Engine) DiscardRecovered(stagingID string) error {
	return e.cache.DiscardStaging(stagingID)
}

// ResolveScope maps a scope ("all" or account id/alias) to its unified path
// prefix and display name.
func (e *Engine) ResolveScope(scope string) (prefix string, name string, err error) {
	scope = strings.TrimSpace(scope)
	if scope == "" || strings.EqualFold(scope, "all") {
		return "", "All clouds", nil
	}
	acc, err := e.store.Account(scope)
	if err != nil {
		return "", "", err
	}
	return "/" + acc.Alias, acc.Name, nil
}

// MountPath maps a scope-relative mount path to a unified VFS path.
func (e *Engine) MountPath(scope, fsPath string) (string, error) {
	prefix, _, err := e.ResolveScope(scope)
	if err != nil {
		return "", err
	}
	norm := model.NormalizePath(fsPath)
	if prefix == "" {
		return norm, nil
	}
	if norm == "/" {
		return prefix, nil
	}
	return model.NormalizePath(prefix + norm), nil
}

// ----------------------------------------------------------------- helpers

func versionFor(f model.RemoteFile) string {
	if f.ETag != "" {
		return f.ETag
	}
	if f.ModifiedAt != nil {
		return fmt.Sprintf("m%d-s%d", f.ModifiedAt.UTC().UnixNano(), f.Size)
	}
	return fmt.Sprintf("s%d", f.Size)
}

func pathError(op, path string, err error) error {
	return &model.PathError{Op: op, Path: path, Err: err}
}

func randomID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b[:])
}

func isNotExist(err error) bool {
	return errors.Is(err, model.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}

func copyRemoteFile(f model.RemoteFile) model.RemoteFile {
	c := f
	if f.ModifiedAt != nil {
		t := *f.ModifiedAt
		c.ModifiedAt = &t
	}
	if f.CreatedAt != nil {
		t := *f.CreatedAt
		c.CreatedAt = &t
	}
	if f.Extra != nil {
		c.Extra = map[string]string{}
		for k, v := range f.Extra {
			c.Extra[k] = v
		}
	}
	return c
}
