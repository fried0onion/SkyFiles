// Package paths centralizes every filesystem location used by SkyFiles.
//
// All SkyFiles-owned files live inside one data root per OS:
//
//	Windows: %LOCALAPPDATA%\SkyFiles
//	macOS:   ~/Library/Application Support/SkyFiles
//	Linux:   ${XDG_DATA_HOME:-~/.local/share}/skyfiles
//
// SKYFILES_HOME overrides the root for tests and development only.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Layout is the single data root and its standard subdirectories.
type Layout struct {
	// Root contains every SkyFiles-owned file; all paths below are under it.
	Root string
	// Config holds non-secret configuration and the OS-integration manifest.
	Config string
	// Secrets holds the local vault key and encrypted credential blobs.
	Secrets string
	// State stores journals, daemon discovery data and persistent UI state.
	State string
	// Cache is the parent of content, thumbnail and generated-media caches;
	// its size is governed by the configured cache limit and free-space reserve.
	Cache string
	// Content caches downloaded file bytes for hot/offline/stream access.
	Content string
	// Thumbs stores locally generated preview images.
	Thumbs string
	// Media stores locally generated transcodes and derived playback media.
	Media string
	// Staging holds pending local edits and client-side upload parts awaiting
	// an explicit upload or discard.
	Staging string
	// Runtime stores daemon addresses, locks and other transient process state.
	Runtime string
	// Logs stores rotating application and helper logs.
	Logs string
	// Tmp is the SkyFiles-owned temporary directory also exported to child
	// processes through ChildEnv.
	Tmp string
	// Updates stores downloaded application update artifacts.
	Updates string
}

// Root returns the OS-specific SkyFiles data root.
func Root() string {
	if env := strings.TrimSpace(os.Getenv("SKYFILES_HOME")); env != "" {
		abs, err := filepath.Abs(env)
		if err == nil {
			return abs
		}
		return env
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "SkyFiles")
		}
		return filepath.Join(home, "AppData", "Local", "SkyFiles")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "SkyFiles")
	default:
		if v := os.Getenv("XDG_DATA_HOME"); v != "" {
			return filepath.Join(v, "skyfiles")
		}
		return filepath.Join(home, ".local", "share", "skyfiles")
	}
}

// New builds a Layout rooted at root (or the OS default when root is empty).
func New(root string) Layout {
	if root == "" {
		root = Root()
	}
	root = filepath.Clean(root)
	l := Layout{
		Root:    root,
		Config:  filepath.Join(root, "config"),
		Secrets: filepath.Join(root, "secrets"),
		State:   filepath.Join(root, "state"),
		Cache:   filepath.Join(root, "cache"),
		Content: filepath.Join(root, "cache", "content"),
		Thumbs:  filepath.Join(root, "cache", "thumbs"),
		Media:   filepath.Join(root, "cache", "media"),
		Staging: filepath.Join(root, "staging"),
		Runtime: filepath.Join(root, "runtime"),
		Logs:    filepath.Join(root, "logs"),
		Tmp:     filepath.Join(root, "tmp"),
		Updates: filepath.Join(root, "updates"),
	}
	return l
}

// Ensure creates every directory in the layout with private permissions.
func Ensure(l Layout) error {
	dirs := []string{l.Root, l.Config, l.Secrets, l.State, l.Cache, l.Content, l.Thumbs, l.Media, l.Staging, l.Runtime, l.Logs, l.Tmp, l.Updates}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}

// sensitiveEnvName reports whether an environment variable name looks
// secret-bearing (tokens, passwords, cloud credentials, signing keys), so
// ChildEnv never leaks such values to helper processes such as ffmpeg.
func sensitiveEnvName(k string) bool {
	up := strings.ToUpper(k)
	if strings.HasPrefix(up, "AWS_") || strings.HasPrefix(up, "SKYFILES_") && up != "SKYFILES_HOME" && !strings.HasPrefix(up, "SKYFILES_DEBUG") && !strings.HasPrefix(up, "SKYFILES_FFMPEG") && !strings.HasPrefix(up, "SKYFILES_FFPROBE") && !strings.HasPrefix(up, "SKYFILES_DAEMON_BIN") {
		return true
	}
	for _, frag := range []string{"SECRET", "TOKEN", "PASSWD", "PASSWORD", "CREDENTIAL", "API_KEY", "APIKEY", "PRIVATE_KEY", "ACCESS_KEY", "SESSION_KEY"} {
		if strings.Contains(up, frag) {
			return true
		}
	}
	return false
}

// ChildEnv returns a copy of the current environment with all temp directory
// variables redirected into the SkyFiles data root, and with secret-looking
// variables (tokens, passwords, cloud credentials) removed. Use it for
// every child process (ffmpeg, helpers) so nothing lands in the OS temp
// directory and credentials do not leak to helpers that do not need them.
func ChildEnv(l Layout) []string {
	env := os.Environ()
	drop := map[string]bool{"TMPDIR": true, "TMP": true, "TEMP": true, "SKYFILES_HOME": true}
	out := make([]string, 0, len(env)+3)
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if runtime.GOOS == "windows" {
			if drop[strings.ToUpper(k)] {
				continue
			}
		} else if drop[k] {
			continue
		}
		if sensitiveEnvName(k) {
			continue
		}
		out = append(out, e)
	}
	out = append(out, "TMPDIR="+l.Tmp, "TMP="+l.Tmp, "TEMP="+l.Tmp, "SKYFILES_HOME="+l.Root)
	return out
}

// CanonicalRoot resolves l.Root to an absolute path and resolves symlinks when
// the directory exists. It is used to compare roots for containment checks.
func CanonicalRoot(l Layout) (string, error) {
	p, err := filepath.EvalSymlinks(l.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return filepath.Abs(l.Root)
		}
		return "", err
	}
	return filepath.Abs(p)
}
