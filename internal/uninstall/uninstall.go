// Package uninstall cleans up SkyFiles-owned local data and OS integration.
// It never touches user files outside the SkyFiles data root, except for
// explicitly recorded integration entries in the OS-integration manifest.
package uninstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

// Mode selects how much local data is removed.
type Mode string

const (
	// ModeEverything removes the entire data root and all OS integration.
	ModeEverything Mode = "everything"
	// ModeKeepSettings removes caches, offline files, logs, temp files and
	// integration, but keeps accounts/settings for a future reinstall.
	ModeKeepSettings Mode = "keep-settings"
	// ModeKeepData removes only OS integration; all local data stays.
	ModeKeepData Mode = "keep-data"
)

// ErrDirtyStaging is returned when uninstall would delete unsaved edits.
var ErrDirtyStaging = errors.New("unsaved edits are pending upload")

// DirtyStagingError lists pending edits that block destructive cleanup.
type DirtyStagingError struct {
	// Files are the discovered unsaved staging entries that blocked cleanup.
	Files []model.RecoveryFile
}

// Error implements the error interface and reports how many pending files
// must be resolved before cleanup can proceed.
func (e *DirtyStagingError) Error() string {
	return fmt.Sprintf("cannot delete local data: %d file(s) have unsaved edits awaiting upload; upload, export, or discard them first", len(e.Files))
}

// Unwrap returns ErrDirtyStaging so errors.Is(err, ErrDirtyStaging) matches.
func (e *DirtyStagingError) Unwrap() error { return ErrDirtyStaging }

// Item describes one top-level part of the data root.
type Item struct {
	// Name and Path identify the top-level entry; Bytes is its recursive size.
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	// Action is "delete" or "keep" for the requested mode, and Kind classifies
	// the entry (cache, offline, settings, staging, logs, temp, runtime,
	// updates, data, or other).
	Action string `json:"action"`
	Kind   string `json:"kind"`
}

// Plan is a preview of what an uninstall will do.
type Plan struct {
	// Root is the data root being inspected and Mode is the requested cleanup.
	Root string `json:"root"`
	Mode Mode   `json:"mode"`
	// Items lists each top-level entry with its size and planned action.
	Items []Item `json:"items"`
	// TotalBytes is the combined size of all items; ReclaimSize is the portion
	// that would be deleted in this mode.
	TotalBytes  int64 `json:"totalBytes"`
	ReclaimSize int64 `json:"reclaimBytes"`
	// Staging contains unsaved edits that block destructive modes unless the
	// caller forces cleanup; Integration lists external OS side effects to
	// remove; Warnings holds non-fatal preview notes.
	Staging     []model.RecoveryFile       `json:"staging"`
	Integration []model.OSIntegrationEntry `json:"integration"`
	Warnings    []string                   `json:"warnings,omitempty"`
}

// Result summarizes a completed cleanup.
type Result struct {
	// Mode is the cleanup mode that was executed.
	Mode Mode `json:"mode"`
	// FreedBytes is the reclaimed size and RemovedRoot reports whether the
	// entire data root was deleted.
	FreedBytes  int64 `json:"freedBytes"`
	RemovedRoot bool  `json:"removedRoot"`
	// RemovedItems and RemovedIntegration identify paths and side effects that
	// were removed; Warnings records failures that did not stop cleanup.
	RemovedItems       []string `json:"removedItems"`
	RemovedIntegration []string `json:"removedIntegration"`
	Warnings           []string `json:"warnings,omitempty"`
}

// validateDataRoot refuses obviously dangerous uninstall roots (filesystem
// root, the home directory or any ancestor of it, very shallow paths, and
// system directories). ModeEverything ends in os.RemoveAll(root), so a
// misconfigured SKYFILES_HOME must never be able to aim it at the user's
// whole home or operating system. Legitimate roots (the OS default under
// ~/.local/share, %LOCALAPPDATA%, ~/Library/..., or a dedicated test
// directory) pass.
func validateDataRoot(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("invalid data root %q: %w", root, err)
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		abs = eval
	}
	abs = filepath.Clean(abs)
	if abs == filepath.Dir(abs) {
		return fmt.Errorf("refusing to uninstall: data root %s is the filesystem root", abs)
	}
	parts := 0
	for _, seg := range strings.Split(abs, string(filepath.Separator)) {
		if seg != "" {
			parts++
		}
	}
	if parts < 3 {
		return fmt.Errorf("refusing to uninstall: data root %s is too shallow to be a SkyFiles data root", abs)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if eval, err := filepath.EvalSymlinks(home); err == nil {
			home = eval
		}
		home = filepath.Clean(home)
		if abs == home || strings.HasPrefix(home, abs+string(filepath.Separator)) {
			return fmt.Errorf("refusing to uninstall: data root %s is the home directory or one of its parents", abs)
		}
	}
	for _, sys := range []string{"/etc", "/usr", "/var", "/opt", "/bin", "/sbin", "/boot", "/System", "/Library"} {
		if abs == sys {
			return fmt.Errorf("refusing to uninstall: data root %s is a system directory", abs)
		}
	}
	return nil
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func classify(name string) string {
	switch name {
	case "cache":
		return "cache"
	case "config", "secrets", "state":
		return "settings"
	case "staging":
		return "staging"
	case "logs":
		return "logs"
	case "tmp":
		return "temp"
	case "runtime":
		return "runtime"
	case "updates":
		return "updates"
	case "demo":
		return "data"
	default:
		return "other"
	}
}

func actionFor(mode Mode, name string) string {
	if mode == ModeKeepData {
		return "keep"
	}
	if mode == ModeKeepSettings {
		switch name {
		case "config", "secrets", "state":
			return "keep"
		}
	}
	return "delete"
}

// listStaging reads pending staging metadata without requiring the daemon.
func listStaging(layout paths.Layout, accounts []model.Account) []model.RecoveryFile {
	entries, err := os.ReadDir(layout.Staging)
	if err != nil {
		return nil
	}
	byID := map[string]model.Account{}
	for _, a := range accounts {
		byID[a.ID] = a
	}
	out := []model.RecoveryFile{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(layout.Staging, e.Name()))
		if err != nil {
			continue
		}
		var st model.StagingInfo
		if json.Unmarshal(raw, &st) != nil || st.ID == "" {
			continue
		}
		unified := st.Path
		if a, ok := byID[st.AccountID]; ok && a.Alias != "" {
			if unified == "/" {
				unified = "/" + a.Alias
			} else {
				unified = "/" + a.Alias + unified
			}
		}
		out = append(out, model.RecoveryFile{Path: unified, Size: st.Size, ModifiedAt: st.ModifiedAt, StagingID: st.ID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.After(out[j].ModifiedAt) })
	return out
}

// BuildPlan inspects the data root and integration manifest without changing anything.
func BuildPlan(layout paths.Layout, mode Mode) (*Plan, error) {
	switch mode {
	case ModeEverything, ModeKeepSettings, ModeKeepData:
	default:
		return nil, fmt.Errorf("unknown uninstall mode %q", mode)
	}
	if err := validateDataRoot(layout.Root); err != nil {
		return nil, err
	}
	plan := &Plan{Root: layout.Root, Mode: mode}
	entries, err := os.ReadDir(layout.Root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var accounts []model.Account
	if store, err := config.Open(layout); err == nil {
		accounts = store.Accounts()
		plan.Integration = store.IntegrationEntries()
	} else {
		plan.Integration = readIntegrationRaw(layout)
	}
	plan.Staging = listStaging(layout, accounts)
	for _, e := range entries {
		name := e.Name()
		p := filepath.Join(layout.Root, name)
		var size int64
		if e.IsDir() {
			size = dirSize(p)
		} else if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		item := Item{Name: name, Path: p, Bytes: size, Action: actionFor(mode, name), Kind: classify(name)}
		plan.Items = append(plan.Items, item)
		plan.TotalBytes += size
		if item.Action == "delete" {
			plan.ReclaimSize += size
		}
	}
	sort.Slice(plan.Items, func(i, j int) bool { return plan.Items[i].Name < plan.Items[j].Name })
	if len(plan.Staging) > 0 && mode != ModeKeepData {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d file(s) have unsaved edits in staging and must be resolved or explicitly discarded before cleanup", len(plan.Staging)))
	}
	debuglog.Logf("uninstall", "plan built root=%s mode=%s items=%d staging=%d integration=%d totalBytes=%d reclaimBytes=%d", layout.Root, mode, len(plan.Items), len(plan.Staging), len(plan.Integration), plan.TotalBytes, plan.ReclaimSize)
	return plan, nil
}

func readIntegrationRaw(layout paths.Layout) []model.OSIntegrationEntry {
	// If config.json is unreadable, try extracting the manifest section from raw JSON.
	raw, err := os.ReadFile(filepath.Join(layout.Config, "config.json"))
	if err != nil {
		return nil
	}
	var partial struct {
		Integr []model.OSIntegrationEntry `json:"osIntegration"`
	}
	if json.Unmarshal(raw, &partial) != nil {
		return nil
	}
	return partial.Integr
}

func removePathWithRetry(path string) error {
	var err error
	for i := 0; i < 4; i++ {
		err = os.RemoveAll(path)
		if err == nil {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return err
}

// Execute performs cleanup. It stops the daemon first (unmounting all mounts).
// If pending edits exist in staging and Force is false, nothing is deleted and
// *DirtyStagingError is returned.
func Execute(ctx context.Context, layout paths.Layout, mode Mode, force bool) (*Result, error) {
	debuglog.Logf("uninstall", "execute start root=%s mode=%s force=%t", layout.Root, mode, force)
	plan, err := BuildPlan(layout, mode)
	if err != nil {
		debuglog.Warnf("uninstall", "execute plan failed root=%s mode=%s err=%v", layout.Root, mode, err)
		return nil, err
	}
	if len(plan.Staging) > 0 && mode != ModeKeepData && !force {
		debuglog.Warnf("uninstall", "execute blocked by dirty staging files=%d mode=%s", len(plan.Staging), mode)
		return nil, &DirtyStagingError{Files: plan.Staging}
	}
	if err := daemon.Stop(ctx, layout); err != nil {
		return nil, fmt.Errorf("stop SkyFiles Engine: %w", err)
	}
	res := &Result{Mode: mode}

	// Remove external OS integration recorded by the app. Do this before
	// deleting the root because the manifest lives in the root.
	for _, entry := range plan.Integration {
		if err := removeIntegration(entry); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("could not remove %s %s: %v", entry.Kind, entry.Location, err))
		} else {
			res.RemovedIntegration = append(res.RemovedIntegration, entry.Kind+":"+entry.Location)
		}
	}

	// Clear integration manifest for keep modes (root remains).
	if mode != ModeEverything && len(plan.Integration) > 0 {
		if store, err := config.Open(layout); err == nil {
			_ = store.ClearIntegration()
		}
	}

	switch mode {
	case ModeKeepData:
		// Nothing inside the data root is removed.
	case ModeEverything:
		if err := removePathWithRetry(layout.Root); err != nil {
			return res, fmt.Errorf("remove data root %s: %w", layout.Root, err)
		}
		res.RemovedRoot = true
		res.FreedBytes = plan.ReclaimSize
		res.RemovedItems = []string{layout.Root}
	case ModeKeepSettings:
		for _, item := range plan.Items {
			if item.Action != "delete" {
				continue
			}
			if err := removePathWithRetry(item.Path); err != nil {
				debuglog.Warnf("uninstall", "remove item failed path=%s err=%v", item.Path, err)
				res.Warnings = append(res.Warnings, fmt.Sprintf("could not remove %s: %v", item.Path, err))
				continue
			}
			res.RemovedItems = append(res.RemovedItems, item.Path)
			res.FreedBytes += item.Bytes
		}
	}
	debuglog.Logf("uninstall", "execute done mode=%s removedRoot=%t removedItems=%d removedIntegration=%d freedBytes=%d warnings=%d", mode, res.RemovedRoot, len(res.RemovedItems), len(res.RemovedIntegration), res.FreedBytes, len(res.Warnings))
	return res, nil
}

// validateIntegrationLocation guards file-based integration removal: the
// manifest is app-written, but a tampered manifest must not be able to aim
// uninstall at arbitrary user files. Only absolute paths to non-directory
// files with integration-like names/locations, outside sensitive personal
// directories, may be removed.
func validateIntegrationLocation(loc string) error {
	if !filepath.IsAbs(loc) {
		return fmt.Errorf("integration location %q is not absolute", loc)
	}
	clean := filepath.Clean(loc)
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // nothing to remove; os.Remove below is a no-op path
		}
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("integration location %s is a directory; refusing to remove it", clean)
	}
	parts := 0
	for _, seg := range strings.Split(clean, string(filepath.Separator)) {
		if seg != "" {
			parts++
		}
	}
	if parts < 3 {
		return fmt.Errorf("integration location %s is too shallow; refusing to remove it", clean)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		sshDir := filepath.Join(home, ".ssh")
		if clean == sshDir || strings.HasPrefix(clean, sshDir+string(filepath.Separator)) {
			return fmt.Errorf("integration location %s is inside ~/.ssh; refusing to remove it", clean)
		}
	}
	base := strings.ToLower(filepath.Base(clean))
	ext := strings.ToLower(filepath.Ext(clean))
	allowedExt := ext == ".desktop" || ext == ".lnk" || ext == ".plist" || ext == ".url" || ext == ".webloc" || ext == ".reg"
	lowPath := strings.ToLower(clean)
	allowedDir := strings.Contains(lowPath, "applications") || strings.Contains(lowPath, "autostart") ||
		strings.Contains(lowPath, "launchagents") || strings.Contains(lowPath, "start menu") ||
		strings.Contains(lowPath, "desktop") || strings.Contains(base, "skyfiles")
	if !allowedExt && !allowedDir {
		return fmt.Errorf("integration location %s does not look like a SkyFiles integration file; refusing to remove it", clean)
	}
	return nil
}

// removeIntegration removes one recorded external side effect.
func removeIntegration(entry model.OSIntegrationEntry) error {
	if entry.Location == "" {
		return nil
	}
	switch entry.Kind {
	case "registry":
		return removeRegistry(entry.Location, entry.Detail)
	case "shortcut", "desktop-entry", "login-item", "startup":
		if err := validateIntegrationLocation(entry.Location); err != nil {
			return err
		}
		err := os.Remove(entry.Location)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	case "credential":
		return removeCredential(entry.Detail)
	default:
		return nil
	}
}
