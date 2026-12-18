package transfer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestHashingHelpers(t *testing.T) {
	data := []byte("hello world")
	sha256Hex, md5Hex, sha1Hex := testChecksums(data)
	if sha256Hex != "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9" {
		t.Fatalf("unexpected sha256 vector: %s", sha256Hex)
	}
	if md5Hex != "5eb63bbbe01eeed093cb22bb8f5acdc3" {
		t.Fatalf("unexpected md5 vector: %s", md5Hex)
	}
	if sha1Hex != "2aae6c35c94fcfb415dbe95f408b9ce91ee846ed" {
		t.Fatalf("unexpected sha1 vector: %s", sha1Hex)
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	gotSHA, n, err := SHA256File(p)
	if err != nil {
		t.Fatalf("SHA256File: %v", err)
	}
	if gotSHA != sha256Hex || n != int64(len(data)) {
		t.Fatalf("SHA256File = %s, %d; want %s, %d", gotSHA, n, sha256Hex, len(data))
	}
	gotSHA, gotMD5, gotSHA1, size, err := ComputeFileChecksums(p)
	if err != nil {
		t.Fatalf("ComputeFileChecksums: %v", err)
	}
	if gotSHA != sha256Hex || gotMD5 != md5Hex || gotSHA1 != sha1Hex || size != int64(len(data)) {
		t.Fatalf("ComputeFileChecksums mismatch: %s %s %s %d", gotSHA, gotMD5, gotSHA1, size)
	}

	r := bytes.NewReader(data)
	if got, err := SHA256ReaderAt(r, int64(len(data))); err != nil || got != sha256Hex {
		t.Fatalf("SHA256ReaderAt = %s, %v", got, err)
	}
	if got, err := MD5ReaderAt(r, int64(len(data))); err != nil || got != md5Hex {
		t.Fatalf("MD5ReaderAt = %s, %v", got, err)
	}
	if got, err := SHA1ReaderAt(r, int64(len(data))); err != nil || got != sha1Hex {
		t.Fatalf("SHA1ReaderAt = %s, %v", got, err)
	}

	// Empty file hashes.
	empty := bytes.NewReader(nil)
	emptySHA, emptyMD5, emptySHA1 := testChecksums(nil)
	if got, err := SHA256ReaderAt(empty, 0); err != nil || got != emptySHA {
		t.Fatalf("empty SHA256ReaderAt = %s, %v", got, err)
	}
	if got, err := MD5ReaderAt(empty, 0); err != nil || got != emptyMD5 {
		t.Fatalf("empty MD5ReaderAt = %s, %v", got, err)
	}
	if got, err := SHA1ReaderAt(empty, 0); err != nil || got != emptySHA1 {
		t.Fatalf("empty SHA1ReaderAt = %s, %v", got, err)
	}
	if _, err := SHA256ReaderAt(bytes.NewReader([]byte("short")), 10); err == nil {
		t.Fatal("expected short-read error from SHA256ReaderAt")
	}
}

func TestDropboxContentHash(t *testing.T) {
	// 4 MiB + 3 bytes exercises a full block plus a non-full final block.
	data := make([]byte, dropboxBlockSize+3)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}
	block1 := sha256.Sum256(data[:dropboxBlockSize])
	block2 := sha256.Sum256(data[dropboxBlockSize:])
	cat := append(append([]byte(nil), block1[:]...), block2[:]...)
	outer := sha256.Sum256(cat)
	want := hex.EncodeToString(outer[:])

	got, err := DropboxContentHash(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("DropboxContentHash: %v", err)
	}
	if got != want {
		t.Fatalf("DropboxContentHash = %s, want %s", got, want)
	}

	// Empty content hashes to SHA-256 of the empty block-digest list.
	emptySum := sha256.Sum256(nil)
	gotEmpty, err := DropboxContentHash(bytes.NewReader(nil), 0)
	if err != nil {
		t.Fatalf("DropboxContentHash empty: %v", err)
	}
	if gotEmpty != hex.EncodeToString(emptySum[:]) {
		t.Fatalf("empty DropboxContentHash = %s, want %s", gotEmpty, hex.EncodeToString(emptySum[:]))
	}

	// Multiple full blocks (8 MiB exactly).
	big := make([]byte, 2*dropboxBlockSize)
	for i := range big {
		big[i] = byte(i % 253)
	}
	b1 := sha256.Sum256(big[:dropboxBlockSize])
	b2 := sha256.Sum256(big[dropboxBlockSize:])
	bigCat := append(append([]byte(nil), b1[:]...), b2[:]...)
	bigSum := sha256.Sum256(bigCat)
	gotBig, err := DropboxContentHash(bytes.NewReader(big), int64(len(big)))
	if err != nil {
		t.Fatalf("DropboxContentHash big: %v", err)
	}
	if gotBig != hex.EncodeToString(bigSum[:]) {
		t.Fatalf("big DropboxContentHash = %s, want %s", gotBig, hex.EncodeToString(bigSum[:]))
	}

	if _, err := DropboxContentHash(bytes.NewReader([]byte("abc")), 10); err == nil {
		t.Fatal("expected short-read error from DropboxContentHash")
	}
}
