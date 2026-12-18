// Package transfer implements SkyFiles' integrity-first resumable transfer
// manager for downloads, provider multipart uploads and chunked client uploads.
//
// All journals and temporary files live inside the SkyFiles data root
// (layout.Tmp, layout.Staging and layout.State); nothing is written to the OS
// temporary directory. Final download destinations are user-chosen paths.
package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const (
	journalVersion = 1

	retryBaseDelay = 200 * time.Millisecond
	retryAttempts  = 4 // initial attempt + 3 retries
)

// Manager coordinates resumable downloads and uploads under one data root.
type Manager struct {
	layout paths.Layout
	mu     sync.Mutex
	clock  func() time.Time
	sleep  func(context.Context, time.Duration) error

	inFlight     map[string]struct{}
	sessionLocks map[string]*sync.Mutex
}

// NewManager prepares the transfer directories under layout.
func NewManager(layout paths.Layout) (*Manager, error) {
	if layout.Root == "" {
		layout = paths.New("")
	}
	if layout.Tmp == "" || layout.Staging == "" || layout.State == "" {
		layout = paths.New(layout.Root)
	}
	for _, dir := range []string{
		layout.Tmp,
		layout.Staging,
		layout.State,
		filepath.Join(layout.Tmp, "downloads"),
		filepath.Join(layout.Staging, "uploads"),
		filepath.Join(layout.State, "transfers", "downloads"),
		filepath.Join(layout.State, "transfers", "uploads"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create transfer dir %s: %w", dir, err)
		}
	}
	return &Manager{
		layout:       layout,
		clock:        time.Now,
		sleep:        sleepContext,
		inFlight:     map[string]struct{}{},
		sessionLocks: map[string]*sync.Mutex{},
	}, nil
}

// Close is a no-op provided for symmetry with other managers.
func (m *Manager) Close() error { return nil }

func (m *Manager) now() time.Time {
	if m.clock == nil {
		return time.Now().UTC()
	}
	return m.clock().UTC()
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (m *Manager) doSleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.sleep == nil {
		return sleepContext(ctx, d)
	}
	return m.sleep(ctx, d)
}

func retryDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	return retryBaseDelay << uint(attempt)
}

func (m *Manager) downloadJournalDir() string {
	return filepath.Join(m.layout.State, "transfers", "downloads")
}
func (m *Manager) uploadJournalDir() string {
	return filepath.Join(m.layout.State, "transfers", "uploads")
}
func (m *Manager) downloadPartDir() string { return filepath.Join(m.layout.Tmp, "downloads") }
func (m *Manager) uploadSessionDir() string {
	return filepath.Join(m.layout.Staging, "uploads")
}

func (m *Manager) downloadJournalPath(key string) string {
	return filepath.Join(m.downloadJournalDir(), key+".json")
}
func (m *Manager) downloadPartPath(key string) string {
	return filepath.Join(m.downloadPartDir(), key+".part")
}
func (m *Manager) uploadJournalPath(key string) string {
	return filepath.Join(m.uploadJournalDir(), key+".json")
}
func (m *Manager) uploadSessionJSONPath(id string) string {
	return filepath.Join(m.uploadSessionDir(), id+".json")
}
func (m *Manager) uploadSessionPartPath(id string) string {
	return filepath.Join(m.uploadSessionDir(), id+".part")
}

func (m *Manager) writeJSONAtomic(target string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteFileAtomic(m.layout, target, data, 0o600)
}

// tryAcquire reserves an in-flight slot for key. It returns false when the
// same operation is already running.
func (m *Manager) tryAcquire(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, busy := m.inFlight[key]; busy {
		return false
	}
	m.inFlight[key] = struct{}{}
	return true
}

func (m *Manager) release(key string) {
	m.mu.Lock()
	delete(m.inFlight, key)
	m.mu.Unlock()
}

func (m *Manager) isInFlight(key string) bool {
	m.mu.Lock()
	_, busy := m.inFlight[key]
	m.mu.Unlock()
	return busy
}

func (m *Manager) sessionLock(id string) func() {
	m.mu.Lock()
	l := m.sessionLocks[id]
	if l == nil {
		l = &sync.Mutex{}
		m.sessionLocks[id] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func hashIdentity(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func normalizeRemotePath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("%w: invalid remote path %q", model.ErrInvalidPath, p)
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	clean := path.Clean(p)
	if clean == "/" || clean == "." {
		return "", fmt.Errorf("%w: remote path must name a file", model.ErrInvalidPath)
	}
	return clean, nil
}

func resolveLocalPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" || strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("%w: empty local path", model.ErrInvalidPath)
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand home: %w", err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func normalizeSHA256Option(s string) (string, error) {
	v := strings.TrimSpace(s)
	if v == "" {
		return "", nil
	}
	if len(v) >= 7 && strings.EqualFold(v[:7], "sha256:") {
		v = strings.TrimSpace(v[7:])
	}
	v = strings.ToLower(v)
	if len(v) != 64 {
		return "", fmt.Errorf("sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(v); err != nil {
		return "", fmt.Errorf("sha256 must be hexadecimal: %w", err)
	}
	return v, nil
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func integrityErr(format string, args ...any) error {
	args = append(args, model.ErrIntegrity)
	return fmt.Errorf("integrity: "+format+": %w", args...)
}

func normalizeChecksumHex(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Trim(s, `"'`)
	return s
}

// isRetryable classifies an error as transient. Context cancellation and
// permanent sentinel errors are never retried; ErrUnavailable and generic
// transport errors are.
func isRetryable(err error, ctx context.Context) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	for _, permanent := range []error{
		model.ErrNotFound,
		model.ErrAuth,
		model.ErrPermission,
		model.ErrIntegrity,
		model.ErrConflict,
		model.ErrInvalidPath,
		model.ErrNotSupported,
		model.ErrAlreadyExists,
	} {
		if errors.Is(err, permanent) {
			return false
		}
	}
	return true
}

// PendingTransfer is the public summary of a persisted transfer journal.
type PendingTransfer struct {
	// Kind is "download" or "upload" and ID is the journal key (or file name
	// fallback) identifying the resumable operation.
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// AccountID and RemotePath locate the provider-side file; LocalPath is the
	// chosen download destination or the staging source for uploads.
	AccountID  string `json:"accountId"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
	// Size and Done report total and persisted progress bytes (Done is zero for
	// staged uploads whose progress is tracked by the provider checkpoint).
	Size int64 `json:"size"`
	Done int64 `json:"done"`
	// State is the journal state ("uploading", "paused", "failed", "staging",
	// etc.), UpdatedAt orders entries, and Error holds any persisted cause.
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updatedAt"`
	Error     string    `json:"error,omitempty"`
}

// Pending returns all persisted download and upload journals, newest first.
// Checkpointed chunked upload sessions are included unless an UploadStaged
// journal already describes the same staging file.
func (m *Manager) Pending() []PendingTransfer {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]PendingTransfer, 0)
	seen := map[string]bool{}
	keyFor := func(account, remote, local string) string {
		return account + "\x00" + remote + "\x00" + local
	}

	if entries, err := os.ReadDir(m.downloadJournalDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(m.downloadJournalDir(), e.Name()))
			if err != nil {
				continue
			}
			var j downloadJournal
			if err := json.Unmarshal(raw, &j); err != nil || j.Kind != "download" {
				continue
			}
			id := j.Key
			if id == "" {
				id = strings.TrimSuffix(e.Name(), ".json")
			}
			out = append(out, PendingTransfer{
				Kind:       "download",
				ID:         id,
				AccountID:  j.AccountID,
				RemotePath: j.RemotePath,
				LocalPath:  j.Destination,
				Size:       j.Size,
				Done:       j.Done,
				State:      j.State,
				UpdatedAt:  j.UpdatedAt,
				Error:      j.Error,
			})
		}
	}

	if entries, err := os.ReadDir(m.uploadJournalDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(m.uploadJournalDir(), e.Name()))
			if err != nil {
				continue
			}
			var j uploadJournal
			if err := json.Unmarshal(raw, &j); err != nil || j.Kind != "upload" {
				continue
			}
			id := j.Key
			if id == "" {
				id = strings.TrimSuffix(e.Name(), ".json")
			}
			seen[keyFor(j.AccountID, j.RemotePath, j.StagingPath)] = true
			out = append(out, PendingTransfer{
				Kind:       "upload",
				ID:         id,
				AccountID:  j.AccountID,
				RemotePath: j.RemotePath,
				LocalPath:  j.StagingPath,
				Size:       j.Size,
				State:      j.State,
				UpdatedAt:  j.UpdatedAt,
				Error:      j.Error,
			})
		}
	}

	// Chunked upload sessions are journals too. Include them unless an
	// UploadStaged journal already describes the same staging file.
	if entries, err := os.ReadDir(m.uploadSessionDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".json")
			j, err := m.readSessionJournal(id)
			if err != nil || j.State == "done" {
				continue
			}
			k := keyFor(j.AccountID, j.RemotePath, j.LocalPath)
			if seen[k] {
				continue
			}
			out = append(out, PendingTransfer{
				Kind:       "upload",
				ID:         j.ID,
				AccountID:  j.AccountID,
				RemotePath: j.RemotePath,
				LocalPath:  j.LocalPath,
				Size:       j.Size,
				Done:       j.Received,
				State:      j.State,
				UpdatedAt:  j.UpdatedAt,
				Error:      j.Error,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	return out
}
