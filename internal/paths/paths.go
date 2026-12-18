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
	Root    string
	Config  string
	Secrets string
	State   string
	Cache   string
	Content string
	Thumbs  string
	Media   string
	Staging string
	Runtime string
	Logs    string
	Tmp     string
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

// ChildEnv returns a copy of the current environment with all temp directory
// variables redirected into the SkyFiles data root. Use it for every child
// process (ffmpeg, helpers) so nothing lands in the OS temp directory.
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
		out = append(out, e)
	}
	out = append(out, "TMPDIR="+l.Tmp, "TMP="+l.Tmp, "TEMP="+l.Tmp, "SKYFILES_HOME="+l.Root)
	return out
}

// SecureTempFile is for tests only; production code must use Layout-aware helpers.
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
