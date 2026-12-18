package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

type thumbEntry struct {
	Key         string    `json:"key"`
	AccountID   string    `json:"accountId"`
	Path        string    `json:"path"`
	Version     string    `json:"version"`
	Ext         string    `json:"ext"`
	Size        int64     `json:"size"`
	LastAccess  time.Time `json:"lastAccess"`
	AccessCount int       `json:"accessCount"`
}

func normalizeThumbExt(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch ext {
	case "webp":
		return "webp"
	case "jpg", "jpeg", "image/jpeg":
		return "jpg"
	default:
		return "jpg"
	}
}

func (m *Manager) thumbPath(key, ext string) string {
	return filepath.Join(m.layout.Thumbs, key+"."+ext)
}

func (m *Manager) thumbTotalLocked() int64 {
	var total int64
	for _, t := range m.thumbs {
		total += t.Size
	}
	return total
}

func (m *Manager) thumbEntriesForEvictionLocked(excludeKey string) []*thumbEntry {
	var probation, protected []*thumbEntry
	for _, t := range m.thumbs {
		if t.Key == excludeKey {
			continue
		}
		if t.AccessCount < 2 {
			probation = append(probation, t)
		} else {
			protected = append(protected, t)
		}
	}
	sortList := func(list []*thumbEntry) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].LastAccess.Equal(list[j].LastAccess) {
				return list[i].LastAccess.Before(list[j].LastAccess)
			}
			return list[i].Key < list[j].Key
		})
	}
	sortList(probation)
	sortList(protected)
	return append(probation, protected...)
}

// PutThumbnail stores a single persistent 720p thumbnail tier while enforcing
// the separate thumbnail budget with a segmented 2Q/LRU eviction policy.
func (m *Manager) PutThumbnail(accountID, path, version string, data []byte, ext string) (string, error) {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	ext = normalizeThumbExt(ext)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.limits.ThumbnailsEnabled || m.limits.ThumbnailBytes <= 0 {
		return "", fmt.Errorf("%w: thumbnails are disabled", model.ErrNotSupported)
	}
	newSize := int64(len(data))
	if newSize > m.limits.ThumbnailBytes {
		return "", fmt.Errorf("%w: thumbnail exceeds thumbnail cache budget", model.ErrInsufficientStorage)
	}
	now := time.Now()
	var oldSize int64
	if old := m.thumbs[key]; old != nil {
		oldSize = old.Size
	}
	projected := m.thumbTotalLocked() - oldSize + newSize
	evicted := false
	for projected > m.limits.ThumbnailBytes {
		victims := m.thumbEntriesForEvictionLocked(key)
		if len(victims) == 0 {
			return "", fmt.Errorf("%w: thumbnail cache budget cannot be satisfied", model.ErrInsufficientStorage)
		}
		v := victims[0]
		debuglog.Logf("cache", "evict thumbnail path=%s size=%d accessCount=%d", v.Path, v.Size, v.AccessCount)
		_ = os.Remove(m.thumbPath(v.Key, v.Ext))
		delete(m.thumbs, v.Key)
		projected -= v.Size
		evicted = true
	}
	if old := m.thumbs[key]; old != nil && old.Ext != ext {
		_ = os.Remove(m.thumbPath(old.Key, old.Ext))
	}
	target := m.thumbPath(key, ext)
	if err := paths.WriteFileAtomic(m.layout, target, data, 0o600); err != nil {
		if evicted {
			_ = m.writeIndexLocked()
		}
		return "", err
	}
	m.thumbs[key] = &thumbEntry{
		Key:         key,
		AccountID:   accountID,
		Path:        path,
		Version:     version,
		Ext:         ext,
		Size:        newSize,
		LastAccess:  now,
		AccessCount: 1,
	}
	if err := m.writeIndexLocked(); err != nil {
		return target, err
	}
	return target, nil
}

// ThumbnailPath returns the path of a cached thumbnail and touches its access
// metadata.
func (m *Manager) ThumbnailPath(accountID, path, version string) (string, bool) {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.thumbs[key]
	if t == nil {
		return "", false
	}
	p := m.thumbPath(t.Key, t.Ext)
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		delete(m.thumbs, key)
		_ = m.writeIndexLocked()
		return "", false
	}
	t.LastAccess = time.Now()
	t.AccessCount++
	_ = m.writeIndexLocked()
	return p, true
}

// ThumbnailData returns cached thumbnail bytes and touches access metadata.
func (m *Manager) ThumbnailData(accountID, path, version string) ([]byte, bool) {
	path = normalizePath(path)
	key := entryKey(accountID, path, version)
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.thumbs[key]
	if t == nil {
		return nil, false
	}
	p := m.thumbPath(t.Key, t.Ext)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			delete(m.thumbs, key)
			_ = m.writeIndexLocked()
		}
		return nil, false
	}
	t.LastAccess = time.Now()
	t.AccessCount++
	t.Size = int64(len(data))
	_ = m.writeIndexLocked()
	return data, true
}
