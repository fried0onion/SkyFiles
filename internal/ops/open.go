package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

// OpenChoiceError marks a user-cancelled system app chooser.
var errChooserCancelled = fmt.Errorf("app chooser dismissed")

// OpenWithApp is one entry in an "Open with" app list.
type OpenWithApp struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// OpenResult describes a file handed to the OS.
type OpenResult struct {
	Message   string `json:"message"`
	LocalPath string `json:"localPath"`
}

// OpenFile downloads a verified local copy of a cloud file and opens it with
// the OS default handler (or the requested app). app == "" means the OS
// default app; app == "__choose__" asks the OS to show its app chooser
// (Windows). Editing a read-locked file is refused, mirroring the UI lock
// banner.
func (e *Engine) OpenFile(ctx context.Context, accountID, remotePath, mode, app string) (OpenResult, error) {
	acc, err := e.store.Account(accountID)
	if err != nil {
		return OpenResult{}, err
	}
	unified := "/" + acc.Alias + remotePath
	info, err := e.vfs.Stat(ctx, unified)
	if err != nil {
		return OpenResult{}, err
	}
	if info.IsDir {
		return OpenResult{}, pathError("open", unified, model.ErrInvalidPath)
	}

	if mode == "edit" {
		for _, lease := range e.locks.List() {
			if lease.AccountID == acc.ID && lease.Path == unified && lease.Mode == "read" {
				return OpenResult{}, fmt.Errorf("%w: “%s” is opened read-only in a mounted drive until it closes", model.ErrLocked, info.Name)
			}
		}
	}

	sum := sha256.Sum256([]byte(acc.ID + "\n" + remotePath))
	dir := filepath.Join(e.layout.Tmp, "opened", hex.EncodeToString(sum[:])[:12])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return OpenResult{}, err
	}
	local := filepath.Join(dir, filepath.Base(remotePath))
	if _, err := e.DownloadToFile(ctx, unified, local, "open", "default"); err != nil {
		return OpenResult{}, err
	}

	if err := launchOpen(local, strings.TrimSpace(app)); err != nil {
		if err == errChooserCancelled {
			return OpenResult{LocalPath: local}, err
		}
		return OpenResult{}, fmt.Errorf("open externally: %w", err)
	}
	debuglog.Logf("ops", "open external path=%s local=%s app=%s", unified, local, app)
	msg := fmt.Sprintf("Opened “%s” in its default app", info.Name)
	if app != "" && app != "__choose__" {
		msg = fmt.Sprintf("Opened “%s” in %s", info.Name, app)
	}
	return OpenResult{Message: msg, LocalPath: local}, nil
}

// OpenWithApps lists candidate apps for a file: discovered applications
// matching its type on macOS/Linux, or the system chooser entry on Windows.
func (e *Engine) OpenWithApps(remotePath string) []OpenWithApp {
	switch runtime.GOOS {
	case "darwin":
		return macApps()
	case "windows":
		return []OpenWithApp{{ID: "__choose__", Label: "Choose an app…"}}
	default:
		return linuxApps(remotePath)
	}
}

func macApps() []OpenWithApp {
	home, _ := os.UserHomeDir()
	dirs := []string{"/Applications", filepath.Join(home, "Applications")}
	seen := map[string]bool{}
	var out []OpenWithApp
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if !ent.IsDir() || !strings.HasSuffix(name, ".app") {
				continue
			}
			label := strings.TrimSuffix(name, ".app")
			if seen[label] {
				continue
			}
			seen[label] = true
			out = append(out, OpenWithApp{ID: label, Label: label})
		}
	}
	sortApps(out)
	return out
}

func linuxApps(remotePath string) []OpenWithApp {
	mime := ""
	if ext := filepath.Ext(filepath.Base(remotePath)); ext != "" {
		mime = strings.Split(mimeTypeByExt(ext), ";")[0]
	}
	home, _ := os.UserHomeDir()
	dirs := []string{
		"/usr/share/applications",
		"/usr/local/share/applications",
		filepath.Join(home, ".local/share/applications"),
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		dirs = append([]string{filepath.Join(xdg, "applications")}, dirs...)
	}
	seen := map[string]bool{}
	var out []OpenWithApp
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if ent.IsDir() || !strings.HasSuffix(name, ".desktop") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			label, mimes := parseDesktopEntry(string(raw))
			if label == "" || seen[name] {
				continue
			}
			if mime != "" && !mimeListed(mimes, mime) {
				continue
			}
			seen[name] = true
			out = append(out, OpenWithApp{ID: strings.TrimSuffix(name, ".desktop"), Label: label})
			if len(out) >= 12 {
				break
			}
		}
		if len(out) >= 12 {
			break
		}
	}
	sortApps(out)
	return out
}

func sortApps(apps []OpenWithApp) {
	for i := 1; i < len(apps); i++ {
		for j := i; j > 0 && strings.ToLower(apps[j].Label) < strings.ToLower(apps[j-1].Label); j-- {
			apps[j], apps[j-1] = apps[j-1], apps[j]
		}
	}
}

func parseDesktopEntry(content string) (name, mimes string) {
	inEntry := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inEntry = line == "[Desktop Entry]"
			continue
		}
		if !inEntry {
			continue
		}
		if strings.HasPrefix(line, "Name=") && name == "" {
			name = strings.TrimSpace(strings.TrimPrefix(line, "Name="))
		}
		if strings.HasPrefix(line, "MimeType=") {
			mimes = strings.TrimSpace(strings.TrimPrefix(line, "MimeType="))
		}
	}
	return name, mimes
}

func mimeListed(list, mime string) bool {
	for _, m := range strings.Split(list, ";") {
		if strings.TrimSpace(m) == mime {
			return true
		}
	}
	return false
}

func mimeTypeByExt(ext string) string {
	return mime.TypeByExtension(strings.ToLower(ext))
}

// launchOpen starts the OS handler (or chosen app) for a local file without
// waiting for it to exit.
func launchOpen(localPath, app string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if app != "" && app != "__choose__" {
			cmd = exec.Command("open", "-a", app, localPath)
		} else {
			cmd = exec.Command("open", localPath)
		}
	case "windows":
		if app == "__choose__" {
			cmd = exec.Command("rundll32", "shell32,OpenAs_RunDLL", localPath)
		} else {
			cmd = exec.Command("cmd", "/c", "start", "", localPath)
		}
	default:
		if app != "" && app != "__choose__" {
			cmd = exec.Command("gtk-launch", app, localPath)
			if err := cmd.Start(); err == nil {
				return nil
			}
			cmd = exec.Command("gio", "launch", app, localPath)
		} else {
			cmd = exec.Command("xdg-open", localPath)
		}
	}
	return cmd.Start()
}
