package providers

import (
	"context"
	"io"

	"github.com/fried0onion/SkyFiles/internal/model"
)

// RemoteChecksum describes the integrity metadata a provider exposes for a
// remote file. Empty fields mean the provider does not expose that checksum.
type RemoteChecksum struct {
	// Size is the remote object size in bytes.
	Size int64 `json:"size"`
	// MD5, SHA1 and SHA256 are lowercase hex digests when the provider exposes
	// the corresponding checksum.
	MD5    string `json:"md5,omitempty"`
	SHA1   string `json:"sha1,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// ContentHash is Dropbox's block-level SHA-256 tree content_hash, when
	// available.
	ContentHash string `json:"contentHash,omitempty"`
	// ETag is the provider version token, which may encode a multipart digest
	// on S3 or combine an ID and content hash on Drive/Dropbox.
	ETag string `json:"etag,omitempty"`
}

// ChecksumProvider is optionally implemented by providers that can report
// remote integrity metadata for a file.
type ChecksumProvider interface {
	// RemoteChecksum returns integrity metadata for path. Providers must return
	// ErrNotFile for directories and ErrNotFound when path is missing.
	RemoteChecksum(ctx context.Context, path string) (RemoteChecksum, error)
}

// ResumableUploadOptions configures one multipart/resumable upload.
//
// Contract for implementations:
//   - Path is the provider-relative absolute path ("/Dir/file.bin").
//   - Size is the exact number of bytes available via src (io.ReaderAt).
//   - SHA256 is the lowercase hex SHA-256 of the complete source. Providers
//     that expose a different remote checksum (MD5, SHA-1, Dropbox content
//     hash, S3 multipart ETag) must compare it before reporting Verified.
//   - Checkpoint is opaque provider state persisted by the caller. On resume
//     it is passed back. If the checkpoint is expired, malformed, or belongs to
//     a different path/size/SHA256 the provider starts a new session.
//   - OnCheckpoint is called after every durable remote step (part uploaded,
//     session created/advanced). Returning an error pauses the upload: the
//     provider must stop (preserving the remote session if possible) and
//     return that error so the caller keeps the checkpoint for resume.
//   - Overwrite=false must fail with model.ErrAlreadyExists before modifying
//     any existing destination. Overwrite=true must only replace the visible
//     destination at the final atomic commit where the provider supports it.
//   - On success Verified must be true, the remote size must equal Size, and
//     every checksum the provider exposes must have been compared and matched.
//     Any mismatch must return an error wrapping model.ErrIntegrity; never
//     return a successful unverified result.
type ResumableUploadOptions struct {
	// Path is the provider-relative destination path; Size is the exact byte
	// count available from the source reader.
	Path string
	Size int64
	// Overwrite controls whether an existing destination file may be replaced;
	// false must fail with ErrAlreadyExists before mutating remote state.
	Overwrite bool
	// SHA256 is the lowercase hex digest of the complete source used for
	// integrity verification after commit.
	SHA256 string
	// Checkpoint is opaque provider state returned by a previous
	// OnCheckpoint call. Unknown, expired or mismatched state starts a fresh
	// session instead of failing.
	Checkpoint []byte
	// OnCheckpoint persists durable remote progress. Returning an error pauses
	// the upload and must leave the remote session resumable when possible.
	OnCheckpoint func(checkpoint []byte) error
	// OnProgress reports cumulative uploaded bytes; it may be nil.
	OnProgress func(done int64)
}

// ResumableUploadResult is returned by ResumableUploader.ResumableUpload.
type ResumableUploadResult struct {
	// File is the committed remote file metadata.
	File model.RemoteFile `json:"file"`
	// Verified is true only when the remote size and every exposed checksum
	// matched the local source.
	Verified bool `json:"verified"`
	// Verification names the checks that matched (for example "size+md5",
	// "size+sha1", "size+content_hash", "size+multipart_etag", or "size").
	Verification string `json:"verification"`
	// Checksum is the remote integrity metadata observed after commit.
	Checksum RemoteChecksum `json:"checksum"`
	// Resumed reports that an existing remote session or checkpoint was reused.
	Resumed bool `json:"resumed"`
}

// ResumableUploader is optionally implemented by providers with native
// multipart/resumable upload APIs (S3 multipart, Google Drive resumable,
// Dropbox upload sessions, OneDrive upload sessions).
type ResumableUploader interface {
	// ResumableUpload uploads exactly opts.Size bytes from src using the
	// provider's resumable/multipart API and returns only a verified result, or
	// an error wrapping model.ErrIntegrity on any size/checksum mismatch.
	ResumableUpload(ctx context.Context, src io.ReaderAt, opts ResumableUploadOptions) (*ResumableUploadResult, error)
}
