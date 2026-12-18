package transfer

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"

	"github.com/fried0onion/SkyFiles/internal/model"
)

const (
	// hashBufferSize is the streaming buffer used by all local hashing helpers.
	hashBufferSize = 1 << 20
	// dropboxBlockSize is the block size used by Dropbox's content hash.
	dropboxBlockSize = 4 << 20
)

// SHA256File streams path with a 1 MiB buffer and returns the lowercase hex
// SHA-256 digest and the number of bytes hashed.
func SHA256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, hashBufferSize)
	n, err := io.CopyBuffer(h, f, buf)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ComputeFileChecksums streams path once and returns lowercase hex SHA-256,
// MD5 and SHA-1 digests together with the number of bytes hashed.
func ComputeFileChecksums(path string) (sha256Hex, md5Hex, sha1Hex string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", 0, err
	}
	defer f.Close()

	h256 := sha256.New()
	hMD5 := md5.New()
	h1 := sha1.New()
	buf := make([]byte, hashBufferSize)
	n, copyErr := io.CopyBuffer(io.MultiWriter(h256, hMD5, h1), f, buf)
	if copyErr != nil {
		return "", "", "", 0, copyErr
	}
	return hex.EncodeToString(h256.Sum(nil)), hex.EncodeToString(hMD5.Sum(nil)), hex.EncodeToString(h1.Sum(nil)), n, nil
}

// SHA256ReaderAt streams size bytes from r and returns the lowercase hex
// SHA-256 digest.
func SHA256ReaderAt(r io.ReaderAt, size int64) (string, error) {
	return hashReaderAt(sha256.New(), r, size)
}

// MD5ReaderAt streams size bytes from r and returns the lowercase hex MD5
// digest.
func MD5ReaderAt(r io.ReaderAt, size int64) (string, error) {
	return hashReaderAt(md5.New(), r, size)
}

// SHA1ReaderAt streams size bytes from r and returns the lowercase hex SHA-1
// digest.
func SHA1ReaderAt(r io.ReaderAt, size int64) (string, error) {
	return hashReaderAt(sha1.New(), r, size)
}

func hashReaderAt(h hash.Hash, r io.ReaderAt, size int64) (string, error) {
	if r == nil {
		return "", fmt.Errorf("hash reader: nil reader")
	}
	if size < 0 {
		return "", fmt.Errorf("%w: negative hash size %d", model.ErrIntegrity, size)
	}
	if size > 0 {
		sr := io.NewSectionReader(r, 0, size)
		buf := make([]byte, hashBufferSize)
		var total int64
		for total < size {
			want := int64(len(buf))
			if remaining := size - total; remaining < want {
				want = remaining
			}
			n, err := io.ReadFull(sr, buf[:want])
			if n > 0 {
				_, _ = h.Write(buf[:n])
				total += int64(n)
			}
			if err != nil {
				if err == io.EOF || err == io.ErrUnexpectedEOF {
					return "", fmt.Errorf("%w: short read while hashing: got %d of %d bytes", model.ErrIntegrity, total, size)
				}
				return "", err
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// DropboxContentHash computes Dropbox's content hash for size bytes from r:
// split the data into 4 MiB blocks, SHA-256 each block, concatenate the raw
// 32-byte digests and SHA-256 the concatenation. The result is lowercase hex.
func DropboxContentHash(r io.ReaderAt, size int64) (string, error) {
	if r == nil {
		return "", fmt.Errorf("content hash: nil reader")
	}
	if size < 0 {
		return "", fmt.Errorf("%w: negative content hash size %d", model.ErrIntegrity, size)
	}
	outer := sha256.New()
	buf := make([]byte, dropboxBlockSize)
	var off int64
	for off < size {
		n := int64(len(buf))
		if remaining := size - off; remaining < n {
			n = remaining
		}
		sr := io.NewSectionReader(r, off, n)
		if _, err := io.ReadFull(sr, buf[:n]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return "", fmt.Errorf("%w: short read while computing content hash at offset %d", model.ErrIntegrity, off)
			}
			return "", err
		}
		digest := sha256.Sum256(buf[:n])
		_, _ = outer.Write(digest[:])
		off += n
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

// hashFilePrefix feeds exactly n bytes from the start of f into h.
func hashFilePrefix(f *os.File, h hash.Hash, n int64) error {
	if n < 0 {
		return fmt.Errorf("%w: negative prefix length %d", model.ErrIntegrity, n)
	}
	if n == 0 {
		return nil
	}
	sr := io.NewSectionReader(f, 0, n)
	buf := make([]byte, hashBufferSize)
	var total int64
	for total < n {
		want := int64(len(buf))
		if remaining := n - total; remaining < want {
			want = remaining
		}
		read, err := io.ReadFull(sr, buf[:want])
		if read > 0 {
			_, _ = h.Write(buf[:read])
			total += int64(read)
		}
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return fmt.Errorf("%w: short prefix read: got %d of %d bytes", model.ErrIntegrity, total, n)
			}
			return err
		}
	}
	return nil
}
