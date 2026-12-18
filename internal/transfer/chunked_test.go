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
)

func TestChunkedUploadCompleteFlow(t *testing.T) {
	m, layout, clock := newTestManager(t)
	data := []byte("chunked-upload-data")
	sha256Hex, _, _ := testChecksums(data)

	sess, err := m.CreateUpload("acc", "/Docs/chunked.bin", int64(len(data)), false, strings.ToUpper(sha256Hex))
	if err != nil {
		t.Fatalf("CreateUpload: %v", err)
	}
	if !strings.HasPrefix(sess.ID, "upl_") || len(sess.ID) != len("upl_")+24 {
		t.Fatalf("unexpected session id: %q", sess.ID)
	}
	if sess.Size != int64(len(data)) || sess.Received != 0 || sess.State != "staging" || sess.Overwrite {
		t.Fatalf("unexpected session: %+v", sess)
	}
	expectedPart := filepath.Join(layout.Staging, "uploads", sess.ID+".part")
	if sess.LocalPath != expectedPart {
		t.Fatalf("LocalPath = %q, want %q", sess.LocalPath, expectedPart)
	}
	if got := mustReadFile(t, sess.LocalPath); len(got) != 0 {
		t.Fatalf("new staging part not empty: %q", got)
	}
	if len(jsonFiles(t, filepath.Join(layout.Staging, "uploads"))) != 1 {
		t.Fatal("session journal missing")
	}

	// Out-of-order offset returns *OffsetError wrapping ErrConflict.
	_, err = m.AppendUpload(sess.ID, 3, data[:3], "")
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("out-of-order err = %v, want ErrConflict", err)
	}
	var offErr *OffsetError
	if !errors.As(err, &offErr) || offErr.Expected != 0 || offErr.Actual != 3 {
		t.Fatalf("expected OffsetError{0,3}, got %#v (%v)", offErr, err)
	}

	// Bad chunk SHA-256 -> ErrIntegrity and unknown offset unchanged.
	_, err = m.AppendUpload(sess.ID, 0, data[:5], strings.Repeat("0", 64))
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("bad chunk sha err = %v, want ErrIntegrity", err)
	}
	got, err := m.GetUpload(sess.ID)
	if err != nil || got.Received != 0 {
		t.Fatalf("received changed on bad chunk: %+v err=%v", got, err)
	}

	// Chunk exceeds declared size -> error.
	_, err = m.AppendUpload(sess.ID, 0, append(append([]byte(nil), data...), 'x'), "")
	if !errors.Is(err, model.ErrIntegrity) && !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("oversize chunk err = %v", err)
	}

	// Append first chunk with "sha256:" prefix and uppercase hex.
	first := data[:7]
	firstSHA := sha256HexBytes(first)
	clock.Advance(time.Second)
	sess, err = m.AppendUpload(sess.ID, 0, first, "sha256:"+strings.ToUpper(firstSHA))
	if err != nil {
		t.Fatalf("AppendUpload first: %v", err)
	}
	if sess.Received != int64(len(first)) {
		t.Fatalf("Received = %d, want %d", sess.Received, len(first))
	}
	// Stale offset now reports expected = len(first).
	_, err = m.AppendUpload(sess.ID, 0, data[:1], "")
	if !errors.As(err, &offErr) || offErr.Expected != int64(len(first)) || offErr.Actual != 0 {
		t.Fatalf("stale offset error = %v (%#v)", err, offErr)
	}

	clock.Advance(time.Second)
	second := data[len(first):]
	sess, err = m.AppendUpload(sess.ID, int64(len(first)), second, sha256HexBytes(second))
	if err != nil {
		t.Fatalf("AppendUpload second: %v", err)
	}
	if sess.Received != int64(len(data)) {
		t.Fatalf("Received = %d, want %d", sess.Received, len(data))
	}
	sessions := m.ListUploadSessions()
	if len(sessions) != 1 || sessions[0].ID != sess.ID || sessions[0].Received != int64(len(data)) {
		t.Fatalf("unexpected sessions: %+v", sessions)
	}

	fake := newFakeProvider()
	var progressDone int64
	res, err := m.FinishUpload(context.Background(), sess.ID, fake, "", func(done, total int64) {
		if total != int64(len(data)) {
			t.Errorf("progress total = %d", total)
		}
		progressDone = done
	})
	if err != nil {
		t.Fatalf("FinishUpload: %v", err)
	}
	if !res.Verified || res.Resumable || res.Resumed || res.Verification != "sha256+readback" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.SHA256 != sha256Hex || res.Size != int64(len(data)) {
		t.Fatalf("unexpected result hashes: %+v", res)
	}
	if progressDone != int64(len(data)) {
		t.Fatalf("progressDone = %d", progressDone)
	}
	if got, ok := fake.getFile("/Docs/chunked.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote content mismatch ok=%v", ok)
	}
	if len(m.ListUploadSessions()) != 0 {
		t.Fatalf("session not removed from list: %+v", m.ListUploadSessions())
	}
	if len(jsonFiles(t, filepath.Join(layout.Staging, "uploads"))) != 0 {
		t.Fatal("session journal not removed")
	}
	if got := mustReadFile(t, sess.LocalPath); !bytes.Equal(got, data) {
		t.Fatal("LocalPath staging file must be kept after FinishUpload")
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("upload journal not cleaned")
	}
}

func TestChunkedUploadWrongExpectedSHA(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("expected-sha-data")
	sha256Hex, _, _ := testChecksums(data)
	sess, err := m.CreateUpload("acc", "/wrong.bin", int64(len(data)), false, strings.Repeat("f", 64))
	if err != nil {
		t.Fatalf("CreateUpload: %v", err)
	}
	if _, err := m.AppendUpload(sess.ID, 0, data, sha256Hex); err != nil {
		t.Fatalf("AppendUpload: %v", err)
	}
	fake := newFakeProvider()
	_, err = m.FinishUpload(context.Background(), sess.ID, fake, "", nil)
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("FinishUpload err = %v, want ErrIntegrity", err)
	}
	if fake.uploadCalls != 0 {
		t.Fatal("provider must not be called when expected SHA-256 mismatches")
	}
	got, err := m.GetUpload(sess.ID)
	if err != nil {
		t.Fatalf("GetUpload after failure: %v", err)
	}
	if got.State != "failed" {
		t.Fatalf("session state = %q, want failed", got.State)
	}
	if len(m.ListUploadSessions()) != 1 || m.ListUploadSessions()[0].State != "failed" {
		t.Fatalf("failed session not listed: %+v", m.ListUploadSessions())
	}
	if len(jsonFiles(t, filepath.Join(layout.Staging, "uploads"))) != 1 {
		t.Fatal("failed session journal should remain")
	}
}

func TestChunkedUploadIncompleteAndAbort(t *testing.T) {
	m, layout, _ := newTestManager(t)
	data := []byte("0123456789")
	sess, err := m.CreateUpload("acc", "/partial.bin", int64(len(data)), true, "")
	if err != nil {
		t.Fatalf("CreateUpload: %v", err)
	}
	if _, err := m.AppendUpload(sess.ID, 0, data[:4], ""); err != nil {
		t.Fatalf("AppendUpload: %v", err)
	}
	fake := newFakeProvider()
	_, err = m.FinishUpload(context.Background(), sess.ID, fake, "", nil)
	if !errors.Is(err, model.ErrConflict) && !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("incomplete FinishUpload err = %v", err)
	}
	if fake.uploadCalls != 0 {
		t.Fatal("provider called for incomplete session")
	}
	got, err := m.GetUpload(sess.ID)
	if err != nil || got.State != "staging" || got.Received != 4 {
		t.Fatalf("session changed by incomplete finish: %+v err=%v", got, err)
	}

	if err := m.AbortUpload(sess.ID); err != nil {
		t.Fatalf("AbortUpload: %v", err)
	}
	if _, err := os.Stat(sess.LocalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging part not removed: %v", err)
	}
	if _, err := m.GetUpload(sess.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("GetUpload after abort err = %v, want ErrNotFound", err)
	}
	if len(jsonFiles(t, filepath.Join(layout.Staging, "uploads"))) != 0 {
		t.Fatal("session journal not removed by abort")
	}
	if err := m.AbortUpload(sess.ID); err != nil {
		t.Fatalf("second AbortUpload should be idempotent/tolerant: %v", err)
	}
	if err := m.AbortUpload("../escape"); err == nil {
		t.Fatal("expected invalid session id to be rejected")
	}
}

func TestChunkedUploadListSurvivesRestart(t *testing.T) {
	m, layout, clock := newTestManager(t)
	data := []byte("restart-upload-data")
	staging0, _ := m.CreateUpload("acc", "/restart.bin", int64(len(data)), false, "")
	// Abort unrelated second session so we only track staging0.
	extra, err := m.CreateUpload("acc", "/other.bin", 5, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendUpload(extra.ID, 0, []byte("hello"), ""); err != nil {
		t.Fatal(err)
	}
	if err := m.AbortUpload(extra.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendUpload(staging0.ID, 0, data[:6], ""); err != nil {
		t.Fatalf("AppendUpload: %v", err)
	}
	clock.Advance(time.Second)

	// Simulated daemon restart.
	m2 := newManagerWithLayout(t, layout, clock)
	sessions := m2.ListUploadSessions()
	if len(sessions) != 1 {
		t.Fatalf("ListUploadSessions after restart = %+v", sessions)
	}
	if sessions[0].ID != staging0.ID || sessions[0].Received != 6 || sessions[0].State != "staging" {
		t.Fatalf("unexpected restored session: %+v", sessions[0])
	}
	pending := m2.Pending()
	if len(pending) != 1 || pending[0].Kind != "upload" || pending[0].ID != staging0.ID || pending[0].Done != 6 {
		t.Fatalf("unexpected Pending after restart: %+v", pending)
	}
	got, err := m2.GetUpload(staging0.ID)
	if err != nil || got.Received != 6 || got.LocalPath != staging0.LocalPath {
		t.Fatalf("GetUpload after restart: %+v err=%v", got, err)
	}
	if _, err := m2.AppendUpload(staging0.ID, 6, data[6:], ""); err != nil {
		t.Fatalf("AppendUpload after restart: %v", err)
	}
	fake := newFakeProvider()
	res, err := m2.FinishUpload(context.Background(), staging0.ID, fake, "", nil)
	if err != nil {
		t.Fatalf("FinishUpload after restart: %v", err)
	}
	if !res.Verified {
		t.Fatal("not verified")
	}
	if got, ok := fake.getFile("/restart.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote data mismatch ok=%v", ok)
	}
	if len(m2.ListUploadSessions()) != 0 {
		t.Fatal("session not removed after finish")
	}
	if got := mustReadFile(t, staging0.LocalPath); !bytes.Equal(got, data) {
		t.Fatal("staging LocalPath not preserved")
	}
}

func TestChunkedUploadFinishResumesProviderCheckpoint(t *testing.T) {
	m, layout, clock := newTestManager(t)
	data := []byte("0123456789")
	sha256Hex, _, _ := testChecksums(data)
	sess, err := m.CreateUpload("acc", "/resume-chunked.bin", int64(len(data)), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendUpload(sess.ID, 0, data, sha256Hex); err != nil {
		t.Fatal(err)
	}
	fake := newResumableFake()
	fake.failAfterParts = 2

	_, err = m.FinishUpload(context.Background(), sess.ID, fake, "", nil)
	if err == nil {
		t.Fatal("expected first FinishUpload to fail at part 3")
	}
	// Session remains pending for retry, restored to staging.
	got, err := m.GetUpload(sess.ID)
	if err != nil {
		t.Fatalf("GetUpload after failed finish: %v", err)
	}
	if got.State != "staging" || got.Received != int64(len(data)) {
		t.Fatalf("session not restored for retry: %+v", got)
	}
	if len(m.ListUploadSessions()) != 1 {
		t.Fatalf("session should still be listed: %+v", m.ListUploadSessions())
	}
	upJournals := jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))
	if len(upJournals) != 1 {
		t.Fatalf("expected staged upload journal with checkpoint, got %v", upJournals)
	}
	var j uploadJournal
	if err := jsonUnmarshalFile(upJournals[0], &j); err != nil {
		t.Fatal(err)
	}
	if j.State != "paused" || len(j.ProviderCheckpoint) == 0 {
		t.Fatalf("unexpected upload journal: %+v", j)
	}
	var cp fakeMultipartCheckpoint
	if err := json.Unmarshal(j.ProviderCheckpoint, &cp); err != nil || cp.Parts != 2 {
		t.Fatalf("unexpected checkpoint %s err=%v", j.ProviderCheckpoint, err)
	}

	// Simulated restart, then FinishUpload resumes via the provider checkpoint.
	clock.Advance(time.Second)
	m2 := newManagerWithLayout(t, layout, clock)
	res, err := m2.FinishUpload(context.Background(), sess.ID, fake, "", nil)
	if err != nil {
		t.Fatalf("resumed FinishUpload: %v", err)
	}
	if !res.Resumed || !res.Resumable || !res.Verified {
		t.Fatalf("unexpected resumed result: %+v", res)
	}
	if fake.resumableCalls != 2 {
		t.Fatalf("resumable calls = %d, want 2", fake.resumableCalls)
	}
	if len(fake.checkpointsSeen) != 2 || len(fake.checkpointsSeen[1]) == 0 {
		t.Fatalf("checkpoint not passed on resume: %q", fake.checkpointsSeen)
	}
	if got, ok := fake.getFile("/resume-chunked.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote content mismatch ok=%v", ok)
	}
	if len(m2.ListUploadSessions()) != 0 {
		t.Fatal("session journal not removed after resumed finish")
	}
	if len(jsonFiles(t, filepath.Join(layout.State, "transfers", "uploads"))) != 0 {
		t.Fatal("upload journal not removed after resumed finish")
	}
	if got := mustReadFile(t, sess.LocalPath); !bytes.Equal(got, data) {
		t.Fatal("staging LocalPath not preserved after resumed finish")
	}
}

func TestChunkedUploadUnknownSize(t *testing.T) {
	m, _, _ := newTestManager(t)
	data := []byte("unknown-size-data")
	sess, err := m.CreateUpload("acc", "/unknown.bin", -1, true, "")
	if err != nil {
		t.Fatalf("CreateUpload size=-1: %v", err)
	}
	if _, err := m.AppendUpload(sess.ID, 0, data[:7], ""); err != nil {
		t.Fatalf("AppendUpload 1: %v", err)
	}
	if _, err := m.AppendUpload(sess.ID, 7, data[7:], ""); err != nil {
		t.Fatalf("AppendUpload 2: %v", err)
	}
	fake := newFakeProvider()
	res, err := m.FinishUpload(context.Background(), sess.ID, fake, "", nil)
	if err != nil {
		t.Fatalf("FinishUpload unknown size: %v", err)
	}
	if res.Size != int64(len(data)) || !res.Verified {
		t.Fatalf("unexpected result: %+v", res)
	}
	if got, ok := fake.getFile("/unknown.bin"); !ok || !bytes.Equal(got, data) {
		t.Fatalf("remote content mismatch ok=%v", ok)
	}
}
