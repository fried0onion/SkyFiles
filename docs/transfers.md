# SkyFiles Transfers

SkyFiles treats transfers as integrity-first operations. Downloads are
resumable sequential range reads with journals, prefix hashing, retries and
atomic publication. Uploads go through the same provider upload pipeline
(`UploadStaged`) whether they come from a dirty file handle, the CLI, the
frontend's chunked upload sessions or a local-file upload. All journals and
temporary files live under the SkyFiles data root; only a fully verified file
is published to a user-chosen download destination.

Related documents: [architecture.md](architecture.md),
[daemon-api.md](daemon-api.md), [features.md](features.md),
[security.md](security.md), [improvements.md](improvements.md).

## 1. Invariants

1. **Verified or failed.** A transfer never reports success without checking
   the remote size and every checksum the provider exposes. Mismatches wrap
   `model.ErrIntegrity` and are recorded as failed activity.
2. **Single data root for workspace files.** Download parts and journals live
   in `tmp/downloads/` and `state/transfers/downloads/`; upload staging and
   session files live in `staging/uploads/`; upload journals live in
   `state/transfers/uploads/`. No transfer writes into the OS temporary
   directory. Only the final published download destination is outside the
   root (and it is chosen by the user).
3. **Crash-safe resume.** The part file is synced before the journal advances.
   On resume the journal is trusted only after re-hashing the recorded prefix
   and matching `prefixSha256`; bytes beyond the recorded offset are truncated.
4. **Never mix versions.** A download journal is reusable only if account,
   remote path, destination, ETag and size all still match. Otherwise the part
   and journal are discarded and the download starts fresh.
5. **Atomic publish.** The destination path is replaced only after the full
   file is verified. On integrity failure an existing destination is left
   untouched and the corrupt part is retained/quarantined for inspection.
6. **Staging is protected.** Transfer managers never delete dirty staging files
   or their upload journals on failure; staging survives restarts and uninstall
   requires explicit `--force` to discard.
7. **Bounded retries.** Transient read/upload/stat failures retry up to four
   total attempts (initial + three retries) with 200 ms, 400 ms, 800 ms
   exponential backoff. Context cancellation and permanent sentinel errors are
   never retried.

## 2. Resumable downloads

```text
transfers.download (unified path, destination)
  -> ops.DownloadToFile: resolve account/remote, stat, acquire read lease
  -> transfer.Manager.Download:
       stat provider (size/ETag), validate destination/account/key
       load or create journal + part under data root
       for offset < size (8 MiB chunks):
           ReadRange with retry/backoff
           WriteAt, file.Sync()
           update running SHA-256, journal.Done, journal.PrefixSHA256
           atomic journal write, progress callback -> activity tracker
       full SHA-256/MD5/SHA-1 hash, compare with incremental SHA-256
       compare every remote ChecksumProvider field + size
       atomic publish part -> destination, remove journal
  -> mark activity completed with verified/verification/sha256/resumed
```

### Journal and key

The download key is `sha256(accountID "\0" remotePath "\0" destination)` (hex).
Journals are stored at `state/transfers/downloads/<key>.json` and part files at
`tmp/downloads/<key>.part`, both mode `0600`. The key identity prevents
different accounts/destinations from colliding; stale journals for the same
account and destination from a different remote key are removed best-effort at
download start (unless another download for that key is in flight).

Journal shape (`internal/transfer/download.go`, version 1):

| Field | Meaning |
| --- | --- |
| `version`, `kind` | Journal format version and `"download"` |
| `key`, `accountId`, `remotePath`, `destination` | Identity validated on resume |
| `etag`, `size` | Remote version/size at start; must match on resume |
| `chunkSize` | Sequential fetch chunk size (default `DefaultDownloadChunkSize` = 8 MiB) |
| `done` | Bytes durably written and covered by the prefix hash |
| `prefixSha256` | SHA-256 hex of the first `done` bytes |
| `createdAt`, `updatedAt`, `state`, `error` | Timestamps and state (`downloading`, `paused`, `failed`) |

A journal is accepted only when `version==1`, `kind=="download"`, key/account/remote/
destination match, `etag` and `size` equal the current remote values, and
`0 <= done <= size`. Otherwise both journal and part are deleted. The manager
also demotes `DownloadOptions.ETag` checks: if the caller supplied an ETag and
the remote stat exposes a different ETag, the operation fails with
`ErrConflict`; a supplied `Size` that differs from the remote size also fails
with `ErrConflict`.

### Resume validation and prefix hash

- `partial` file must be a regular file of at least `done` bytes; otherwise
  resume fails and the pair is discarded.
- The first `done` bytes are streamed through SHA-256 and compared
  case-insensitively with `prefixSha256`. A mismatch means corruption or a
  foreign write, so the part and journal are discarded.
- If the part is longer than `done` (for example a crash after `Sync` but before
  the journal update), bytes after `done` are truncated away and the file is
  synced before fetching continues.
- The resumed hash state is seeded with the verified prefix and the chunk
  counter continues from `done`. After the final chunk, the full part is hashed
  again with `ComputeFileChecksums` (SHA-256 + MD5 + SHA-1) and the incremental
  SHA-256 must match the final hash byte-for-byte.

### Range reads, retries and errors

Each loop iteration checks `ctx.Err()`, computes `n = min(chunkSize, size-offset)`,
and calls `ReadRange` through `readRangeRetry`.

- `readRangeRetry` retries up to 4 attempts with delays 200 ms, 400 ms, 800 ms.
  Non-retryable sentinels: `context.Canceled`, `context.DeadlineExceeded`,
  `ErrNotFound`, `ErrAuth`, `ErrPermission`, `ErrIntegrity`, `ErrConflict`,
  `ErrInvalidPath`, `ErrNotSupported`, `ErrAlreadyExists`. `ErrUnavailable`
  and generic transport errors are retried.
- A short read (fewer bytes than requested before EOF) is an integrity error:
  part and journal are marked failed and the destination is untouched.
- Write or sync failures mark the journal paused and keep partial data for
  resume.
- Context cancellation marks the journal paused and returns the context error;
  `ops.DownloadToFile` records the activity as canceled. There is no dedicated
  daemon "cancel download" method yet; cancellation is driven by request
  context/client disconnect, and a later call with the same
  account/remote/destination resumes. `transfer.Manager.CancelDownload` exists
  for programmatic cleanup of part and journal.

### Integrity verification matrix

After the part is complete:

1. Size must equal the stat size from the start of the download.
2. Full SHA-256 must equal the incremental hash.
3. If `DisableChecksumVerify` is false (default), the manager asks
   `ChecksumProvider.RemoteChecksum(ctx, remotePath)` when the provider
   implements it:
   - If the provider lacks the interface, or returns `ErrNotSupported`/`ErrNotFound`,
     verification is `sha256+size` (local integrity only).
   - Otherwise the remote `Size` must equal the local size, and **every**
     non-empty checksum field returned is compared:
     - `MD5` lowercase hex vs local MD5
     - `SHA1` vs local SHA-1
     - `SHA256` vs local SHA-256
     - `ContentHash` vs local Dropbox content hash (4 MiB blocks: SHA-256 each
       block, concatenate raw digests, SHA-256 the concatenation)
   - If no checksum fields are populated, verification is `sha256+size`.
   - If one or more match, verification is `sha256+` plus the matched field
     names, for example `sha256+md5`, `sha256+sha1`, `sha256+content_hash`,
     `sha256+md5+sha1`.
   - A mismatch in any field returns `ErrIntegrity`; the journal is marked
     failed and the part is left in place (not deleted) while any existing
     destination is preserved.
   - A provider error fetching the checksum pauses the download so it can be
     resumed.
4. If `DisableChecksumVerify` is true, verification is `sha256` and no remote
   metadata is consulted. This opt-out is internal/test-facing; API and CLI
   paths use the default verification.

Provider checksum exposures:

| Provider | `RemoteChecksum` fields | Notes |
| --- | --- | --- |
| Local / NAS | none | `sha256+size` |
| Demo | none | `sha256+size` |
| WebDAV | none | `sha256+size` (ETag is used only for version checks, not as content checksum) |
| S3 | `Size`, `SHA256`/`SHA1` if returned in `x-amz-checksum-*`, `MD5` from `x-amz-checksum-md5` if present, `ETag` | ETag itself is not treated as a content checksum here; multipart ETag comparisons happen during multipart uploads. SSE-KMS ETags differ from MD5 and are not assumed to be MD5. |
| Google Drive | `Size`, `MD5` (`md5Checksum`), `ETag` (quoted Drive etag) | Google Docs/Sheets/Slides are not downloadable |
| Dropbox | `Size`, `ContentHash`, `ETag` | ETag combines file ID/content hash when both exist |
| OneDrive | `Size`, `SHA1` (Graph `sha1Hash`), `ETag` | QuickXorHash/CRC32 are not used for verification |

### Atomic publish

`publishPart` creates the destination parent (`0755`) and renames the verified
part over the destination:

- Same filesystem: `os.Rename(part, destination)`.
- Cross-device (`EXDEV`): copies into a hidden
  `.skyfiles-<key>.part` file in the destination directory, `Sync`s, closes,
  renames the hidden file over the destination, and removes the source part.
- Windows: if rename fails because the destination exists, the destination is
  removed and rename is retried. This is a small non-atomic window on Windows
  when replacing an existing file.
- Publish failures mark the journal paused so the verified data can be
  retried; the journal is removed only after successful publish.

Zero-byte remote files are allowed: the loop performs no reads, size 0 is
verified, an empty part is published, and the result is verified normally. A
negative remote size is rejected with `ErrIntegrity`.

### Download result shape

`transfer.DownloadResult` is returned by `transfers.download` and the CLI
decodes it into lowercase fields. In the current Go type the fields have no
JSON tags, so the JSON keys on the wire are PascalCase:
`Destination`, `Size`, `SHA256`, `MD5`, `SHA1`, `Verified`, `Verification`,
`Resumed`, `BytesFetched`. `BytesFetched` counts bytes fetched during this call
(excluding a resumed prefix). Clients should tolerate this naming until the
response tags are normalized (tracked in [improvements.md](improvements.md)).

## 3. Resumable uploads (`UploadStaged`)

Uploads always start from a staging file inside the SkyFiles data root. Dirty
file handles, chunked sessions, CLI `put` and the frontend all converge on
`transfer.Manager.UploadStaged`, which selects the provider's native resumable
protocol when available and a verified fallback otherwise.

```text
stagingPath (data root)
  -> verify staging file: size, regular file, SHA-256 + MD5 + SHA-1
  -> check expected Size/SHA256 options (ErrIntegrity on mismatch)
  -> journal key = sha256(accountID "\0" remotePath "\0" sha256 "\0" size)
  -> remote preconditions: not a directory, overwrite/ETag rules
  -> ResumableUploader?
       yes: provider.ResumableUpload(src io.ReaderAt, opts)
            OnCheckpoint -> persist provider checkpoint atomically
            validate result/checksums, delete journal -> verified
       no : up to 4 attempts prov.Upload(whole file)
            stat remote (retry), size check
            read-back SHA-256 from remote ranges (default)
            optional ChecksumProvider comparison
            delete journal -> verified
```

### Staging validation and journal

At entry `UploadStaged` stats the staging path (must be a regular file), hashes
it once for SHA-256, MD5 and SHA-1 plus size, and rejects:

- an `opts.Size` that differs from the staged file size (wrapped
  `ErrIntegrity`);
- an `opts.SHA256` option that is malformed (`ErrInvalidPath`) or differs from
  the computed SHA-256 (`ErrIntegrity`).

The upload key is `sha256(accountID "\0" remotePath "\0" sha256Hex "\0" size)`.
Journals live at `state/transfers/uploads/<key>.json`; uploads for the same key
are guarded against concurrent duplicates (`ErrConflict`). Stale journals for
the same account/remote/staging file with a different key are removed
best-effort. The staging file is never modified or deleted by the manager.

Journal fields (version 1):

| Field | Meaning |
| --- | --- |
| `version`, `kind` | Format version and `"upload"` |
| `key`, `accountId`, `remotePath`, `stagingPath`, `size`, `sha256` | Identity |
| `overwrite`, `expectedEtag` | Requested destination semantics |
| `providerCheckpoint` | Opaque provider JSON checkpoint, stored verbatim when valid JSON or as a `"b64:<base64>"` JSON string for binary checkpoints |
| `resumed`, `createdAt`, `updatedAt`, `state`, `error` | Metadata and state (`uploading`, `paused`, `failed`) |

A journal is reused only when all identity fields (including overwrite flag
and expected ETag) match. Otherwise it is discarded and a new journal is
created. `hasCheckpoint` marks a resumed provider upload.

### Remote preconditions

Before upload the manager stats the destination:

- Existing directory -> `ErrAlreadyExists`.
- `Overwrite=false` and destination exists -> `ErrAlreadyExists`, except when
  the provider is a `ResumableUploader` and the journal already has a provider
  checkpoint: this permits resuming a multipart session after an ambiguous
  commit where the destination may already have been created.
- `Overwrite=true` with `ExpectedETag != ""`: destination must exist and its
  ETag must equal `ExpectedETag`; a missing file or changed ETag returns
  `ErrConflict`. This is the conflict check used by dirty handles and resumed
  chunked sessions.

### Provider checkpoint contract

`providers.ResumableUploadOptions` includes `Path`, `Size`, `Overwrite`,
`SHA256`, `Checkpoint`, `OnCheckpoint` and `OnProgress`. The contract requires
providers to:

- start a new session when the checkpoint is expired, malformed, or belongs to
  a different path/size/SHA-256;
- call `OnCheckpoint` after every durable remote step and stop preserving the
  remote session if it returns an error (the manager treats that error as
  pauseable);
- fail `Overwrite=false` before modifying an existing destination;
- replace visible destinations only at final commit where supported;
- on success report `Verified=true` only after comparing remote size and every
  checksum exposed; any mismatch returns `ErrIntegrity`.

The manager validates the provider result again: non-nil, `Verified`, not a
directory, reported file size equals staged size, `Checksum.Size` if non-zero
matches, and `matchChecksumFields` re-compares returned MD5/SHA-1/SHA-256/
content hash against the local digests. Only then is the journal removed. On
provider error, `ErrIntegrity` marks the journal failed; other errors (context
cancellation, transient failures) mark it paused and keep the checkpoint for
resume. `res.Resumed` is propagated; `UploadResult.Resumable` is true.

### Fallback upload (no `ResumableUploader`)

Used by local, demo and WebDAV providers:

1. Up to four attempts call `prov.Upload` with a `ReaderAt`/file reader and a
   progress wrapper that caps reported bytes at the file size. Retryable
   errors back off 200/400/800 ms; context cancellation and permanent sentinels
   do not retry. `ErrIntegrity` marks the journal failed, others pause.
2. Remote `Stat` with up to four retried attempts. Missing file -> integrity
   failure. Directory -> integrity failure. Remote size mismatch -> integrity
   failure.
3. Unless `SkipReadBackVerify` is set (default is verify), the remote file is
   read back in 4 MiB ranges (each read retried up to four attempts with
   backoff) and hashed with SHA-256; a short read is an integrity failure
   immediately, and a digest mismatch fails the upload. Read errors pause the
   journal.
4. If the provider implements `ChecksumProvider`, `RemoteChecksum` values are
   compared against local digests; a size mismatch or any checksum mismatch
   fails the upload.
5. Verification label is `sha256+readback`, or `sha256+size` when read-back was
   explicitly skipped. The journal is removed and `Resumable` is false.

This is a whole-file retry plus read-back verification, not chunk-level resume.
For large files on WebDAV it doubles network work (upload then read back) and a
connection drop restarts from byte zero.

### Provider resumable upload details

| Provider | Default chunk/part size | Protocol and checkpoint | Resume/recovery behavior | Remote verification |
| --- | --- | --- | --- | --- |
| S3-compatible | 8 MiB (`defaultPartSize`; tests may override `partSize`), max 10,000 parts | CreateMultipartUpload, UploadPart, CompleteMultipartUpload; checkpoint JSON includes version, path, size, SHA256, upload ID, part size and completed parts with ETag/MD5/SHA256/size | On resume validates checkpoint against remote `ListParts` (part numbers, sizes, ETags); expired/missing upload starts fresh; per-part errors fail integrity or pause | Requires remote size; finalizes a computed multipart ETag tree from local parts and compares the complete ETag; verifies SHA-256 if `x-amz-checksum-sha256` is exposed; checks single-part ETag/MD5 when not multipart; labels `size+multipart_etag`, `size+sha256`, `size+etag` or `size`. Zero-byte uses single PUT with `Content-MD5` and size/optional checksum verification. |
| Google Drive | 8 MiB (must be a multiple of 256 KiB; tests override) | Resumable upload session (`Location` URI); checkpoint JSON stores session URI/file ID/progress and metadata | Queries session status to recover ambiguous chunk failures; supports new file uploads, updates of existing files, expired session restart, checkpoint resume; integrity failure deletes a newly created file best-effort but never deletes an in-place update | Remote size and MD5 (`md5Checksum`) when present; label `size+md5` or `size` |
| Dropbox | 8 MiB (Dropbox allows up to 150 MiB per chunk) | `/files/upload_session/start`, `append_v2`, `finish`; JSON checkpoint with session ID, offset, path/size/SHA256 | Recovers `incorrect_offset` responses up to a bounded limit (`ErrConflict` if exceeded), restarts expired sessions up to 3 times (`ErrUnavailable` after), treats committed-but-ambiguous finish conflicts as success if metadata matches | Always compares Dropbox `content_hash` (4 MiB SHA-256 tree) and size; label `size+content_hash`; mismatch is `ErrIntegrity` |
| OneDrive | 10 MiB (multiple of 320 KiB; tests override) | Graph createUploadSession and ranged PUT chunks; checkpoint stores upload URL/expiry/offset | Status query (`GET` upload URL) recovers next expected offset; expired session starts fresh; supports checkpoint resume | Compares Graph `sha1Hash` when present and remote size; labels `size+sha1` or `size`; size/hash mismatch is `ErrIntegrity` |

All three OAuth providers plus S3 are covered by fake-server resumable tests
(resume, zero-byte, overwrite conflicts, expiry, integrity mismatch, ambiguous
chunk recovery). None have been verified against live provider accounts yet.
S3 request signing uses SigV4 with standard headers; SSE-C headers and custom
extra headers are not exposed. For SSE-KMS objects, ETags can differ from MD5,
so verification relies on size and any exposed checksum headers.

## 4. Chunked client upload sessions

Browser and CLI clients that stream bytes themselves use the chunked upload
session API. Bytes are assembled in `staging/uploads/<id>.part` with a
journal at `staging/uploads/<id>.json`; finish uploads the verified staging
file through `UploadStaged` (provider multipart/resumable or fallback).

```text
uploads.create  -> session id upl_..., staging file, journal, activity record
uploads.append  -> exact offset == received, optional chunk SHA-256,
                   size bounds, WriteAt + Sync + journal update, activity progress
uploads.finish  -> require received == size, final SHA-256 check, provider upload
                   with expected ETag, verify, clean staging, complete activity
uploads.abort   -> remove journal/part and staged-upload journals, cancel activity
uploads.list    -> pending sessions newest first
```

### Session lifecycle and validation

- `CreateUpload` requires an account ID, a normalized file remote path, a size
  `>= -1` (`-1` means unknown at the manager layer; the daemon/engine
  `uploads.create` requires `size >= 0`), optional expected SHA-256, and creates
  a random `upl_<24 hex>` ID with an exclusive `0600` staging file that is
  synced before the journal is written. State starts at `staging`.
- `UploadSession` JSON fields: `id`, `accountId`, `remotePath`, `localPath`
  (staging path), `size`, `received`, `overwrite`, `sha256` (expected full
  hash), `createdAt`, `updatedAt`, `state`. Inside the manager the journal
  states are `staging`, `uploading`, `paused` and `failed`; sessions are deleted
  on success, and listing ignores finished sessions.
- `AppendUpload` locks per session ID, requires state `staging`, and requires
  `offset == received` exactly. A mismatch returns `*OffsetError{Expected,
  Actual}` which unwraps to `ErrConflict` (over the daemon API this becomes
  code `conflict` with the expected/got counts in the message; clients resync
  by listing sessions or refetching the current offset). Optional chunk
  SHA-256 must match the chunk or returns `ErrIntegrity`. When size is known,
  the chunk may not exceed the declared size. Chunks are written at the given
  offset (`WriteAt`), the staging file is `Sync`ed, and the journal is updated
  atomically with the new `received` count.
- `FinishUpload` accepts `staging`, `uploading` (crash recovery) or `paused`.
  When a known size is set, `received` must equal `size`. The staging file must
  exist, be regular, have at least `received` bytes (extra trailing bytes are
  truncated), and pass a full SHA-256 check against the expected hash; a hash
  mismatch marks the journal `failed` and returns `ErrIntegrity`. On success
  the journal is removed while the staging file is left for the caller to
  promote or delete. On upload failure the journal returns to `staging` with
  the error so finish can be retried, preserving the underlying staged-upload
  journal and provider checkpoint.
- `AbortUpload` removes the session journal, staging part and any staged upload
  journals referencing that staging path; unknown sessions are a no-op.
- `ListUploadSessions` returns pending sessions sorted newest-updated first and
  is persisted across daemon restarts.

### Engine integration and activity

`internal/ops` wires sessions into the VFS, leases and activity tracker:

- **Create:** validates unified path/name, resolves account/remote path, stats
  the destination. An existing directory returns `ErrAlreadyExists`; an
  existing file with `overwrite=false` returns `ErrAlreadyExists`; an existing
  file with overwrite records its version and ETag. Acquires a write lease,
  creates the transfer session, maps the session to its lease/expected ETag
  and starts an activity record with `kind="upload"`, `protocol="chunked-resumable"`,
  total bytes and received count.
- **Append:** updates the activity record progress to the session's received
  bytes.
- **Finish:** requires `received == size`, marks activity `verifying`, reacquires
  a write lease if the daemon restarted or the mapping was lost (and rechecks
  overwrite/ETag), runs `FinishUpload` via the account provider, re-stats the
  saved remote file, marks activity completed with verification details,
  releases the lease, removes the client staging copy and session journal.
  Cancellation marks activity canceled; other errors fail it.
- **Abort:** cancels activity, releases the lease and clears mappings before
  aborting the transfer session.
- **UploadLocalPath / `uploads.uploadLocal`:** stats the local source, computes
  full checksums and resolves the unified destination. It looks for a matching
  incomplete `staging` session (same account, remote path, size, overwrite,
  expected SHA-256, received <= size, existing part) and resumes it if found;
  otherwise it creates a session. It reads the source in 8 MiB chunks with
  `ReadAt`, appends each chunk with its chunk SHA-256, and calls finish. This is
  how CLI `put` (including stdin buffered under `tmp/cli-upload-*`) and the
  real frontend adapter's local file upload work.

### Session limits and caveats

- Offset mismatch responses through the daemon API do not carry structured
  `expected`/`actual` JSON fields; the client sees `code: "conflict"` and the
  message, then should call `uploads.list` (or its in-memory session record) to
  resync.
- Upload chunks travel as base64 in the JSON envelope (`uploads.append`), and
  the daemon caps request bodies at 256 MiB; practical chunks are much smaller
  (the frontend uses 8 MiB raw chunks).
- There are no per-file pause/resume/cancel controls in the UI yet; the API's
  `uploads.abort`, request cancellation and session resume exist, and the
  frontend resumes pending sessions automatically. Roadmap work covers explicit
  UI controls.
- Unknown-size sessions are supported by the transfer manager but not accepted
  by `uploads.create` at the engine boundary.
- Chunked session completion requires the staging file's full size to match the
  declared size before uploading; interrupted appends resume from the last
  durably written chunk.

## 5. Activity tracker and history

`internal/activity.Tracker` feeds the bottom ActivityBar, the right-sidebar
Transfers panel and `transfers.*` daemon methods.

- **Active records** live in memory keyed by random `tr_<24 hex>` ID. `Start`
  assigns an ID if missing, defaults status to `running`, clamps transferred
  bytes to `[0, total]`, timestamps the start, zeros speed, and seeds samples.
- **Progress** is monotonic: negative values clamp to 0, values above known
  total clamp to total, and lower updates are ignored. Each progress call adds
  a `{at, bytes}` sample; samples older than a 6 second window are dropped.
  Speed is 0 until at least 3 samples exist; otherwise
  `(latest.bytes - oldest.bytes) / max(latest.at - oldest.at, 1s)`, clamped at
  zero. Short intervals are treated as at least one second to smooth bursts.
- **SetStatus** changes active status/error without finishing (used for
  `verifying` during finish/upload).
- **Complete** moves the record to history as `completed` with `verified`,
  `sha256`, `verification`, `resumed`, `finishedAt`, transferred bytes set to
  total when total is known, and speed 0. **Fail** records `failed` with error.
  **Cancel** records `canceled` with error "Canceled". History is prepended
  newest-first and capped at 500 (`defaultHistoryLimit`).
- **Persistence:** every finish/clear/close writes
  `state/transfers/history.json` atomically (`0600`) under the data root.
  Startup skips unreadable history; corrupt JSON starts empty without crashing
  or clobbering until the next write. Records that are missing `finishedAt` or
  still in `running`, `queued` or `verifying` state are converted to `failed`
  with error "Interrupted by app exit"; timestamps are normalized to UTC,
  history is sorted newest-first and truncated to the cap.
- **Listing:** active records (newest started first) followed by history (newest
  finished first), limited to the requested count (daemon default 200; `<=0`
  returns all at the tracker layer). `transfers.list` defaults `limit` to 200
  when unset; the UI requests 80.
- **Summary:** active counts and speeds summed by kind, total speed, pending
  bytes (positive `total - transferred` per active record), history count,
  completed count and failed count.
- **Naming/protocols used by engine:** downloads use protocol
  `resumable-range`; handle-flush uploads use `multipart/resumable` when the
  provider implements `ResumableUploader` else `single+verified`; chunked
  session uploads use `chunked-resumable`. Completed uploads and downloads
  record `verified`, `sha256`, `verification` (for example
  `sha256+md5`, `size+multipart_etag`, `sha256+readback`) and `resumed`.

`TransferRecord` wire shape (see [daemon-api.md](daemon-api.md) for endpoint
payloads):

```json
{
  "id": "tr_0123456789abcdef01234567",
  "kind": "download",
  "accountId": "acc_...",
  "accountName": "Google Drive",
  "remotePath": "/Google Drive/Photos/hero.png",
  "name": "hero.png",
  "localPath": "/home/user/Downloads/hero.png",
  "totalBytes": 4000000,
  "transferredBytes": 4000000,
  "bytesPerSecond": 0,
  "protocol": "resumable-range",
  "status": "completed",
  "resumed": true,
  "verified": true,
  "sha256": "lowercase-hex",
  "verification": "sha256+md5",
  "startedAt": "2026-12-18T12:00:00Z",
  "updatedAt": "2026-12-18T12:00:05Z",
  "finishedAt": "2026-12-18T12:00:05Z"
}
```

`TransferSummary` wire shape:

```json
{
  "activeCount": 0,
  "activeUploads": 0,
  "activeDownloads": 0,
  "uploadBytesPerSecond": 0,
  "downloadBytesPerSecond": 0,
  "totalBytesPerSecond": 0,
  "pendingBytes": 0,
  "historyCount": 3,
  "completedCount": 2,
  "failedCount": 1
}
```

Statuses: `queued`, `running`, `verifying`, `paused`, `completed`, `failed`,
`canceled`. Kinds: `upload`, `download`.

## 6. Transfer-related API endpoints

All calls go to `POST /api/v1/call` with the loopback bearer token and JSON
envelope described in [daemon-api.md](daemon-api.md).

| Method | Args | Result |
| --- | --- | --- |
| `transfers.download` | `{path, destination, surface?, sessionId?}` | Download result (`Destination`, `Size`, `SHA256`, `MD5`, `SHA1`, `Verified`, `Verification`, `Resumed`, `BytesFetched`; currently PascalCase keys) |
| `uploads.create` | `{path, size, overwrite, sha256?, surface?, sessionId?, owner?}` | `UploadSession` |
| `uploads.append` | `{id, offset, data (base64), sha256?}` | Updated `UploadSession` |
| `uploads.finish` | `{id, surface?, sessionId?, owner?}` | `{file: RemoteFile, sha256, verified, verification, resumed, resumable}` |
| `uploads.abort` | `{id}` | `{ok: true}` |
| `uploads.list` | `{}` | `UploadSession[]` |
| `uploads.uploadLocal` | `{localPath, path, overwrite, surface?, sessionId?, owner?}` | `{file: RemoteFile, sha256, verified, verification, resumed, resumable, bytesFetched}` (`bytesFetched` equals uploaded size) |
| `transfers.list` | `{limit?}` (default 200) | `TransferRecord[]` |
| `transfers.summary` | `{}` | `TransferSummary` |
| `transfers.clearHistory` | `{}` | `{ok: true}` |

Request limits and CLI notes:

- `files.download` is a base64 compatibility path capped at 256 MiB (spooled
  through the resumable transfer manager into `tmp/spool/`); larger files must
  use `transfers.download`, a mount, or the CLI. A future streaming browser
  download endpoint is on the roadmap.
- The daemon body limit is 256 MiB; `files.upload` base64 compatibility uploads
  are bounded by the same body limit, while `uploads.*` chunks are intended to
  be much smaller.
- CLI `skyfilesd get <remote> <local>` calls `transfers.download`;
  `get -` uses `files.download`; `put` calls `uploads.uploadLocal`; `transfers
  list|summary|clear-history` call the corresponding methods.

## 7. Known limits and planned improvements

Implemented limits that callers should account for:

- Downloads are a single sequential range stream per file; there is no parallel
  range download yet.
- WebDAV/local/demo uploads are whole-file retry plus read-back SHA-256, not
  chunk-resumable. WebDAV/Nextcloud chunking is planned.
- Per-file pause/resume/cancel UI controls are not implemented; the frontend
  resumes pending chunked sessions automatically, and transfers abort on
  context cancellation or explicit `uploads.abort`.
- Journals are not garbage-collected globally when destinations or accounts
  disappear; stale journals are cleaned only in related-key paths. See
  [improvements.md](improvements.md) for proposed janitor/cleanup work.
- The `transfers.download` response uses PascalCase keys; a tagged response
  struct is a small compatibility cleanup.
- The frontend polls transfers once per second; live events over Wails are
  planned.
- Live OAuth provider accounts and real S3 SSE-KMS/multipart edge cases have
  not been validated in a live environment yet.
- Large-file hashing work (full checksums at staging, finish, and provider
  verification) is CPU/IO-heavy and repeated in several places; optimization
  opportunities are listed in [improvements.md](improvements.md).
