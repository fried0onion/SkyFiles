package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

func TestUploadStagedResumableSuccess(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789")
	sha256Hex, md5Hex, sha1Hex := testChecksums(data)
	staging := filepath.Join(layout.Staging, "edits", "file.bin")
	writeFile(t, staging, data)
	fake := newResumableFake()
	var progress []int64

	res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID:  "acc1",
		RemotePath: "/Docs/file.bin",
		Size:       int64(len(data)),
		SHA256:     "sha256:" + strings.ToUpper(sha256Hex),
		Overwrite:  false,
		OnProgress: func(done, total int64) {
			if total != int64(len(data)) {
				t.Errorf("progress total = %d", total)
			}
			progress = append(progress, done)
		},
	})
	if err != nil {
		t.Fatalf("UploadStaged: %v", err)
	}
	if !res.Verified || !res.Resumable || res.Resumed {
		t.Fatalf("unexpected flags: %+v", res)
	}
	if res.Verification != "size+sha256" || res.Size != int64(len(data)) || res.SHA256 != sha256Hex || res.MD5Hex != md5Hex || res.MD5 != md5Hex || res.SHA1 != sha1Hex {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Resumed {
		t.Fatal("fresh upload reported Resumed")
	}
	if res.File.Path != "/Docs/file.bin" || res.File.Size != int64(len(data)) {
		t.Fatalf("unexpected File: %+v", res.File)
	}
	if got, ok := fake.getFile("/Docs/file.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote data mismatch ok=%v data=%q", ok, got)
	}
	if len(progress) != 3 || progress[0] != 4 || progress[2] != int64(len(data)) {
		t.Fatalf("progress = %v", progress)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("upload journal not removed after success")
	}
	if got := mustReadFile(t, staging); !bytes.Equal(got, data) {
		t.Fatal("staging file must not be modified")
	}
	if len(fake.checkpointsSeen) != 1 || len(fake.checkpointsSeen[0]) != 0 {
		t.Fatalf("fresh call should pass empty checkpoint: %q", fake.checkpointsSeen)
	}
}

func TestUploadStagedResumableCheckpointResume(t *testing.T) {
	m, layout, clock := newTestManager(t)
	data := []byte("0123456789")
	sha256Hex, _, _ := testChecksums(data)
	staging := filepath.Join(layout.Staging, "edits", "resume.bin")
	writeFile(t, staging, data)
	fake := newResumableFake()
	fake.failAfterParts = 2 // fail after two 4-byte parts, checkpoint saved

	_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/resume.bin", Size: int64(len(data)), Overwrite: false,
	})
	if err == nil {
		t.Fatal("expected first call to fail at part 3")
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
	if len(journals) != 1 {
		t.Fatalf("expected one upload journal, got %v", journals)
	}
	var j uploadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "paused" || len(j.ProviderCheckpoint) == 0 || j.SHA256 != sha256Hex || j.Error == "" {
		t.Fatalf("unexpected journal after failure: %+v", j)
	}
	var cp fakeMultipartCheckpoint
	if err := json.Unmarshal(j.ProviderCheckpoint, &cp); err != nil {
		t.Fatalf("checkpoint not valid JSON: %v (%s)", err, j.ProviderCheckpoint)
	}
	if cp.Parts != 2 || cp.UploadID == "" {
		t.Fatalf("unexpected checkpoint: %+v", cp)
	}
	pending := m.Pending()
	if len(pending) != 1 || pending[0].Kind != "upload" || pending[0].State != "paused" || pending[0].LocalPath != staging {
		t.Fatalf("unexpected Pending: %+v", pending)
	}

	// New manager simulates daemon restart; journal checkpoint must resume.
	clock.Advance(time.Minute)
	m2 := newManagerWithLayout(t, layout, clock)
	res, err := m2.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/resume.bin", Size: int64(len(data)), Overwrite: false,
	})
	if err != nil {
		t.Fatalf("resumed UploadStaged: %v", err)
	}
	if !res.Resumed || !res.Resumable || !res.Verified {
		t.Fatalf("unexpected flags on resume: %+v", res)
	}
	if fake.resumableCalls != 2 {
		t.Fatalf("resumable calls = %d, want 2", fake.resumableCalls)
	}
	if len(fake.checkpointsSeen) != 2 || len(fake.checkpointsSeen[1]) == 0 {
		t.Fatalf("second call did not receive checkpoint: %q", fake.checkpointsSeen)
	}
	if got, ok := fake.getFile("/resume.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("romote content mismatch ok=%v data=%q", ok, got)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("upload journal not removed after resumed success")
	}
	if len(m2.Pending()) != 0 {
		t.Fatalf("Pending not empty after success: %+v", m2.Pending())
	}
}

func TestUploadStagedResumableIntegrityFailures(t *testing.T) {
	t.Run("provider integrity error", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("0123456789")
		staging := filepath.Join(layout.Staging, "edits", "bad.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		fake.failIntegrity = true
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/bad.bin", Size: int64(len(data)),
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
		journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
		if len(journals) != 1 {
			t.Fatalf("expected journal kept, got %v", journals)
		}
		var j uploadJournal
		if err := jsonUnmarshalFile(journals[0], &j); err != nil {
			t.Fatal(err)
		}
		if j.State != "failed" || !strings.Contains(j.Error, "integrity") {
			t.Fatalf("unexpected journal: %+v", j)
		}
		if _, ok := fake.getFile("/bad.bin"); ok {
			t.Fatal("integrity failure must not publish remote file")
		}
		if _, err := os.Stat(staging); err != nil {
			t.Fatalf("staging file lost: %v", err)
		}
	})

	t.Run("provider unverified result", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("01234567")
		staging := filepath.Join(layout.Staging, "edits", "unverified.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		fake.returnUnverified = true
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/unverified.bin", Size: int64(len(data)),
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
		journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
		if len(journals) != 1 {
			t.Fatalf("expected journal kept, got %v", journals)
		}
		var j uploadJournal
		if err := jsonUnmarshalFile(journals[0], &j); err != nil {
			t.Fatal(err)
		}
		if j.State != "failed" {
			t.Fatalf("journal state = %q, want failed", j.State)
		}
	})

	t.Run("provider result checksum mismatch", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("01234567")
		staging := filepath.Join(layout.Staging, "edits", "badmd5.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		fake.badResultMD5 = true
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/badmd5.bin", Size: int64(len(data)),
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("err = %v, want ErrIntegrity", err)
		}
		journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
		if len(journals) != 1 {
			t.Fatalf("journal should stay failed, got %v", journals)
		}
		var j uploadJournal
		if err := jsonUnmarshalFile(journals[0], &j); err != nil {
			t.Fatal(err)
		}
		if j.State != "failed" {
			t.Fatalf("journal state = %q, want failed", j.State)
		}
	})
}

func TestUploadStagedPreconditions(t *testing.T) {
	t.Run("overwrite false existing", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("new-data")
		staging := filepath.Join(layout.Staging, "edits", "exists.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		fake.putFile("/exists.bin", []byte("old"), "old-etag")
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/exists.bin", Size: int64(len(data)), Overwrite: false,
		})
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("err = %v, want ErrAlreadyExists", err)
		}
		if fake.resumableCalls != 0 {
			t.Fatal("provider upload must not be called")
		}
		if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
			t.Fatal("precondition failure should not create journal")
		}
		if got, _ := fake.getFile("/exists.bin"); string(got) != "old" {
			t.Fatalf("existing remote modified: %q", got)
		}
	})

	t.Run("expected etag mismatch and missing", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("new-data")
		staging := filepath.Join(layout.Staging, "edits", "etag.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		fake.putFile("/etag.bin", []byte("old"), "etag-v1")

		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/etag.bin", Size: int64(len(data)), Overwrite: true, ExpectedETag: "etag-wrong",
		})
		if !errors.Is(err, model.ErrConflict) {
			t.Fatalf("wrong etag err = %v, want ErrConflict", err)
		}
		_, err = m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/missing.bin", Size: int64(len(data)), Overwrite: true, ExpectedETag: "etag-v1",
		})
		if !errors.Is(err, model.ErrConflict) {
			t.Fatalf("missing remote err = %v, want ErrConflict", err)
		}
		if fake.resumableCalls != 0 {
			t.Fatal("provider upload must not be called on precondition failure")
		}
		// Matching ExpectedETag succeeds and replaces the file.
		res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/etag.bin", Size: int64(len(data)), Overwrite: true, ExpectedETag: "etag-v1",
		})
		if err != nil {
			t.Fatalf("matching etag UploadStaged: %v", err)
		}
		if !res.Verified {
			t.Fatal("upload not verified")
		}
		if got, _ := fake.getFile("/etag.bin"); !bytes.Equal(got, data) {
			t.Fatalf("overwrite content = %q", got)
		}
	})

	t.Run("staging checksum and size mismatch", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("hello")
		actualSHA, _, _ := testChecksums(data)
		staging := filepath.Join(layout.Staging, "edits", "mismatch.bin")
		writeFile(t, staging, data)
		fake := newResumableFake()
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/mismatch.bin", SHA256: strings.Repeat("0", 64),
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("sha mismatch err = %v, want ErrIntegrity", err)
		}
		_, err = m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/mismatch.bin", Size: int64(len(data)) + 1, SHA256: actualSHA,
		})
		if !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("size mismatch err = %v, want ErrIntegrity", err)
		}
		if fake.resumableCalls != 0 {
			t.Fatal("provider upload must not be called")
		}
		if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
			t.Fatal("no journal should be created on staging validation error")
		}
	})
}

func TestUploadStagedModifiedStagingDiscardsOldJournal(t *testing.T) {
	m, layout, _ := newTestManager(t)
	oldData := []byte("0123456789")
	newData := []byte("abcdefghij")
	staging := filepath.Join(layout.Staging, "edits", "modified.bin")
	writeFile(t, staging, oldData)
	fake := newResumableFake()
	fake.failAfterParts = 1

	if _, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/modified.bin", Size: int64(len(oldData)),
	}); err == nil {
		t.Fatal("expected first upload to pause/fail")
	}
	oldJournals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
	if len(oldJournals) != 1 {
		t.Fatalf("expected old journal, got %v", oldJournals)
	}

	// Modify the staging file while keeping the same size. The old journal is
	// tied to the old SHA-256, so it must be discarded and a fresh upload begun.
	writeFile(t, staging, newData)
	res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/modified.bin", Size: int64(len(newData)),
	})
	if err != nil {
		t.Fatalf("UploadStaged modified: %v", err)
	}
	if res.Resumed {
		t.Fatal("modified staging file must not resume old checkpoint")
	}
	if got, _ := fake.getFile("/modified.bin"); !bytes.Equal(got, newData) {
		t.Fatalf("remote has wrong content: %q", got)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("stale/fresh journal not cleaned")
	}
	if len(fake.checkpointsSeen) != 2 || len(fake.checkpointsSeen[1]) != 0 {
		t.Fatalf("fresh upload after modification should pass empty checkpoint: %q", fake.checkpointsSeen)
	}
}

func TestFallbackUploadSuccessReadback(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("fallback-payload-data")
	sha256Hex, md5Hex, sha1Hex := testChecksums(data)
	staging := filepath.Join(layout.Staging, "edits", "fallback.bin")
	writeFile(t, staging, data)
	fake := newFakeProvider()

	res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/fallback.bin", Size: int64(len(data)),
	})
	if err != nil {
		t.Fatalf("UploadStaged fallback: %v", err)
	}
	if !res.Verified || res.Resumable || res.Resumed {
		t.Fatalf("unexpected flags: %+v", res)
	}
	if res.Verification != "sha256+readback" || res.Size != int64(len(data)) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.SHA256 != sha256Hex || res.MD5 != md5Hex || res.MD5Hex != md5Hex || res.SHA1 != sha1Hex {
		t.Fatalf("checksum mismatch: %+v", res)
	}
	if fake.uploadCalls != 1 {
		t.Fatalf("uploadCalls = %d, want 1", fake.uploadCalls)
	}
	if got, ok := fake.getFile("/fallback.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote content mismatch ok=%v", ok)
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("upload journal not cleaned")
	}
	if got := mustReadFile(t, staging); !bytes.Equal(got, data) {
		t.Fatal("staging file changed")
	}
}

func TestFallbackUploadReadbackMismatch(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("fallback-payload-data")
	staging := filepath.Join(layout.Staging, "edits", "corrupt.bin")
	writeFile(t, staging, data)
	fake := newFakeProvider()
	fake.corruptUpload = true

	_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/corrupt.bin", Size: int64(len(data)),
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("err = %v, want ErrIntegrity", err)
	}
	if _, ok := fake.getFile("/corrupt.bin"); !ok {
		t.Fatal("remote file must not be deleted after readback mismatch")
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
	if len(journals) != 1 {
		t.Fatalf("expected failed journal kept, got %v", journals)
	}
	var j uploadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "failed" || !strings.Contains(j.Error, "integrity") {
		t.Fatalf("unexpected journal: %+v", j)
	}
	if _, err := os.Stat(staging); err != nil {
		t.Fatalf("staging file should remain: %v", err)
	}
}

func TestFallbackUploadRetriesAndNonRetryable(t *testing.T) {
	t.Run("transient retries", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("retry-me")
		staging := filepath.Join(layout.Staging, "edits", "retry.bin")
		writeFile(t, staging, data)
		fake := newFakeProvider()
		fake.uploadHook = func(ctx context.Context, p string, attempt int) error {
			if attempt <= 2 {
				return errors.New("temporary upload failure")
			}
			return nil
		}
		res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/retry.bin", Size: int64(len(data)),
		})
		if err != nil {
			t.Fatalf("UploadStaged retry: %v", err)
		}
		if fake.uploadCalls != 3 || !res.Verified {
			t.Fatalf("uploadCalls=%d res=%+v", fake.uploadCalls, res)
		}
		if got, _ := fake.getFile("/retry.bin"); !bytes.Equal(got, data) {
			t.Fatalf("remote data = %q", got)
		}
	})

	t.Run("auth error not retried", func(t *testing.T) {
		m, layout, _ := newTestManager(t)
		data := []byte("auth-fail")
		staging := filepath.Join(layout.Staging, "edits", "auth.bin")
		writeFile(t, staging, data)
		fake := newFakeProvider()
		fake.uploadHook = func(ctx context.Context, p string, attempt int) error {
			return model.ErrAuth
		}
		_, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
			AccountID: "acc", RemotePath: "/auth.bin", Size: int64(len(data)),
		})
		if !errors.Is(err, model.ErrAuth) {
			t.Fatalf("err = %v, want ErrAuth", err)
		}
		if fake.uploadCalls != 1 {
			t.Fatalf("auth error retried: uploadCalls=%d", fake.uploadCalls)
		}
		journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
		if len(journals) != 1 {
			t.Fatalf("expected paused journal, got %v", journals)
		}
		var j uploadJournal
		if err := jsonUnmarshalFile(journals[0], &j); err != nil {
			t.Fatal(err)
		}
		if j.State != "paused" {
			t.Fatalf("journal state = %q, want paused", j.State)
		}
	})
}

func TestFallbackUploadChecksumProviderMismatch(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("checksum-upload")
	staging := filepath.Join(layout.Staging, "edits", "cp.bin")
	writeFile(t, staging, data)
	fake := newFakeProvider()
	wrongMD5 := strings.Repeat("0", 32)
	prov := &checksumFake{
		fakeProvider: fake,
		cs: providers.RemoteChecksum{
			Size: int64(len(data)),
			MD5:  wrongMD5,
		},
	}
	_, err := m.UploadStaged(context.Background(), prov, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/cp.bin", Size: int64(len(data)),
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("err = %v, want ErrIntegrity", err)
	}
	journals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
	if len(journals) != 1 {
		t.Fatalf("expected failed journal, got %v", journals)
	}
	var j uploadJournal
	if err := jsonUnmarshalFile(journals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "failed" {
		t.Fatalf("journal state = %q", j.State)
	}
}

func TestFallbackSkipReadbackVerify(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("skip-readback")
	staging := filepath.Join(layout.Staging, "edits", "skip.bin")
	writeFile(t, staging, data)
	fake := newFakeProvider()
	res, err := m.UploadStaged(context.Background(), fake, staging, UploadStagedOptions{
		AccountID: "acc", RemotePath: "/skip.bin", Size: int64(len(data)),
		SkipReadBackVerify: true,
	})
	if err != nil {
		t.Fatalf("UploadStaged: %v", err)
	}
	if !res.Verified || res.Verification != "sha256+size" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if fake.readCalls != 0 {
		t.Fatalf("readback should be skipped, readCalls=%d", fake.readCalls)
	}
}
