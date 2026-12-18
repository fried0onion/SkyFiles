// Package cache implements SkyFiles' local content, staging and thumbnail
// cache. Everything is stored beneath the layout root and indexed atomically
// so it survives daemon restarts.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// DefaultBlockSize is the streaming chunk size used by ReadRange.
	DefaultBlockSize = 4 << 20

	// GiB is the number of bytes in one gibibyte.
	GiB = int64(1024 * 1024 * 1024)
)

const (
	defaultContentBytes = 10 * GiB
	defaultThumbBytes   = 1 * GiB
	defaultMinFreeBytes = 2 * GiB
	defaultHotDays      = 14
	indexVersion        = 1
)

// freeBytesFn is replaceable in tests to simulate disk pressure.
var freeBytesFn = freeBytes

// Limits configures the cache budgets and retention policy. Non-positive
// budget and retention values fall back to the built-in defaults when the
// limits are normalized; the zero value therefore selects the defaults with
// thumbnails enabled.
type Limits struct {
	// ContentBytes is the maximum total size of cached full and streaming
	// content entries (default 10 GiB when <= 0).
	ContentBytes int64
	// ThumbnailBytes is the separate maximum size of cached thumbnails
	// (default 1 GiB when <= 0).
	ThumbnailBytes int64
	// MinFreeBytes is the minimum free space to keep on the data-root volume;
	// content is evicted to avoid crossing it when free space can be measured
	// (default 2 GiB when <= 0).
	MinFreeBytes int64
	// HotRetentionDays is how many days a promoted "hot" entry stays protected
	// before becoming eligible for eviction (default 14 when <= 0).
	HotRetentionDays int
	// ThumbnailsEnabled allows storing and serving cached thumbnails. The
	// zero value normalizes to enabled; callers that need to disable
	// thumbnails gate thumbnail requests in the operations layer.
	ThumbnailsEnabled bool
}

func normalizeLimits(l Limits) Limits {
	if l.ContentBytes <= 0 {
		l.ContentBytes = defaultContentBytes
	}
	if l.ThumbnailBytes <= 0 {
		l.ThumbnailBytes = defaultThumbBytes
	}
	if l.MinFreeBytes <= 0 {
		l.MinFreeBytes = defaultMinFreeBytes
	}
	if l.HotRetentionDays <= 0 {
		l.HotRetentionDays = defaultHotDays
	}
	// The zero value of Limits is useful as "all defaults", including
	// thumbnails enabled. Callers that need to disable thumbnails can use
	// ThumbnailBytes=0 with ThumbnailsEnabled explicitly handled by the
	// operations layer, or simply leave the limit tiny.
	if !l.ThumbnailsEnabled {
		l.ThumbnailsEnabled = true
	}
	return l
}

// EntryInfo is the public metadata view of a cached content entry. It reports
// both the logical remote size and the actual bytes currently stored locally.
type EntryInfo struct {
	// AccountID identifies the account that owns the cached path.
	AccountID string `json:"accountId"`
	// Path is the normalized unified VFS path.
	Path string `json:"path"`
	// Version identifies the remote file version the entry caches.
	Version string `json:"version"`
	// Kind is "full" for a whole-file blob or "stream" for cached chunks.
	Kind string `json:"kind"`
	// Class is "stream", "hot" or "pinned" and drives eviction priority.
	Class string `json:"class"`
	// Size is the known full remote size, or -1 when a streaming entry's size
	// is not yet known.
	Size int64 `json:"size"`
	// Bytes is the number of bytes currently stored on disk for the entry.
	Bytes int64 `json:"bytes"`
	// LastAccess is the time of the most recent read or promotion.
	LastAccess time.Time `json:"lastAccess"`
	// AccessCount is the number of recorded accesses, used for LRU promotion.
	AccessCount int `json:"accessCount"`
	// HotUntil is the end of the hot retention window; zero for non-hot entries.
	HotUntil time.Time `json:"hotUntil,omitempty"`
}

type contentEntry struct {
	Key         string    `json:"key"`
	AccountID   string    `json:"accountId"`
	Path        string    `json:"path"`
	Version     string    `json:"version"`
	Kind        string    `json:"kind"`  // full | stream
	Class       string    `json:"class"` // stream | hot | pinned
	Size        int64     `json:"size"`  // known full size, -1 if unknown
	LastAccess  time.Time `json:"lastAccess"`
	AccessCount int       `json:"accessCount"`
	HotUntil    time.Time `json:"hotUntil,omitempty"`
}

type indexFile struct {
	Version int                 `json:"version"`
	Entries []*contentEntry     `json:"entries"`
	Thumbs  []*thumbEntry       `json:"thumbs"`
	Staging []model.StagingInfo `json:"staging,omitempty"`
}

// Manager is the thread-safe cache manager. It keeps content blobs/chunks,
// thumbnails and resumable staging files beneath the paths.Layout root and
// checkpoints their metadata to an index under layout.State. The zero value is
// not usable; construct one with NewManager.
type Manager struct {
	layout    paths.Layout
	mu        sync.Mutex
	limits    Limits
	blockSize int64
	entries   map[string]*contentEntry
	thumbs    map[string]*thumbEntry
	staging   map[string]model.StagingInfo
	indexPath string
}

// NewManager opens or creates the cache directories under layout, loads the
// persisted index if present, and reconciles dirty staging files left by a
// previous crash. Invalid or missing index data is treated as an empty cache.
func NewManager(layout paths.Layout, limits Limits) (*Manager, error) {
	if layout.Root == "" {
		layout = paths.New("")
	}
	if err := paths.Ensure(layout); err != nil {
		return nil, err
	}
	m := &Manager{
		layout:    layout,
		limits:    normalizeLimits(limits),
		blockSize: DefaultBlockSize,
		entries:   map[string]*contentEntry{},
		thumbs:    map[string]*thumbEntry{},
		staging:   map[string]model.StagingInfo{},
		indexPath: filepath.Join(layout.State, "cache-index.json"),
	}
	m.loadLocked()
	return m, nil
}

// Limits returns a copy of the effective cache limits.
func (m *Manager) Limits() Limits {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limits
}

// SetLimits updates cache budgets/retention limits (for settings reloads).
func (m *Manager) SetLimits(limits Limits) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limits = normalizeLimits(limits)
}

// SetBlockSize changes the streaming block size; non-positive values restore
// DefaultBlockSize. It is primarily intended for tests.
func (m *Manager) SetBlockSize(size int64) {
	if size <= 0 {
		size = DefaultBlockSize
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blockSize = size
}

func normalizePath(p string) string {
	return model.NormalizePath(p)
}

func entryKey(accountID, path, version string) string {
	sum := sha256.Sum256([]byte(accountID + "|" + normalizePath(path) + "|" + version))
	return hex.EncodeToString(sum[:])
}

func validStagingID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func (m *Manager) entryDir(key string) string {
	return filepath.Join(m.layout.Content, key)
}

func (m *Manager) fullPath(key string) string {
	return filepath.Join(m.layout.Content, key, "full")
}

func (m *Manager) chunkPath(key string, block int64) string {
	return filepath.Join(m.layout.Content, key, fmt.Sprintf("chunk-%d", block))
}

func (m *Manager) entryBytesLocked(e *contentEntry) int64 {
	dir := m.entryDir(e.Key)
	if e.Kind == "full" {
		if st, err := os.Stat(filepath.Join(dir, "full")); err == nil && !st.IsDir() {
			return st.Size()
		}
		return 0
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		if !strings.HasPrefix(de.Name(), "chunk-") {
			continue
		}
		if info, err := de.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (m *Manager) totalContentBytesLocked() int64 {
	var total int64
	for _, e := range m.entries {
		total += m.entryBytesLocked(e)
	}
	return total
}

// liveEntryLocked returns an entry only if its backing file/directory still
// exists. Missing entries are dropped from the in-memory index.
func (m *Manager) liveEntryLocked(key string) *contentEntry {
	e := m.entries[key]
	if e == nil {
		return nil
	}
	if e.Kind == "full" {
		st, err := os.Stat(m.fullPath(key))
		if err != nil || st.IsDir() {
			delete(m.entries, key)
			return nil
		}
		return e
	}
	if e.Kind == "stream" {
		des, err := os.ReadDir(m.entryDir(key))
		if err != nil {
			delete(m.entries, key)
			return nil
		}
		found := false
		for _, de := range des {
			if !de.IsDir() && strings.HasPrefix(de.Name(), "chunk-") {
				found = true
				break
			}
		}
		if !found {
			delete(m.entries, key)
			return nil
		}
		return e
	}
	delete(m.entries, key)
	return nil
}

// ------------------------------------------------------------------ index I/O

func (m *Manager) loadLocked() {
	raw, err := os.ReadFile(m.indexPath)
	if err != nil {
		// Missing or unreadable index: start empty, but still reconcile staging
		// files that may be waiting for crash recovery.
		m.reconcileStagingLocked()
		return
	}
	var idx indexFile
	if err := json.Unmarshal(raw, &idx); err != nil {
		// Corrupt index: treat as empty; dirty staging is recovered from disk.
		m.reconcileStagingLocked()
		return
	}
	for _, e := range idx.Entries {
		if e == nil {
			continue
		}
		if e.Key != entryKey(e.AccountID, e.Path, e.Version) {
			continue
		}
		if e.Kind != "full" && e.Kind != "stream" {
			continue
		}
		if e.Class != "stream" && e.Class != "hot" && e.Class != "pinned" {
			continue
		}
		if e.Kind == "full" {
			st, err := os.Stat(m.fullPath(e.Key))
			if err != nil || st.IsDir() {
				continue
			}
			e.Size = st.Size()
		} else {
			des, err := os.ReadDir(m.entryDir(e.Key))
			if err != nil {
				continue
			}
			hasChunk := false
			for _, de := range des {
				if !de.IsDir() && strings.HasPrefix(de.Name(), "chunk-") {
					hasChunk = true
					break
				}
			}
			if !hasChunk {
				continue
			}
		}
		if e.AccessCount < 0 {
			e.AccessCount = 0
		}
		m.entries[e.Key] = e
	}
	for _, t := range idx.Thumbs {
		if t == nil {
			continue
		}
		if t.Key != entryKey(t.AccountID, t.Path, t.Version) {
			continue
		}
		if t.Ext != "webp" && t.Ext != "jpg" {
			continue
		}
		p := filepath.Join(m.layout.Thumbs, t.Key+"."+t.Ext)
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		t.Size = st.Size()
		if t.AccessCount < 0 {
			t.AccessCount = 0
		}
		m.thumbs[t.Key] = t
	}
	// Seed staging metadata from the index, then reconcile with staging files.
	for _, info := range idx.Staging {
		if validStagingID(info.ID) {
			if info.ID == "" {
				continue
			}
			m.staging[info.ID] = info
		}
	}
	m.reconcileStagingLocked()
}

func (m *Manager) writeIndexLocked() error {
	idx := indexFile{Version: indexVersion}
	keys := make([]string, 0, len(m.entries))
	for k := range m.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := *m.entries[k]
		idx.Entries = append(idx.Entries, &e)
	}
	tkeys := make([]string, 0, len(m.thumbs))
	for k := range m.thumbs {
		tkeys = append(tkeys, k)
	}
	sort.Strings(tkeys)
	for _, k := range tkeys {
		t := *m.thumbs[k]
		idx.Thumbs = append(idx.Thumbs, &t)
	}
	ids := make([]string, 0, len(m.staging))
	for id := range m.staging {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		idx.Staging = append(idx.Staging, m.staging[id])
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteFileAtomic(m.layout, m.indexPath, raw, 0o600)
}

// ------------------------------------------------------------------ ReadRange

// ReadRange returns bytes from [offset, offset+length), using a cached full
// blob or cached streaming chunks. Missing blocks are fetched from reader and
// persisted atomically. The returned slice is shorter than length only at EOF.
func (m *Manager) ReadRange(ctx context.Context, accountID, path, version string, offset, length int64, reader func(off, length int64) ([]byte, error)) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, &model.PathError{Op: "cache read", Path: path, Err: model.ErrInvalidPath}
	}
	if length == 0 {
		return []byte{}, nil
	}
	path = normalizePath(path)
	key := entryKey(accountID, path, version)

	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()

	// Fast path: a cached full blob.
	if e := m.liveEntryLocked(key); e != nil && e.Kind == "full" {
		f, err := os.Open(m.fullPath(key))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				delete(m.entries, key)
			} else {
				return nil, err
			}
		} else {
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				return nil, err
			}
			size := st.Size()
			e.Size = size
			e.AccessCount++
			e.LastAccess = now
			if err := m.writeIndexLocked(); err != nil {
				return nil, err
			}
			if offset >= size {
				return []byte{}, nil
			}
			n := length
			if offset+n > size {
				n = size - offset
			}
			buf := make([]byte, n)
			rn, rerr := f.ReadAt(buf, offset)
			if rerr != nil && !errors.Is(rerr, io.EOF) {
				return nil, rerr
			}
			return buf[:rn], nil
		}
	}

	// Ensure a stale full entry that lost its blob is fully discarded.
	if e := m.entries[key]; e != nil && e.Kind == "full" {
		delete(m.entries, key)
		_ = os.RemoveAll(m.entryDir(key))
	}
	e := m.entries[key]
	if e != nil && e.Kind == "stream" && e.Size >= 0 {
		if offset >= e.Size {
			e.LastAccess = now
			e.AccessCount++
			if err := m.writeIndexLocked(); err != nil {
				return nil, err
			}
			return []byte{}, nil
		}
		if offset+length > e.Size {
			length = e.Size - offset
		}
	}

	blockSize := m.blockSize
	if blockSize <= 0 {
		blockSize = DefaultBlockSize
	}
	out := []byte{}
	readPos := offset
	remaining := length
	usedChunk := false
	fetchedChunk := false
	knownSize := int64(-1)
	eof := false

	for remaining > 0 && !eof {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blockIdx := readPos / blockSize
		blockStart := blockIdx * blockSize
		inBlock := readPos - blockStart
		reqLen := blockSize - inBlock
		if reqLen > remaining {
			reqLen = remaining
		}
		cp := m.chunkPath(key, blockIdx)
		data, rerr := os.ReadFile(cp)
		if rerr == nil {
			usedChunk = true
			if int64(len(data)) <= inBlock {
				knownSize = blockStart + int64(len(data))
				eof = true
				break
			}
			end := inBlock + reqLen
			if end > int64(len(data)) {
				end = int64(len(data))
			}
			out = append(out, data[inBlock:end]...)
			readPos += end - inBlock
			remaining -= end - inBlock
			if end < inBlock+reqLen {
				eof = true
			}
			if int64(len(data)) < blockSize {
				knownSize = blockStart + int64(len(data))
				if remaining > 0 && end == int64(len(data)) {
					eof = true
				}
			}
			continue
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return nil, rerr
		}

		// Missing block: fetch the whole block so future partial reads hit cache.
		if reader == nil {
			return nil, errors.New("cache: nil range reader")
		}
		data, err := reader(blockStart, blockSize)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			if e != nil && e.Size < 0 && knownSize < 0 {
				knownSize = blockStart
			}
			eof = true
			break
		}
		if int64(len(data)) > blockSize {
			data = data[:blockSize]
		}
		if err := paths.WriteFileAtomic(m.layout, cp, data, 0o600); err != nil {
			return nil, err
		}
		fetchedChunk = true
		if int64(len(data)) < blockSize {
			knownSize = blockStart + int64(len(data))
		}
		if int64(len(data)) <= inBlock {
			eof = true
			break
		}
		end := inBlock + reqLen
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		out = append(out, data[inBlock:end]...)
		readPos += end - inBlock
		remaining -= end - inBlock
		if end < inBlock+reqLen {
			eof = true
		}
		if int64(len(data)) < blockSize && remaining > 0 {
			eof = true
		}
	}

	if e == nil {
		if !usedChunk && !fetchedChunk {
			return out, nil
		}
		e = &contentEntry{
			Key:         key,
			AccountID:   accountID,
			Path:        path,
			Version:     version,
			Kind:        "stream",
			Class:       "stream",
			Size:        -1,
			LastAccess:  now,
			AccessCount: 1,
		}
		m.entries[key] = e
	} else {
		e.LastAccess = now
		e.AccessCount++
		if e.Kind == "" {
			e.Kind = "stream"
		}
		if e.Class == "" {
			e.Class = "stream"
		}
	}
	if knownSize >= 0 {
		e.Size = knownSize
	}
	if fetchedChunk {
		_ = m.evictForBudgetLocked(now, key)
	}
	if err := m.writeIndexLocked(); err != nil {
		return out, err
	}
	return out, nil
}

// ------------------------------------------------------------------ full/pin

// PromoteStaging atomically moves Staging/<stagingID>.part into the content
// cache as a full blob of class "hot" or "pinned".
func (m *Manager) PromoteStaging(stagingID, accountID, path, version, class string, size int64) error {
	if !validStagingID(stagingID) {
		return &model.PathError{Op: "promote staging", Path: stagingID, Err: model.ErrInvalidPath}
	}
	if class != "hot" && class != "pinned" {
		return fmt.Errorf("cache: invalid promotion class %q", class)
	}
	path = normalizePath(path)
	key := entryKey(accountID, path, version)

	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if _, ok := m.staging[stagingID]; !ok {
		return fmt.Errorf("%w: staging %s", model.ErrNotFound, stagingID)
	}
	part := m.stagingPartPath(stagingID)
	st, err := os.Stat(part)
	if err != nil {
		return fmt.Errorf("%w: staging file %s", model.ErrNotFound, stagingID)
	}
	if st.IsDir() {
		return fmt.Errorf("cache: staging path %s is a directory", stagingID)
	}
	newSize := st.Size()
	if size >= 0 && newSize == 0 && size > 0 {
		newSize = size
	}

	oldBytes := int64(0)
	if old := m.entries[key]; old != nil {
		oldBytes = m.entryBytesLocked(old)
	}
	// Evict other entries up front so a failed promotion leaves staging intact.
	need := func() (bool, error) {
		projected := m.totalContentBytesLocked() - oldBytes + newSize
		if projected > m.limits.ContentBytes {
			return true, nil
		}
		if m.limits.MinFreeBytes > 0 {
			free, err := freeBytesFn(m.layout.Root)
			if err == nil && free < m.limits.MinFreeBytes {
				return true, nil
			}
		}
		return false, nil
	}
	if err := m.evictForNeedLocked(now, key, need); err != nil {
		return err
	}

	// Replace old entry files (old chunks or old full blob) and rename staging.
	dir := m.entryDir(key)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	full := m.fullPath(key)
	if err := os.Rename(part, full); err != nil {
		// Windows cannot replace an existing target, though RemoveAll above
		// already removed it. Try once more after an explicit remove.
		if removeErr := os.Remove(full); removeErr == nil {
			if err2 := os.Rename(part, full); err2 == nil {
				err = nil
			}
		}
		if err != nil {
			return err
		}
	}
	_ = os.Remove(m.stagingMetaPath(stagingID))
	delete(m.staging, stagingID)

	hotUntil := time.Time{}
	if class == "hot" {
		hotUntil = now.Add(time.Duration(m.limits.HotRetentionDays) * 24 * time.Hour)
	}
	e := &contentEntry{
		Key:         key,
		AccountID:   accountID,
		Path:        path,
		Version:     version,
		Kind:        "full",
		Class:       class,
		Size:        newSize,
		LastAccess:  now,
		AccessCount: 1,
		HotUntil:    hotUntil,
	}
	m.entries[key] = e
	if err := m.writeIndexLocked(); err != nil {
		return err
	}
	return nil
}

// OpenFull opens the cached full blob if present.
func (m *Manager) OpenFull(accountID, path, version string) (io.ReadCloser, int64, bool, error) {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	if e == nil || e.Kind != "full" {
		return nil, 0, false, nil
	}
	f, err := os.Open(m.fullPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			delete(m.entries, key)
			return nil, 0, false, nil
		}
		return nil, 0, false, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, false, err
	}
	now := time.Now()
	e.Size = st.Size()
	e.LastAccess = now
	e.AccessCount++
	_ = m.writeIndexLocked()
	return f, st.Size(), true, nil
}

// ClassOf returns the entry class ("stream", "hot", "pinned") or "".
func (m *Manager) ClassOf(accountID, path, version string) string {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	if e == nil {
		return ""
	}
	return e.Class
}

// IsFull reports whether a cached full blob exists.
func (m *Manager) IsFull(accountID, path, version string) bool {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	return e != nil && e.Kind == "full"
}

// EntryInfo returns metadata about a cached entry.
func (m *Manager) EntryInfo(accountID, path, version string) (EntryInfo, bool) {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	if e == nil {
		return EntryInfo{}, false
	}
	return EntryInfo{
		AccountID:   e.AccountID,
		Path:        e.Path,
		Version:     e.Version,
		Kind:        e.Kind,
		Class:       e.Class,
		Size:        e.Size,
		Bytes:       m.entryBytesLocked(e),
		LastAccess:  e.LastAccess,
		AccessCount: e.AccessCount,
		HotUntil:    e.HotUntil,
	}, true
}

// DropEntry removes one cached content entry (and any cached thumbnail for the
// same account/path/version). Unknown entries are a no-op.
func (m *Manager) DropEntry(accountID, path, version string) error {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	if _, ok := m.entries[key]; ok {
		if err := m.evictEntryLocked(key); err != nil {
			return err
		}
		changed = true
	}
	if t, ok := m.thumbs[key]; ok {
		_ = os.Remove(m.thumbPath(t.Key, t.Ext))
		delete(m.thumbs, key)
		changed = true
	}
	if changed {
		return m.writeIndexLocked()
	}
	return nil
}

// Pin marks an already-hydrated full blob as pinned.
func (m *Manager) Pin(accountID, path, version string, size int64) error {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	if e == nil || e.Kind != "full" {
		return fmt.Errorf("%w: no cached full file for %s", model.ErrNotFound, path)
	}
	st, err := os.Stat(m.fullPath(key))
	if err != nil {
		return fmt.Errorf("%w: cached full file for %s", model.ErrNotFound, path)
	}
	actual := st.Size()
	if actual > m.limits.ContentBytes {
		return fmt.Errorf("%w: %s is larger than the content cache budget", model.ErrInsufficientStorage, path)
	}
	now := time.Now()
	prevClass := e.Class
	e.Class = "pinned"
	e.Size = actual
	e.LastAccess = now
	if err := m.evictForBudgetLocked(now, key); err != nil {
		e.Class = prevClass
		_ = m.writeIndexLocked()
		return err
	}
	return m.writeIndexLocked()
}

// Unpin demotes a pinned entry to hot while inside its retention window, or to
// stream otherwise.
func (m *Manager) Unpin(accountID, path, version string) error {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	if e == nil {
		return fmt.Errorf("%w: cache entry for %s", model.ErrNotFound, path)
	}
	now := time.Now()
	if !e.HotUntil.IsZero() && now.Before(e.HotUntil) {
		e.Class = "hot"
	} else {
		e.Class = "stream"
		e.HotUntil = time.Time{}
	}
	return m.writeIndexLocked()
}

// Pinned reports whether the entry is pinned.
func (m *Manager) Pinned(accountID, path, version string) bool {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.liveEntryLocked(key)
	return e != nil && e.Class == "pinned"
}

// ListPinned returns metadata for every pinned entry ordered by path.
func (m *Manager) ListPinned() []EntryInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []EntryInfo{}
	for k := range m.entries {
		e := m.liveEntryLocked(k)
		if e == nil || e.Class != "pinned" {
			continue
		}
		out = append(out, EntryInfo{
			AccountID:   e.AccountID,
			Path:        e.Path,
			Version:     e.Version,
			Kind:        e.Kind,
			Class:       e.Class,
			Size:        e.Size,
			Bytes:       m.entryBytesLocked(e),
			LastAccess:  e.LastAccess,
			AccessCount: e.AccessCount,
			HotUntil:    e.HotUntil,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// ------------------------------------------------------------------ budget

type evictionCandidate struct {
	e     *contentEntry
	phase int
}

func (m *Manager) sortedVictimsLocked(now time.Time, protectKey string) []*contentEntry {
	// The most recently touched/promoted fresh hot entry is protected.
	newestHotKey := ""
	var newestHot time.Time
	for _, e := range m.entries {
		if e.Class != "hot" {
			continue
		}
		fresh := !e.HotUntil.IsZero() && now.Before(e.HotUntil)
		if !fresh {
			continue
		}
		if newestHotKey == "" || e.LastAccess.After(newestHot) || (e.LastAccess.Equal(newestHot) && e.Key > newestHotKey) {
			newestHotKey = e.Key
			newestHot = e.LastAccess
		}
	}
	var streamProb, streamProt, expiredHot, freshHot []evictionCandidate
	for _, e := range m.entries {
		if e.Class == "pinned" {
			continue
		}
		if e.Key == protectKey {
			continue
		}
		switch e.Class {
		case "stream":
			if e.AccessCount < 2 {
				streamProb = append(streamProb, evictionCandidate{e, 0})
			} else {
				streamProt = append(streamProt, evictionCandidate{e, 1})
			}
		case "hot":
			expired := e.HotUntil.IsZero() || !now.Before(e.HotUntil)
			if expired {
				expiredHot = append(expiredHot, evictionCandidate{e, 2})
			} else if protectKey != "" || e.Key != newestHotKey {
				// When an explicit entry is protected (the one just promoted or
				// touched) it is the most recent entry; otherwise protect the
				// newest fresh hot entry from bleeding-edge eviction.
				freshHot = append(freshHot, evictionCandidate{e, 3})
			}
		default:
			// Unknown class: treat as probationary stream data.
			streamProb = append(streamProb, evictionCandidate{e, 0})
		}
	}
	sortPhase := func(list []evictionCandidate) {
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i].e, list[j].e
			if !a.LastAccess.Equal(b.LastAccess) {
				return a.LastAccess.Before(b.LastAccess)
			}
			return a.Key < b.Key
		})
	}
	sortPhase(streamProb)
	sortPhase(streamProt)
	sortPhase(expiredHot)
	sortPhase(freshHot)
	out := make([]*contentEntry, 0, len(streamProb)+len(streamProt)+len(expiredHot)+len(freshHot))
	for _, group := range [][]evictionCandidate{streamProb, streamProt, expiredHot, freshHot} {
		for _, c := range group {
			out = append(out, c.e)
		}
	}
	return out
}

func (m *Manager) evictEntryLocked(key string) error {
	if err := os.RemoveAll(m.entryDir(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(m.entries, key)
	return nil
}

func (m *Manager) evictForNeedLocked(now time.Time, protectKey string, need func() (bool, error)) error {
	needed, err := need()
	if err != nil {
		return err
	}
	if !needed {
		return nil
	}
	victims := m.sortedVictimsLocked(now, protectKey)
	changed := false
	evicted := 0
	var freed int64
	for _, v := range victims {
		needed, err = need()
		if err != nil {
			if changed {
				_ = m.writeIndexLocked()
			}
			return err
		}
		if !needed {
			break
		}
		if err := m.evictEntryLocked(v.Key); err != nil {
			if changed {
				_ = m.writeIndexLocked()
			}
			return err
		}
		changed = true
		evicted++
		if v.Size > 0 {
			freed += v.Size
		}
		debuglog.Logf("cache", "evict entry path=%s class=%s kind=%s size=%d victimsRemaining=%d", v.Path, v.Class, v.Kind, v.Size, len(victims)-evicted)
	}
	needed, err = need()
	if err != nil {
		if changed {
			_ = m.writeIndexLocked()
		}
		return err
	}
	if changed {
		if werr := m.writeIndexLocked(); werr != nil {
			return werr
		}
	}
	if changed {
		debuglog.Logf("cache", "eviction summary entries=%d freedBytes=%d protectKey=%s", evicted, freed, protectKey != "")
	}
	if needed {
		debuglog.Warnf("cache", "eviction insufficient entries=%d freedBytes=%d", evicted, freed)
		return fmt.Errorf("%w: cache budget cannot be satisfied", model.ErrInsufficientStorage)
	}
	return nil
}

func (m *Manager) evictForBudgetLocked(now time.Time, protectKey string) error {
	return m.evictForNeedLocked(now, protectKey, func() (bool, error) {
		if m.totalContentBytesLocked() > m.limits.ContentBytes {
			return true, nil
		}
		if m.limits.MinFreeBytes > 0 {
			free, err := freeBytesFn(m.layout.Root)
			if err == nil && free < m.limits.MinFreeBytes {
				return true, nil
			}
		}
		return false, nil
	})
}

// EnforceBudget evicts non-pinned entries until content fits ContentBytes and
// disk free space is at least MinFreeBytes. Returns ErrInsufficientStorage if
// the limits still cannot be satisfied.
func (m *Manager) EnforceBudget(now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.evictForBudgetLocked(now, "")
}

// ------------------------------------------------------------------ clear/close

func (m *Manager) clearThumbsLocked() error {
	for key, t := range m.thumbs {
		_ = os.Remove(filepath.Join(m.layout.Thumbs, t.Key+"."+t.Ext))
		delete(m.thumbs, key)
	}
	// Remove any orphan files left in the thumbnail directory.
	if des, err := os.ReadDir(m.layout.Thumbs); err == nil {
		for _, de := range des {
			_ = os.RemoveAll(filepath.Join(m.layout.Thumbs, de.Name()))
		}
	}
	return nil
}

// Clear removes cached data by kind: "thumbs", "content", or "all"
// (content + thumbs). Pinned content entries and dirty staging files are
// always preserved so user data is never discarded by a cache clear.
func (m *Manager) Clear(kind string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	debuglog.Logf("cache", "clear kind=%s entries=%d thumbs=%d", kind, len(m.entries), len(m.thumbs))
	switch kind {
	case "thumbs":
		if err := m.clearThumbsLocked(); err != nil {
			return err
		}
		return m.writeIndexLocked()
	case "content":
		for key, e := range m.entries {
			if e.Class == "pinned" {
				continue
			}
			if err := m.evictEntryLocked(key); err != nil {
				return err
			}
		}
		return m.writeIndexLocked()
	case "all":
		for key, e := range m.entries {
			if e.Class == "pinned" {
				continue
			}
			if err := m.evictEntryLocked(key); err != nil {
				return err
			}
		}
		if err := m.clearThumbsLocked(); err != nil {
			return err
		}
		return m.writeIndexLocked()
	default:
		return &model.PathError{Op: "clear cache", Path: kind, Err: model.ErrInvalidPath}
	}
}

// InvalidatePath drops cached content and thumbnails for a path (and its
// descendants when recursive). Pinned entries are also dropped because the
// backing remote file no longer exists or moved.
func (m *Manager) InvalidatePath(accountID, path string, recursive bool) error {
	path = normalizePath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	match := func(p string) bool {
		if p == path {
			return true
		}
		if !recursive {
			return false
		}
		if path == "/" {
			return strings.HasPrefix(p, "/")
		}
		return strings.HasPrefix(p, path+"/")
	}
	for key, e := range m.entries {
		if e.AccountID == accountID && match(e.Path) {
			if err := m.evictEntryLocked(key); err != nil {
				return err
			}
			changed = true
		}
	}
	for key, t := range m.thumbs {
		if t.AccountID == accountID && match(t.Path) {
			_ = os.Remove(filepath.Join(m.layout.Thumbs, t.Key+"."+t.Ext))
			delete(m.thumbs, key)
			changed = true
		}
	}
	if changed {
		return m.writeIndexLocked()
	}
	return nil
}

// Stats returns cache usage statistics. Sizes are measured from the actual
// files on disk and dirty staging metadata is reconciled first.
func (m *Manager) Stats(now time.Time) model.CacheStats {
	_ = now
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reconcileStagingLocked()
	stats := model.CacheStats{
		Root:                m.layout.Root,
		CacheLimitBytes:     m.limits.ContentBytes,
		ThumbnailLimitBytes: m.limits.ThumbnailBytes,
		ContentEntryCount:   len(m.entries),
	}
	for _, e := range m.entries {
		b := m.entryBytesLocked(e)
		stats.ContentBytes += b
		switch e.Class {
		case "hot":
			stats.HotBytes += b
		case "pinned":
			stats.PinnedBytes += b
			stats.PinnedCount++
		case "stream":
			stats.StreamBytes += b
		default:
			stats.StreamBytes += b
		}
	}
	for _, t := range m.thumbs {
		if st, err := os.Stat(filepath.Join(m.layout.Thumbs, t.Key+"."+t.Ext)); err == nil && !st.IsDir() {
			stats.ThumbnailBytes += st.Size()
		}
	}
	stats.ThumbnailCount = len(m.thumbs)
	for id, info := range m.staging {
		if st, err := os.Stat(m.stagingPartPath(id)); err == nil && !st.IsDir() {
			stats.StagingBytes += st.Size()
		} else {
			stats.StagingBytes += info.Size
		}
	}
	stats.TotalBytes = stats.ContentBytes + stats.ThumbnailBytes + stats.StagingBytes
	if free, err := freeBytesFn(m.layout.Root); err == nil {
		stats.FreeBytes = free
	}
	return stats
}

// Close flushes the index. Dirty staging files are intentionally left intact.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writeIndexLocked()
}
