package activity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func newTestTracker(t *testing.T, root string, limit int) (*Tracker, paths.Layout, *time.Time) {
	t.Helper()
	layout := paths.New(root)
	tr, err := NewTracker(layout, limit)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tr.now = func() time.Time { return now }
	return tr, layout, &now
}

func TestStartProgressSummarySpeed(t *testing.T) {
	tr, layout, now := newTestTracker(t, t.TempDir(), 0)

	rec := tr.Start(model.TransferRecord{
		Kind:             "upload",
		Name:             "photo.jpg",
		TotalBytes:       1000,
		TransferredBytes: -5,
	})
	if !strings.HasPrefix(rec.ID, "tr_") || len(rec.ID) <= len("tr_") {
		t.Fatalf("unexpected id %q", rec.ID)
	}
	if rec.Status != "running" {
		t.Fatalf("status = %q, want running", rec.Status)
	}
	if !rec.StartedAt.Equal(*now) || !rec.UpdatedAt.Equal(*now) {
		t.Fatalf("times = %v/%v, want %v", rec.StartedAt, rec.UpdatedAt, *now)
	}
	if rec.TransferredBytes != 0 {
		t.Fatalf("transferred = %d, want 0", rec.TransferredBytes)
	}

	*now = now.Add(time.Second)
	tr.Progress(rec.ID, 120)
	got, ok := tr.Get(rec.ID)
	if !ok {
		t.Fatal("record not found after Progress")
	}
	if got.TransferredBytes != 120 {
		t.Fatalf("transferred = %d, want 120", got.TransferredBytes)
	}
	if got.BytesPerSecond != 0 {
		t.Fatalf("speed = %v, want 0 before three samples", got.BytesPerSecond)
	}

	*now = now.Add(time.Second)
	tr.Progress(rec.ID, 300)
	got, _ = tr.Get(rec.ID)
	if got.BytesPerSecond != 150 {
		t.Fatalf("speed = %v, want 150", got.BytesPerSecond)
	}

	sum := tr.Summary()
	if sum.ActiveCount != 1 || sum.ActiveUploads != 1 || sum.ActiveDownloads != 0 {
		t.Fatalf("summary active counts = %+v", sum)
	}
	if sum.UploadBytesPerSec != 150 || sum.TotalBytesPerSec != 150 {
		t.Fatalf("summary bandwidth = %+v", sum)
	}
	if sum.PendingBytes != 700 {
		t.Fatalf("pending = %d, want 700", sum.PendingBytes)
	}

	// Monotonic clamp and upper clamp.
	tr.Progress(rec.ID, 50)
	got, _ = tr.Get(rec.ID)
	if got.TransferredBytes != 300 {
		t.Fatalf("transferred moved backwards to %d", got.TransferredBytes)
	}
	tr.Progress(rec.ID, 5000)
	got, _ = tr.Get(rec.ID)
	if got.TransferredBytes != 1000 {
		t.Fatalf("transferred = %d, want clamped 1000", got.TransferredBytes)
	}

	// Download speed aggregates separately.
	*now = now.Add(10 * time.Second)
	dl := tr.Start(model.TransferRecord{Kind: "download", Name: "movie.mkv", TotalBytes: 0})
	tr.Progress(dl.ID, 100)
	*now = now.Add(time.Second)
	tr.Progress(dl.ID, 200)
	*now = now.Add(time.Second)
	tr.Progress(dl.ID, 400)
	sum = tr.Summary()
	if sum.ActiveCount != 2 || sum.ActiveUploads != 1 || sum.ActiveDownloads != 1 {
		t.Fatalf("summary counts = %+v", sum)
	}
	if sum.DownloadBytesPerSec != 200 || sum.UploadBytesPerSec != 500 {
		t.Fatalf("summary bandwidth = %+v", sum)
	}
	if sum.TotalBytesPerSec != sum.UploadBytesPerSec+sum.DownloadBytesPerSec {
		t.Fatalf("total speed = %v, want %v", sum.TotalBytesPerSec, sum.UploadBytesPerSec+sum.DownloadBytesPerSec)
	}

	// Only state/transfers/history.json may be used for persistence.
	historyPath := filepath.Join(layout.State, "transfers", "history.json")
	if _, err := os.Stat(historyPath); !os.IsNotExist(err) {
		t.Fatalf("active transfers should not be persisted yet: %v", err)
	}
}

func TestCompleteMovesToHistoryAndPersists(t *testing.T) {
	root := t.TempDir()
	tr, layout, now := newTestTracker(t, root, 0)

	rec := tr.Start(model.TransferRecord{
		Kind:       "upload",
		AccountID:  "acc_1",
		Name:       "data.bin",
		TotalBytes: 500,
	})
	*now = now.Add(2 * time.Second)
	tr.Progress(rec.ID, 200)
	tr.Complete(rec.ID, true, "abcdef", "sha256", true)

	got, ok := tr.Get(rec.ID)
	if !ok {
		t.Fatal("completed record missing")
	}
	if got.Status != "completed" || !got.Verified || got.SHA256 != "abcdef" || got.Verification != "sha256" || !got.Resumed {
		t.Fatalf("completed record = %+v", got)
	}
	if got.TransferredBytes != 500 {
		t.Fatalf("transferred = %d, want 500", got.TransferredBytes)
	}
	if got.BytesPerSecond != 0 {
		t.Fatalf("speed = %v, want 0", got.BytesPerSecond)
	}
	if got.FinishedAt == nil || !got.FinishedAt.Equal(*now) {
		t.Fatalf("finishedAt = %v, want %v", got.FinishedAt, *now)
	}

	sum := tr.Summary()
	if sum.ActiveCount != 0 || sum.HistoryCount != 1 || sum.CompletedCount != 1 || sum.FailedCount != 0 {
		t.Fatalf("summary = %+v", sum)
	}

	historyPath := filepath.Join(layout.State, "transfers", "history.json")
	if _, err := os.Stat(historyPath); err != nil {
		t.Fatalf("history file not written: %v", err)
	}

	// Reload in a fresh tracker using real clock; completed record stays intact.
	reloaded, err := NewTracker(layout, 0)
	if err != nil {
		t.Fatalf("reload NewTracker: %v", err)
	}
	got2, ok := reloaded.Get(rec.ID)
	if !ok {
		t.Fatal("completed record missing after reload")
	}
	if got2.Status != "completed" || got2.Name != "data.bin" || got2.SHA256 != "abcdef" || got2.TransferredBytes != 500 {
		t.Fatalf("reloaded record = %+v", got2)
	}
	if got2.FinishedAt == nil || !got2.FinishedAt.Equal(*got.FinishedAt) {
		t.Fatalf("reloaded finishedAt = %v, want %v", got2.FinishedAt, got.FinishedAt)
	}
}

func TestHistoryLimitCap(t *testing.T) {
	root := t.TempDir()
	tr, layout, now := newTestTracker(t, root, 2)

	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		id := tr.Start(model.TransferRecord{Kind: "upload", Name: "f", TotalBytes: 1}).ID
		ids = append(ids, id)
		*now = now.Add(time.Minute)
		tr.Complete(id, false, "", "", false)
	}

	list := tr.List(0)
	if len(list) != 2 {
		t.Fatalf("list len = %d, want 2", len(list))
	}
	if list[0].ID != ids[2] || list[1].ID != ids[1] {
		t.Fatalf("history order = [%s, %s], want newest first [%s, %s]", list[0].ID, list[1].ID, ids[2], ids[1])
	}
	if _, ok := tr.Get(ids[0]); ok {
		t.Fatal("oldest record should have been evicted")
	}
	if limited := tr.List(1); len(limited) != 1 || limited[0].ID != ids[2] {
		t.Fatalf("List(1) = %+v", limited)
	}

	raw, err := os.ReadFile(filepath.Join(layout.State, "transfers", "history.json"))
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	var disk []model.TransferRecord
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if len(disk) != 2 || disk[0].ID != ids[2] {
		t.Fatalf("persisted history = %+v", disk)
	}
}

func TestFailCancelAndHistoryOrdering(t *testing.T) {
	tr, _, now := newTestTracker(t, t.TempDir(), 0)

	failed := tr.Start(model.TransferRecord{Kind: "upload", Name: "bad", TotalBytes: 100})
	canceled := tr.Start(model.TransferRecord{Kind: "download", Name: "stop", TotalBytes: 100})
	running := tr.Start(model.TransferRecord{Kind: "upload", Name: "live", TotalBytes: 100})

	*now = now.Add(time.Second)
	tr.Fail(failed.ID, "disk full")
	*now = now.Add(time.Second)
	tr.Cancel(canceled.ID)
	tr.SetStatus(running.ID, "verifying", "")
	live, ok := tr.Get(running.ID)
	if !ok || live.Status != "verifying" || !live.UpdatedAt.Equal(*now) {
		t.Fatalf("SetStatus record = %+v ok=%v", live, ok)
	}

	fg, _ := tr.Get(failed.ID)
	if fg.Status != "failed" || fg.Error != "disk full" || fg.FinishedAt == nil || fg.BytesPerSecond != 0 {
		t.Fatalf("failed record = %+v", fg)
	}
	cg, _ := tr.Get(canceled.ID)
	if cg.Status != "canceled" || cg.Error != "Canceled" || cg.FinishedAt == nil {
		t.Fatalf("canceled record = %+v", cg)
	}

	sum := tr.Summary()
	if sum.ActiveCount != 1 || sum.HistoryCount != 2 || sum.CompletedCount != 0 || sum.FailedCount != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	list := tr.List(0)
	if len(list) != 3 {
		t.Fatalf("list len = %d, want 3", len(list))
	}
	if list[0].ID != running.ID {
		t.Fatalf("active record should be first, got %+v", list[0])
	}
	if list[1].ID != canceled.ID || list[2].ID != failed.ID {
		t.Fatalf("history order wrong: %s then %s", list[1].ID, list[2].ID)
	}

	// Start assigns unique IDs even when called rapidly.
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		r := tr.Start(model.TransferRecord{Kind: "upload", Name: "x"})
		if r.ID == "" || seen[r.ID] {
			t.Fatalf("duplicate/empty id %q", r.ID)
		}
		seen[r.ID] = true
	}
}

func TestClearHistory(t *testing.T) {
	root := t.TempDir()
	tr, layout, _ := newTestTracker(t, root, 0)
	id := tr.Start(model.TransferRecord{Kind: "upload", Name: "f", TotalBytes: 10}).ID
	tr.Complete(id, false, "", "", false)

	if err := tr.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	if list := tr.List(0); len(list) != 0 {
		t.Fatalf("list after clear = %+v", list)
	}
	if sum := tr.Summary(); sum.HistoryCount != 0 || sum.CompletedCount != 0 || sum.FailedCount != 0 {
		t.Fatalf("summary after clear = %+v", sum)
	}
	if _, ok := tr.Get(id); ok {
		t.Fatal("Get found cleared record")
	}

	reloaded, err := NewTracker(layout, 0)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if list := reloaded.List(0); len(list) != 0 {
		t.Fatalf("reloaded list after clear = %+v", list)
	}
}

func TestInterruptedHistoryConvertedToFailedAndPersisted(t *testing.T) {
	root := t.TempDir()
	layout := paths.New(root)
	historyDir := filepath.Join(layout.State, "transfers")
	if err := os.MkdirAll(historyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	updated := started.Add(30 * time.Second)
	finished := started.Add(time.Minute)
	records := []model.TransferRecord{
		{ID: "tr_running", Kind: "upload", Name: "crashed", Status: "running", StartedAt: started, UpdatedAt: updated},
		{ID: "tr_nofinish", Kind: "download", Name: "verifying", Status: "verifying", StartedAt: started, UpdatedAt: updated},
		{ID: "tr_done", Kind: "upload", Name: "ok", Status: "completed", StartedAt: started, UpdatedAt: finished, FinishedAt: &finished},
	}
	data, _ := json.Marshal(records)
	historyPath := filepath.Join(historyDir, "history.json")
	if err := os.WriteFile(historyPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	tr, err := NewTracker(layout, 0)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	crash, ok := tr.Get("tr_running")
	if !ok {
		t.Fatal("interrupted record missing")
	}
	if crash.Status != "failed" || crash.Error != "Interrupted by app exit" {
		t.Fatalf("interrupted record = %+v", crash)
	}
	if crash.FinishedAt == nil || !crash.FinishedAt.Equal(updated) {
		t.Fatalf("interrupted finishedAt = %v, want derived %v", crash.FinishedAt, updated)
	}
	verify, _ := tr.Get("tr_nofinish")
	if verify.Status != "failed" || verify.Error != "Interrupted by app exit" || verify.FinishedAt == nil {
		t.Fatalf("verifying record = %+v", verify)
	}
	done, _ := tr.Get("tr_done")
	if done.Status != "completed" || done.FinishedAt == nil || !done.FinishedAt.Equal(finished) {
		t.Fatalf("completed record altered: %+v", done)
	}

	// Conversion is persisted immediately.
	raw, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk []model.TransferRecord
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal persisted history: %v", err)
	}
	byID := map[string]model.TransferRecord{}
	for _, r := range disk {
		byID[r.ID] = r
	}
	if byID["tr_running"].Status != "failed" || byID["tr_running"].Error != "Interrupted by app exit" {
		t.Fatalf("persisted interrupted record = %+v", byID["tr_running"])
	}

	sum := tr.Summary()
	if sum.HistoryCount != 3 || sum.CompletedCount != 1 || sum.FailedCount != 2 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestCorruptHistoryStartsEmpty(t *testing.T) {
	root := t.TempDir()
	layout := paths.New(root)
	if err := os.MkdirAll(filepath.Join(layout.State, "transfers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layout.State, "transfers", "history.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr, err := NewTracker(layout, 10)
	if err != nil {
		t.Fatalf("NewTracker on corrupt history: %v", err)
	}
	if list := tr.List(0); len(list) != 0 {
		t.Fatalf("expected empty history, got %+v", list)
	}
}

func TestNoWritesOutsideRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "skyfiles-root")
	tr, layout, _ := newTestTracker(t, root, 5)
	id := tr.Start(model.TransferRecord{Kind: "upload", Name: "f", TotalBytes: 100}).ID
	tr.Progress(id, 50)
	tr.Complete(id, true, "sum", "sha256", false)
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	historyPath := filepath.Join(layout.State, "transfers", "history.json")
	rel, err := filepath.Rel(layout.Root, historyPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("history path not under state: %s", historyPath)
	}
	rootAbs, _ := filepath.Abs(root)
	err = filepath.Walk(parent, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == parent {
			return nil
		}
		abs, _ := filepath.Abs(path)
		if abs != rootAbs && !strings.HasPrefix(abs, rootAbs+string(os.PathSeparator)) {
			t.Errorf("write outside layout root: %s", abs)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if _, err := os.Stat(historyPath); err != nil {
		t.Fatalf("history file missing: %v", err)
	}
}

func TestConcurrentStartProgressSummaryList(t *testing.T) {
	tr, err := NewTracker(paths.New(t.TempDir()), 0)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	var wg sync.WaitGroup
	const workers = 8
	const iterations = 12
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				rec := tr.Start(model.TransferRecord{
					Kind:       "upload",
					Name:       "file",
					TotalBytes: 1000,
				})
				tr.Progress(rec.ID, int64(i*10))
				tr.SetStatus(rec.ID, "running", "")
				_ = tr.Summary()
				_ = tr.List(5)
				_, _ = tr.Get(rec.ID)
				switch i % 3 {
				case 0:
					tr.Complete(rec.ID, true, "x", "sha256", false)
				case 1:
					tr.Fail(rec.ID, "oops")
				default:
					tr.Cancel(rec.ID)
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = tr.Summary()
			_ = tr.List(0)
			_, _ = tr.Get("tr_missing")
		}
	}()
	wg.Wait()

	sum := tr.Summary()
	if sum.ActiveCount != 0 {
		t.Fatalf("active count = %d, want 0", sum.ActiveCount)
	}
	if sum.HistoryCount != workers*iterations {
		t.Fatalf("history count = %d, want %d", sum.HistoryCount, workers*iterations)
	}
	if sum.FailedCount != workers*(iterations/3) {
		t.Fatalf("failed count = %d, want %d", sum.FailedCount, workers*(iterations/3))
	}
	if sum.CompletedCount != workers*(iterations/3) {
		t.Fatalf("completed count = %d, want %d", sum.CompletedCount, workers*(iterations/3))
	}
}
