package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

func TestDownloadSuccessChunkedWithChecksum(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789abcdef")
	sha256Hex, md5Hex, sha1Hex := testChecksums(data)
	fake := newFakeProvider()
	fake.putFile("/Docs/data.bin", data, "etag-1")
	prov := &checksumFake{
		fakeProvider: fake,
		cs: providers.RemoteChecksum{
			Size: int64(len(data)),
			MD5:  md5Hex,
		},
	}

	dest := filepath.Join(t.TempDir(), "nested", "out.bin")
	var progress []int64
	res, err := m.Download(context.Background(), prov, DownloadOptions{
		AccountID:      "acc1",
		RemotePath:     "/Docs/data.bin",
		Destination:    dest,
		ChunkSize:      5,
		VerifyChecksum: true,
		OnProgress: func(done, total int64) {
			if total != int64(len(data)) {
				t.Errorf("progress total = %d, want %d", total, len(data))
			}
			progress = append(progress, done)
		},
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if res.Destination != dest {
		t.Fatalf("Destination = %q, want %q", res.Destination, dest)
	}
	if res.Size != int64(len(data)) || res.BytesFetched != int64(len(data)) {
		t.Fatalf("size/bytes = %d/%d", res.Size, res.BytesFetched)
	}
	if res.SHA256 != sha256Hex || res.MD5 != md5Hex || res.SHA1 != sha1Hex {
		t.Fatalf("checksums mismatch: %+v", res)
	}
	if !res.Verified || res.Verification != "sha256+md5" {
		t.Fatalf("Verified=%v Verification=%q", res.Verified, res.Verification)
	}
	if res.Resumed {
		t.Fatal("fresh download reported Resumed=true")
	}
	if got := mustReadFile(t, dest); !bytes.Equal(got, data) {
		t.Fatalf("destination content mismatch: %q", got)
	}
	if len(progress) != 4 || progress[0] != 5 || progress[len(progress)-1] != int64(len(data)) {
		t.Fatalf("unexpected progress: %v", progress)
	}
	if files := jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads")); len(files) != 0 {
		t.Fatalf("download journal not cleaned: %v", files)
	}
	if parts := partFiles(t, filepath.Join(layout.Tmp, "downloads")); len(parts) != 0 {
		t.Fatalf("download part not cleaned: %v", parts)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("destination missing: %v", err)
	}
}

func TestDownloadContentHashAndSizeOnlyVerification(t *testing.T) {
	data := []byte("content-hash payload")
	sha256Hex, _, _ := testChecksums(data)

	t.Run("content hash", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		fake := newFakeProvider()
		fake.putFile("/a.bin", data, "etag-a")
		contentHash, err := DropboxContentHash(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		prov := &checksumFake{
			fakeProvider: fake,
			cs: providers.RemoteChecksum{
				Size:        int64(len(data)),
				ContentHash: contentHash,
			},
		}
		dest := filepath.Join(t.TempDir(), "a.bin")
		res, err := m.Download(context.Background(), prov, DownloadOptions{
			AccountID: "acc", RemotePath: "/a.bin", Destination: dest, ChunkSize: 7,
		})
		if err != nil {
			t.Fatalf("Download: %v", err)
		}
		if !res.Verified || res.Verification != "sha256+content_hash" || res.SHA256 != sha256Hex {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("provider without checksum support", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		fake := newFakeProvider()
		fake.putFile("/a.bin", data, "etag-a")
		dest := filepath.Join(t.TempDir(), "a.bin")
		res, err := m.Download(context.Background(), fake, DownloadOptions{
			AccountID: "acc", RemotePath: "/a.bin", Destination: dest, ChunkSize: 7,
		})
		if err != nil {
			t.Fatalf("Download: %v", err)
		}
		if !res.Verified || res.Verification != "sha256+size" {
			t.Fatalf("unexpected verification: %+v", res)
		}
	})

	t.Run("checksum provider ErrNotSupported falls back to size", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		fake := newFakeProvider()
		fake.putFile("/a.bin", data, "etag-a")
		prov := &checksumFake{fakeProvider: fake, csErr: model.ErrNotSupported}
		dest := filepath.Join(t.TempDir(), "a.bin")
		res, err := m.Download(context.Background(), prov, DownloadOptions{
			AccountID: "acc", RemotePath: "/a.bin", Destination: dest, ChunkSize: 7,
		})
		if err != nil {
			t.Fatalf("Download: %v", err)
		}
		if res.Verification != "sha256+size" {
			t.Fatalf("Verification = %q", res.Verification)
		}
	})
}

func TestDownloadResumeAfterFailure(t *testing.T) {
	m, layout, clock := newTestManager(t)
	data := []byte("0123456789ab") // 12 bytes, 3 chunks of 4
	sha256Hex, md5Hex, sha1Hex := testChecksums(data)
	fake := newFakeProvider()
	fake.putFile("/file.bin", data, "etag-1")
	const chunk = int64(4)

	fail := true
	var failedAttempts int
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if fail && offset == 2*chunk {
			failedAttempts++
			return nil, errors.New("simulated network down"), true
		}
		return nil, nil, false
	}

	dest := filepath.Join(t.TempDir(), "file.bin")
	_, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/file.bin", Destination: dest, ChunkSize: chunk,
	})
	if err == nil {
		t.Fatal("expected first download to fail")
	}
	if failedAttempts != retryAttempts {
		t.Fatalf("read retry attempts = %d, want %d", failedAttempts, retryAttempts)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination must not exist after failure, stat err=%v", statErr)
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))
	if len(journals) != 1 {
		t.Fatalf("expected 1 journal, got %v", journals)
	}
	var j downloadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.Done != 2*chunk || j.State != "paused" || j.ETag != "etag-1" || j.Size != int64(len(data)) {
		t.Fatalf("unexpected journal after failure: %+v", j)
	}
	if parts := partFiles(t, filepath.Join(layout.Tmp, "downloads")); len(parts) != 1 {
		t.Fatalf("expected part file, got %v", parts)
	}

	// Pending should expose the paused download.
	pending := m.Pending()
	if len(pending) != 1 || pending[0].Kind != "download" || pending[0].Done != 2*chunk || pending[0].State != "paused" {
		t.Fatalf("unexpected Pending: %+v", pending)
	}

	// Simulate daemon restart with a fresh Manager and resolve the failure.
	clock.Advance(time.Minute)
	fail = false
	m2 := newManagerWithLayout(t, layout, clock)
	res, err := m2.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/file.bin", Destination: dest, ChunkSize: chunk,
	})
	if err != nil {
		t.Fatalf("resumed Download: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected Resumed=true")
	}
	if res.BytesFetched != int64(len(data))-2*chunk {
		t.Fatalf("BytesFetched = %d, want %d", res.BytesFetched, int64(len(data))-2*chunk)
	}
	if res.SHA256 != sha256Hex || res.MD5 != md5Hex || res.SHA1 != sha1Hex {
		t.Fatalf("checksum mismatch after resume: %+v", res)
	}
	if !res.Verified || res.Verification != "sha256+size" {
		t.Fatalf("verification: %+v", res)
	}
	if got := mustReadFile(t, dest); !bytes.Equal(got, data) {
		t.Fatalf("destination mismatch: %q", got)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))) != 0 {
		t.Fatal("journal not cleaned after resume")
	}
	if len(partFiles(t, filepath.Join(layout.Tmp, "downloads"))) != 0 {
		t.Fatal("part not cleaned after resume")
	}
}

func TestDownloadTransientRetrySucceedsInCall(t *testing.T) {
	m, _, _ := newTestManager(t)
	data := []byte("abcdefgh")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e")
	chunk := int64(4)
	calls := 0
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if offset == chunk {
			calls++
			if calls == 1 {
				return nil, fmt.Errorf("temporary upstream glitch: %w", model.ErrUnavailable), true
			}
		}
		return nil, nil, false
	}
	dest := filepath.Join(t.TempDir(), "f.bin")
	res, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected one retry, calls=%d", calls)
	}
	if res.BytesFetched != int64(len(data)) || !bytes.Equal(mustReadFile(t, dest), data) {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestDownloadCorruptedPrefixRestarts(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789ab")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e1")
	chunk := int64(4)
	fail := true
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if fail && offset == chunk {
			return nil, errors.New("network down"), true
		}
		return nil, nil, false
	}
	dest := filepath.Join(t.TempDir(), "f.bin")
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	}); err == nil {
		t.Fatal("expected failure")
	}
	key := downloadKey("acc", "/f.bin", dest)
	partPath := filepath.Join(layout.Tmp, "downloads", key+".part")
	f, err := os.OpenFile(partPath, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open part: %v", err)
	}
	if _, err := f.WriteAt([]byte("ZZZZ"), 0); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	fail = false
	res, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	})
	if err != nil {
		t.Fatalf("restarted Download: %v", err)
	}
	if res.Resumed {
		t.Fatal("corrupted prefix must restart with Resumed=false")
	}
	if res.BytesFetched != int64(len(data)) {
		t.Fatalf("BytesFetched = %d, want full %d", res.BytesFetched, len(data))
	}
	if !bytes.Equal(mustReadFile(t, dest), data) {
		t.Fatal("restarted download content mismatch")
	}
}

func TestDownloadResumeTruncatesExtraPartBytes(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789ab")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e1")
	chunk := int64(4)
	fail := true
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if fail && offset == 2*chunk {
			return nil, errors.New("network down"), true
		}
		return nil, nil, false
	}
	dest := filepath.Join(t.TempDir(), "f.bin")
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	}); err == nil {
		t.Fatal("expected failure")
	}
	key := downloadKey("acc", "/f.bin", dest)
	partPath := filepath.Join(layout.Tmp, "downloads", key+".part")
	// Simulate bytes written to the part file after a crash before the journal
	// was advanced: they lie beyond journal.Done and must be truncated.
	f, err := os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open part: %v", err)
	}
	if _, err := f.Write([]byte("JUNK")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	fail = false
	res, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	})
	if err != nil {
		t.Fatalf("resumed Download: %v", err)
	}
	if !res.Resumed || res.BytesFetched != int64(len(data))-2*chunk {
		t.Fatalf("unexpected resume result: %+v", res)
	}
	if got := mustReadFile(t, dest); !bytes.Equal(got, data) {
		t.Fatalf("destination mismatch: %q", got)
	}
}

func TestDownloadRemoteETagChangeRestarts(t *testing.T) {
	m, _, clock := newTestManager(t)
	oldData := []byte("old-content!")
	newData := []byte("new-content!")
	if len(oldData) != len(newData) {
		t.Fatal("test data length mismatch")
	}
	fake := newFakeProvider()
	fake.putFile("/f.bin", oldData, "etag-v1")
	chunk := int64(4)
	fail := true
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if fail && offset == chunk {
			return nil, errors.New("network down"), true
		}
		return nil, nil, false
	}
	dest := filepath.Join(t.TempDir(), "f.bin")
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	}); err == nil {
		t.Fatal("expected failure")
	}
	// Remote changed between attempts (same size, new ETag and bytes).
	fake.putFile("/f.bin", newData, "etag-v2")
	clock.Advance(time.Second)
	fail = false
	res, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: chunk,
	})
	if err != nil {
		t.Fatalf("Download after remote change: %v", err)
	}
	if res.Resumed {
		t.Fatal("remote ETag change must discard partial and restart (Resumed=false)")
	}
	if res.BytesFetched != int64(len(newData)) {
		t.Fatalf("BytesFetched = %d, want %d", res.BytesFetched, len(newData))
	}
	if got := mustReadFile(t, dest); !bytes.Equal(got, newData) {
		t.Fatalf("destination has mixed/wrong content: %q", got)
	}
	newSHA, _, _ := testChecksums(newData)
	if res.SHA256 != newSHA {
		t.Fatalf("SHA256 = %s, want %s", res.SHA256, newSHA)
	}
}

func TestDownloadValidationAndConflicts(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789ab")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e1")
	fake.dirs["/adir"] = true

	dest := filepath.Join(t.TempDir(), "f.bin")
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, Size: 11,
	}); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("size conflict err = %v, want ErrConflict", err)
	}
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/adir", Destination: dest,
	}); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("dir err = %v, want ErrNotFile", err)
	}
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ETag: "other",
	}); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("etag conflict err = %v, want ErrConflict", err)
	}
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/missing.bin", Destination: dest,
	}); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing err = %v, want ErrNotFound", err)
	}
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "", RemotePath: "/f.bin", Destination: dest,
	}); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("missing account err = %v", err)
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination should not exist: %v", err)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))) != 0 {
		t.Fatal("validation failure should not leave journals")
	}
}

func TestDownloadIntegrityMismatchQuarantinesAndKeepsDestination(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789ab")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e1")
	prov := &checksumFake{
		fakeProvider: fake,
		cs: providers.RemoteChecksum{
			Size: int64(len(data)),
			MD5:  strings.Repeat("0", 32),
		},
	}
	destDir := t.TempDir()
	dest := filepath.Join(destDir, "f.bin")
	writeFile(t, dest, []byte("existing destination"))

	_, err := m.Download(context.Background(), prov, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: 5,
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("err = %v, want ErrIntegrity", err)
	}
	if got := string(mustReadFile(t, dest)); got != "existing destination" {
		t.Fatalf("existing destination was modified: %q", got)
	}
	if len(partFiles(t, filepath.Join(layout.Tmp, "downloads"))) != 1 {
		t.Fatal("part must be kept for inspection on integrity failure")
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))
	if len(journals) != 1 {
		t.Fatalf("journal must be kept, got %v", journals)
	}
	var j downloadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "failed" || !strings.HasPrefix(j.Error, "integrity:") {
		t.Fatalf("journal not marked failed: %+v", j)
	}
	if j.Done != int64(len(data)) {
		t.Fatalf("journal Done = %d, want %d", j.Done, len(data))
	}

	// Pending reports the failed journal.
	pending := m.Pending()
	if len(pending) != 1 || pending[0].State != "failed" || !strings.Contains(pending[0].Error, "integrity") {
		t.Fatalf("unexpected Pending: %+v", pending)
	}

	// Cancel removes quarantined part + journal.
	if err := m.CancelDownload("acc", "/f.bin", dest); err != nil {
		t.Fatalf("CancelDownload: %v", err)
	}
	if len(partFiles(t, filepath.Join(layout.Tmp, "downloads"))) != 0 {
		t.Fatal("part not removed by CancelDownload")
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))) != 0 {
		t.Fatal("journal not removed by CancelDownload")
	}
	if got := string(mustReadFile(t, dest)); got != "existing destination" {
		t.Fatalf("destination changed after cancel: %q", got)
	}
}

func TestDownloadChecksumProviderErrorLeavesPausedResume(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("abcdefgh")
	sha256Hex, _, _ := testChecksums(data)
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e1")
	prov := &checksumFake{fakeProvider: fake, csErr: model.ErrUnavailable}
	dest := filepath.Join(t.TempDir(), "f.bin")
	if _, err := m.Download(context.Background(), prov, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: 4,
	}); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))
	if len(journals) != 1 {
		t.Fatal("journal should remain for retry")
	}
	var j downloadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "paused" || j.Done != int64(len(data)) {
		t.Fatalf("unexpected journal: %+v", j)
	}
	// Next attempt with checksum provider working reuses complete part (0 bytes fetched).
	prov2 := &checksumFake{
		fakeProvider: fake,
		cs: providers.RemoteChecksum{
			Size: int64(len(data)),
			MD5:  mustTestMD5(data),
		},
	}
	res, err := m.Download(context.Background(), prov2, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: 4,
	})
	if err != nil {
		t.Fatalf("retry Download: %v", err)
	}
	if !res.Resumed || res.BytesFetched != 0 || res.SHA256 != sha256Hex {
		t.Fatalf("unexpected retry result: %+v", res)
	}
}

func TestCancelDownloadAndPendingOrdering(t *testing.T) {
	m, layout, clock := newTestManager(t)
	fake := newFakeProvider()
	fake.putFile("/a.bin", []byte("aaaaaaaa"), "ea")
	fake.putFile("/b.bin", []byte("bbbbbbbb"), "eb")
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if offset == 4 {
			return nil, errors.New("down"), true
		}
		return nil, nil, false
	}
	destA := filepath.Join(t.TempDir(), "a.bin")
	destB := filepath.Join(t.TempDir(), "b.bin")
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/a.bin", Destination: destA, ChunkSize: 4,
	}); err == nil {
		t.Fatal("expected failure A")
	}
	clock.Advance(time.Second)
	if _, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/b.bin", Destination: destB, ChunkSize: 4,
	}); err == nil {
		t.Fatal("expected failure B")
	}
	pending := m.Pending()
	if len(pending) != 2 {
		t.Fatalf("Pending len = %d, want 2: %+v", len(pending), pending)
	}
	if pending[0].RemotePath != "/b.bin" || pending[1].RemotePath != "/a.bin" {
		t.Fatalf("Pending not newest first: %+v", pending)
	}
	if pending[0].Done != 4 || pending[0].LocalPath != destB || pending[0].AccountID != "acc" {
		t.Fatalf("unexpected pending entry: %+v", pending[0])
	}
	if err := m.CancelDownload("acc", "/a.bin", destA); err != nil {
		t.Fatalf("CancelDownload A: %v", err)
	}
	pending = m.Pending()
	if len(pending) != 1 || pending[0].RemotePath != "/b.bin" {
		t.Fatalf("unexpected Pending after cancel: %+v", pending)
	}
	if err := m.CancelDownload("acc", "/b.bin", destB); err != nil {
		t.Fatalf("CancelDownload B: %v", err)
	}
	if len(m.Pending()) != 0 {
		t.Fatalf("Pending not empty: %+v", m.Pending())
	}
	if err := m.CancelDownload("acc", "/nope.bin", destB); err != nil {
		t.Fatalf("idempotent CancelDownload: %v", err)
	}
	if len(partFiles(t, filepath.Join(layout.Tmp, "downloads"))) != 0 {
		t.Fatal("download part files left behind")
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "downloads"))) != 0 {
		t.Fatal("download journals left behind")
	}
}

func TestDownloadInFlightGuard(t *testing.T) {
	m, _, _ := newTestManager(t)
	data := []byte("01234567")
	fake := newFakeProvider()
	fake.putFile("/f.bin", data, "e")
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	fake.readHook = func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool) {
		if offset == 0 {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		return nil, nil, false
	}
	dest := filepath.Join(t.TempDir(), "f.bin")
	done := make(chan error, 1)
	go func() {
		_, err := m.Download(context.Background(), fake, DownloadOptions{
			AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: 4,
		})
		done <- err
	}()
	<-entered
	_, err := m.Download(context.Background(), fake, DownloadOptions{
		AccountID: "acc", RemotePath: "/f.bin", Destination: dest, ChunkSize: 4,
	})
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("concurrent Download err = %v, want ErrConflict", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first Download: %v", err)
	}
}

func mustTestMD5(data []byte) string {
	_, md5Hex, _ := testChecksums(data)
	return md5Hex
}

func jsonUnmarshalFile(p string, v any) error {
	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
