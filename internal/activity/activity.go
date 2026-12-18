// Package activity tracks in-flight and historical file transfers for the
// bottom activity bar and the right-sidebar transfer list.
package activity

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const (
	defaultHistoryLimit = 500
	sampleWindow        = 6 * time.Second
	minSpeedSamples     = 3
)

type sample struct {
	at    time.Time
	bytes int64
}

type activeEntry struct {
	rec     model.TransferRecord
	samples []sample
}

// Tracker is a concurrency-safe transfer activity tracker. Active transfers
// live in memory; finished transfers are persisted to a history file.
type Tracker struct {
	mu           sync.Mutex
	layout       paths.Layout
	historyLimit int
	historyPath  string
	active       map[string]*activeEntry
	history      []model.TransferRecord
	now          func() time.Time
}

// NewTracker creates a tracker rooted in the given layout. historyLimit is
// clamped to 500 when <= 0. Existing history is loaded from
// <State>/transfers/history.json; corrupt files are ignored.
func NewTracker(layout paths.Layout, historyLimit int) (*Tracker, error) {
	if historyLimit <= 0 {
		historyLimit = defaultHistoryLimit
	}
	t := &Tracker{
		layout:       layout,
		historyLimit: historyLimit,
		historyPath:  filepath.Join(layout.State, "transfers", "history.json"),
		active:       make(map[string]*activeEntry),
		history:      make([]model.TransferRecord, 0),
		now:          time.Now,
	}
	if err := os.MkdirAll(filepath.Dir(t.historyPath), 0o700); err != nil {
		return nil, fmt.Errorf("create transfers dir: %w", err)
	}
	if err := t.loadHistory(); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Tracker) nowUTC() time.Time {
	now := time.Now
	if t.now != nil {
		now = t.now
	}
	return now().UTC()
}

func (t *Tracker) loadHistory() error {
	data, err := os.ReadFile(t.historyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		// Unreadable history should not prevent the app from starting.
		return nil
	}
	var records []model.TransferRecord
	if err := json.Unmarshal(data, &records); err != nil {
		// Corrupt history: start empty without crashing or clobbering the file
		// until the next write.
		t.history = make([]model.TransferRecord, 0)
		return nil
	}
	if records == nil {
		records = make([]model.TransferRecord, 0)
	}
	changed := false
	now := t.nowUTC()
	for i := range records {
		rec := &records[i]
		if rec.FinishedAt == nil || isInterruptedStatus(rec.Status) {
			finished := rec.FinishedAt
			if finished == nil {
				switch {
				case !rec.UpdatedAt.IsZero():
					ts := rec.UpdatedAt.UTC()
					finished = &ts
				case !rec.StartedAt.IsZero():
					ts := rec.StartedAt.UTC()
					finished = &ts
				default:
					ts := now
					finished = &ts
				}
			} else {
				ts := finished.UTC()
				finished = &ts
			}
			rec.Status = "failed"
			rec.Error = "Interrupted by app exit"
			rec.FinishedAt = finished
			rec.UpdatedAt = *finished
			rec.BytesPerSecond = 0
			changed = true
		} else if loc := rec.FinishedAt.Location(); loc != time.UTC {
			ts := rec.FinishedAt.UTC()
			rec.FinishedAt = &ts
		}
	}
	sortHistory(records)
	if len(records) > t.historyLimit {
		records = records[:t.historyLimit]
		changed = true
	}
	t.history = records
	if changed {
		if err := t.persistLocked(); err != nil {
			return err
		}
	}
	return nil
}

func isInterruptedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "queued", "verifying":
		return true
	default:
		return false
	}
}

func sortHistory(records []model.TransferRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		return historyTime(records[i]).After(historyTime(records[j]))
	})
}

func historyTime(rec model.TransferRecord) time.Time {
	if rec.FinishedAt != nil {
		return *rec.FinishedAt
	}
	if !rec.StartedAt.IsZero() {
		return rec.StartedAt
	}
	return rec.UpdatedAt
}

func cloneRecord(rec model.TransferRecord) model.TransferRecord {
	c := rec
	if rec.FinishedAt != nil {
		ts := *rec.FinishedAt
		c.FinishedAt = &ts
	}
	return c
}

func newTransferID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("tr_%d", time.Now().UnixNano())
	}
	return "tr_" + hex.EncodeToString(b[:])
}

func (t *Tracker) idExistsLocked(id string) bool {
	if _, ok := t.active[id]; ok {
		return true
	}
	for i := range t.history {
		if t.history[i].ID == id {
			return true
		}
	}
	return false
}

func clampTransferred(rec *model.TransferRecord, transferred int64) {
	if transferred < 0 {
		transferred = 0
	}
	if rec.TotalBytes > 0 && transferred > rec.TotalBytes {
		transferred = rec.TotalBytes
	}
	rec.TransferredBytes = transferred
}

// Start registers a new active transfer and returns its normalized record.
func (t *Tracker) Start(rec model.TransferRecord) model.TransferRecord {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.nowUTC()
	if rec.ID == "" {
		for {
			id := newTransferID()
			if !t.idExistsLocked(id) {
				rec.ID = id
				break
			}
		}
	}
	if rec.Status == "" {
		rec.Status = "running"
	}
	clampTransferred(&rec, rec.TransferredBytes)
	rec.StartedAt = now
	rec.UpdatedAt = now
	rec.FinishedAt = nil
	rec.BytesPerSecond = 0

	entry := &activeEntry{
		rec:     cloneRecord(rec),
		samples: []sample{{at: now, bytes: rec.TransferredBytes}},
	}
	t.active[rec.ID] = entry
	return cloneRecord(rec)
}

// Progress updates transferred bytes and the rolling transfer speed.
func (t *Tracker) Progress(id string, transferred int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.active[id]
	if !ok {
		return
	}
	now := t.nowUTC()
	if transferred < 0 {
		transferred = 0
	}
	if entry.rec.TotalBytes > 0 && transferred > entry.rec.TotalBytes {
		transferred = entry.rec.TotalBytes
	}
	if transferred < entry.rec.TransferredBytes {
		transferred = entry.rec.TransferredBytes
	}
	entry.rec.TransferredBytes = transferred
	entry.rec.UpdatedAt = now

	entry.samples = append(entry.samples, sample{at: now, bytes: transferred})
	cutoff := now.Add(-sampleWindow)
	first := 0
	for first < len(entry.samples) && entry.samples[first].at.Before(cutoff) {
		first++
	}
	if first > 0 {
		entry.samples = append(entry.samples[:0], entry.samples[first:]...)
	}

	if len(entry.samples) < minSpeedSamples {
		entry.rec.BytesPerSecond = 0
		return
	}
	oldest := entry.samples[0]
	latest := entry.samples[len(entry.samples)-1]
	dt := latest.at.Sub(oldest.at).Seconds()
	if dt <= 0 {
		entry.rec.BytesPerSecond = 0
		return
	}
	delta := latest.bytes - oldest.bytes
	if delta < 0 {
		delta = 0
	}
	// Smooth very short intervals by treating them as at least one second.
	if dt < 1 {
		dt = 1
	}
	entry.rec.BytesPerSecond = float64(delta) / dt
}

// SetStatus updates the status and error text of an active transfer without
// finishing it.
func (t *Tracker) SetStatus(id, status, errMsg string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.active[id]
	if !ok {
		return
	}
	entry.rec.Status = status
	entry.rec.Error = errMsg
	entry.rec.UpdatedAt = t.nowUTC()
}

// Complete marks an active transfer as completed and moves it to history.
func (t *Tracker) Complete(id string, verified bool, sha256, verification string, resumed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.active[id]
	if !ok {
		return
	}
	now := t.nowUTC()
	rec := entry.rec
	rec.Status = "completed"
	rec.Error = ""
	rec.Verified = verified
	rec.SHA256 = sha256
	rec.Verification = verification
	rec.Resumed = resumed
	rec.FinishedAt = &now
	rec.UpdatedAt = now
	if rec.TotalBytes > 0 {
		rec.TransferredBytes = rec.TotalBytes
	}
	rec.BytesPerSecond = 0
	t.finishLocked(id, rec)
}

// Fail marks an active transfer as failed and moves it to history.
func (t *Tracker) Fail(id, errMsg string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.active[id]
	if !ok {
		return
	}
	now := t.nowUTC()
	rec := entry.rec
	rec.Status = "failed"
	rec.Error = errMsg
	rec.FinishedAt = &now
	rec.UpdatedAt = now
	rec.BytesPerSecond = 0
	t.finishLocked(id, rec)
}

// Cancel marks an active transfer as canceled and moves it to history.
func (t *Tracker) Cancel(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.active[id]
	if !ok {
		return
	}
	now := t.nowUTC()
	rec := entry.rec
	rec.Status = "canceled"
	rec.Error = "Canceled"
	rec.FinishedAt = &now
	rec.UpdatedAt = now
	rec.BytesPerSecond = 0
	t.finishLocked(id, rec)
}

func (t *Tracker) finishLocked(id string, rec model.TransferRecord) {
	delete(t.active, id)
	t.history = append([]model.TransferRecord{cloneRecord(rec)}, t.history...)
	if len(t.history) > t.historyLimit {
		t.history = t.history[:t.historyLimit]
	}
	_ = t.persistLocked()
}

// Get returns a copy of an active or historical transfer.
func (t *Tracker) Get(id string) (model.TransferRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if entry, ok := t.active[id]; ok {
		return cloneRecord(entry.rec), true
	}
	for i := range t.history {
		if t.history[i].ID == id {
			return cloneRecord(t.history[i]), true
		}
	}
	return model.TransferRecord{}, false
}

// List returns active transfers (newest started first) followed by history
// (newest finished first). limit <= 0 returns all records.
func (t *Tracker) List(limit int) []model.TransferRecord {
	t.mu.Lock()
	defer t.mu.Unlock()

	active := make([]model.TransferRecord, 0, len(t.active))
	for _, entry := range t.active {
		active = append(active, cloneRecord(entry.rec))
	}
	sort.Slice(active, func(i, j int) bool {
		if !active[i].StartedAt.Equal(active[j].StartedAt) {
			return active[i].StartedAt.After(active[j].StartedAt)
		}
		return active[i].ID < active[j].ID
	})

	history := make([]model.TransferRecord, len(t.history))
	for i := range t.history {
		history[i] = cloneRecord(t.history[i])
	}
	sortHistory(history)

	total := len(active) + len(history)
	if limit > 0 && limit < total {
		total = limit
	}
	out := make([]model.TransferRecord, 0, total)
	for _, rec := range active {
		if len(out) >= total {
			break
		}
		out = append(out, rec)
	}
	for _, rec := range history {
		if len(out) >= total {
			break
		}
		out = append(out, rec)
	}
	return out
}

// Summary aggregates active transfer counts, bandwidth and pending bytes as
// well as historical completion statistics.
func (t *Tracker) Summary() model.TransferSummary {
	t.mu.Lock()
	defer t.mu.Unlock()

	var s model.TransferSummary
	for _, entry := range t.active {
		rec := entry.rec
		s.ActiveCount++
		switch rec.Kind {
		case "upload":
			s.ActiveUploads++
			s.UploadBytesPerSec += rec.BytesPerSecond
		case "download":
			s.ActiveDownloads++
			s.DownloadBytesPerSec += rec.BytesPerSecond
		}
		if rec.TotalBytes > 0 {
			pending := rec.TotalBytes - rec.TransferredBytes
			if pending > 0 {
				s.PendingBytes += pending
			}
		}
	}
	s.TotalBytesPerSec = s.UploadBytesPerSec + s.DownloadBytesPerSec
	s.HistoryCount = len(t.history)
	for i := range t.history {
		switch t.history[i].Status {
		case "completed":
			s.CompletedCount++
		case "failed":
			s.FailedCount++
		}
	}
	return s
}

// ClearHistory removes all finished transfer history and persists the empty
// history file.
func (t *Tracker) ClearHistory() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.history = make([]model.TransferRecord, 0)
	return t.persistLocked()
}

// Close flushes the current history to disk.
func (t *Tracker) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.persistLocked()
}

func (t *Tracker) persistLocked() error {
	if len(t.history) > t.historyLimit {
		t.history = t.history[:t.historyLimit]
	}
	history := t.history
	if history == nil {
		history = make([]model.TransferRecord, 0)
	}
	data, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal transfer history: %w", err)
	}
	if err := paths.WriteFileAtomic(t.layout, t.historyPath, data, 0o600); err != nil {
		return fmt.Errorf("write transfer history: %w", err)
	}
	return nil
}
