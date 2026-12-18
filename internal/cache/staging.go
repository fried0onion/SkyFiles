package cache

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func (m *Manager) stagingPartPath(id string) string {
	return filepath.Join(m.layout.Staging, id+".part")
}

func (m *Manager) stagingMetaPath(id string) string {
	return filepath.Join(m.layout.Staging, id+".json")
}

func newStagingID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("stg_%d", time.Now().UnixNano())
	}
	return "stg_" + hex.EncodeToString(b[:])
}

func (m *Manager) writeStagingMetaLocked(info model.StagingInfo) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteFileAtomic(m.layout, m.stagingMetaPath(info.ID), raw, 0o600)
}

// reconcileStagingLocked aligns in-memory staging records with the files on
// disk: metadata written after the last index checkpoint is picked up, stale
// metadata without a .part file is dropped and orphan .part files (dirty data
// after a crash) are preserved and given a synthetic record.
func (m *Manager) reconcileStagingLocked() bool {
	changed := false
	des, err := os.ReadDir(m.layout.Staging)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	hasMeta := map[string]bool{}
	hasPart := map[string]bool{}
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		switch {
		case strings.HasSuffix(name, ".json"):
			id := strings.TrimSuffix(name, ".json")
			if !validStagingID(id) {
				continue
			}
			hasMeta[id] = true
			raw, err := os.ReadFile(filepath.Join(m.layout.Staging, name))
			if err != nil {
				continue
			}
			var info model.StagingInfo
			if err := json.Unmarshal(raw, &info); err != nil {
				continue
			}
			info.ID = id
			m.staging[id] = info
			changed = true
		case strings.HasSuffix(name, ".part"):
			id := strings.TrimSuffix(name, ".part")
			if validStagingID(id) {
				hasPart[id] = true
			}
		}
	}
	// Drop records whose part file vanished and refresh sizes from disk.
	for id, info := range m.staging {
		partPath := m.stagingPartPath(id)
		st, err := os.Stat(partPath)
		if err != nil || st.IsDir() {
			delete(m.staging, id)
			_ = os.Remove(m.stagingMetaPath(id))
			changed = true
			continue
		}
		if !hasPart[id] {
			hasPart[id] = true
		}
		// Trust the bytes on disk unless the part is still empty while metadata
		// was explicitly advanced (e.g. a metadata-only update).
		sizeChanged := info.Size != st.Size() && !(st.Size() == 0 && info.Size > 0)
		if sizeChanged || info.ModifiedAt.IsZero() || info.ID == "" {
			if sizeChanged {
				info.Size = st.Size()
			}
			if info.ID == "" {
				info.ID = id
			}
			if info.ModifiedAt.IsZero() {
				info.ModifiedAt = st.ModTime().UTC()
			}
			m.staging[id] = info
			changed = true
		}
		if !hasMeta[id] || sizeChanged {
			_ = m.writeStagingMetaLocked(info)
		}
	}
	// Adopt orphan .part files left by a crash.
	for id := range hasPart {
		if _, ok := m.staging[id]; ok {
			continue
		}
		st, err := os.Stat(m.stagingPartPath(id))
		if err != nil || st.IsDir() {
			continue
		}
		info := model.StagingInfo{
			ID:         id,
			Size:       st.Size(),
			ModifiedAt: st.ModTime().UTC(),
		}
		m.staging[id] = info
		_ = m.writeStagingMetaLocked(info)
		changed = true
	}
	return changed
}

// CreateStaging reserves a new empty staging file beneath layout.Staging and
// records its metadata both in the in-memory index and as a per-entry journal
// so it can be recovered after a crash. The leaseID links the dirty staging
// data to its owning lease when one exists.
func (m *Manager) CreateStaging(accountID, path string, leaseID string) (string, error) {
	path = normalizePath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	var id string
	var f *os.File
	for attempts := 0; attempts < 16; attempts++ {
		id = newStagingID()
		if _, exists := m.staging[id]; exists {
			continue
		}
		partPath := m.stagingPartPath(id)
		var err error
		f, err = os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		break
	}
	if f == nil {
		return "", errors.New("cache: could not allocate staging id")
	}
	_ = f.Close()
	now := time.Now().UTC()
	info := model.StagingInfo{
		ID:         id,
		AccountID:  accountID,
		Path:       path,
		Size:       0,
		ModifiedAt: now,
		LeaseID:    leaseID,
	}
	m.staging[id] = info
	if err := m.writeStagingMetaLocked(info); err != nil {
		delete(m.staging, id)
		_ = os.Remove(m.stagingPartPath(id))
		return "", err
	}
	if err := m.writeIndexLocked(); err != nil {
		delete(m.staging, id)
		_ = os.Remove(m.stagingPartPath(id))
		_ = os.Remove(m.stagingMetaPath(id))
		return "", err
	}
	return id, nil
}

// StagingPath returns the path of the staging .part file.
func (m *Manager) StagingPath(id string) (string, error) {
	if !validStagingID(id) {
		return "", &model.PathError{Op: "staging path", Path: id, Err: model.ErrInvalidPath}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.staging[id]; !ok {
		return "", fmt.Errorf("%w: staging %s", model.ErrNotFound, id)
	}
	return m.stagingPartPath(id), nil
}

// StageInfo returns metadata for one staging entry.
func (m *Manager) StageInfo(id string) (model.StagingInfo, error) {
	if !validStagingID(id) {
		return model.StagingInfo{}, &model.PathError{Op: "stage info", Path: id, Err: model.ErrInvalidPath}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.staging[id]
	if !ok {
		return model.StagingInfo{}, fmt.Errorf("%w: staging %s", model.ErrNotFound, id)
	}
	return info, nil
}

// UpdateStagingSize records the current size of a dirty staging file.
func (m *Manager) UpdateStagingSize(id string, size int64) error {
	if !validStagingID(id) {
		return &model.PathError{Op: "update staging", Path: id, Err: model.ErrInvalidPath}
	}
	if size < 0 {
		return &model.PathError{Op: "update staging", Path: id, Err: model.ErrInvalidPath}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.staging[id]
	if !ok {
		return fmt.Errorf("%w: staging %s", model.ErrNotFound, id)
	}
	info.Size = size
	info.ModifiedAt = time.Now().UTC()
	m.staging[id] = info
	if err := m.writeStagingMetaLocked(info); err != nil {
		return err
	}
	return m.writeIndexLocked()
}

// DiscardStaging deletes a staging entry, its .part data and its metadata
// journal. Unknown IDs are a no-op, and invalid IDs return an invalid-path
// error.
func (m *Manager) DiscardStaging(id string) error {
	if !validStagingID(id) {
		return &model.PathError{Op: "discard staging", Path: id, Err: model.ErrInvalidPath}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, existed := m.staging[id]
	delete(m.staging, id)
	var firstErr error
	if err := os.Remove(m.stagingPartPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		firstErr = err
	}
	if err := os.Remove(m.stagingMetaPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		if firstErr == nil {
			firstErr = err
		}
	}
	if existed {
		if err := m.writeIndexLocked(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ListStaging returns staging metadata reconciled with the files on disk,
// newest first.
func (m *Manager) ListStaging() []model.StagingInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reconcileStagingLocked() {
		_ = m.writeIndexLocked()
	}
	out := make([]model.StagingInfo, 0, len(m.staging))
	for _, info := range m.staging {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ModifiedAt.Equal(out[j].ModifiedAt) {
			return out[i].ModifiedAt.After(out[j].ModifiedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// StagingSize returns the total bytes currently held in dirty staging files.
func (m *Manager) StagingSize() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reconcileStagingLocked() {
		_ = m.writeIndexLocked()
	}
	var total int64
	for id := range m.staging {
		if st, err := os.Stat(m.stagingPartPath(id)); err == nil && !st.IsDir() {
			total += st.Size()
		}
	}
	return total
}
