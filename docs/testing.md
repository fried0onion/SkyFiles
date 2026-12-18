# SkyFiles Testing and Verification

SkyFiles uses Go tests for the engine, providers, daemon, mounts, media,
transfers, OAuth, uninstall and appservice bridge, plus strict TypeScript
checking and a Vite production build for the frontend. Tests avoid live
network providers: cloud/WebDAV/S3 behavior is exercised against local
`httptest` fake servers and on-disk temp data roots, with real ffmpeg/ffprobe
and FUSE used when available.

Related documents: [development.md](development.md),
[architecture.md](architecture.md), [transfers.md](transfers.md),
[media-playback.md](media-playback.md), [improvements.md](improvements.md),
[RELEASING.md](RELEASING.md).

## 1. How to run tests

```bash
# All Go tests (FUSE mount test not compiled without the skyfuse tag)
go test ./...

# Tagged run matching CI on Linux (includes internal/mount FUSE test)
go test -tags "skyfuse,fuse3" ./...

# Focused packages
go test ./internal/transfer -v
go test ./internal/providers/cloud -v
go test ./internal/media -v
go test ./internal/daemon -v

# Real FUSE mount integration test (requires skyfuse tag, /dev/fuse, fusermount3)
go test -tags "skyfuse,fuse3" ./internal/mount -run TestFuseMountReadWrite -v

# Short mode skips the appservice real-daemon E2E test
go test -short ./...

# Race detector (not validated in the current Linux/arm64 environment; see notes)
go test -race ./internal/...

# Frontend strict typecheck and production build
cd frontend
npm run typecheck   # tsc --noEmit
npm run build       # tsc --noEmit && vite build
```

Test prerequisites and skip behavior:

| Test area | Requirement | If missing |
| --- | --- | --- |
| FUSE mount (`TestFuseMountReadWrite`) | `skyfuse` build tag (and Linux `fuse3`/libfuse3-dev at build); `/dev/fuse` + `fusermount3` at runtime | Test is not compiled without `skyfuse`; with `skyfuse` it calls `t.Skipf` if FUSE reports unavailable, permission or mount errors |
| Media/probe/transcode/thumbnail tests | `ffmpeg` and `ffprobe` (resolved from `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`, sibling path or `PATH`) | Tests calling media operations call `t.Skip`/`t.Skipf` when ffmpeg/ffprobe is unavailable or cannot generate fixtures; `TestMissingFFmpeg` still runs using explicit nonexistent paths |
| AppService E2E (`TestServiceCallEndToEnd`) | Go toolchain available to build `skyfilesd` binary; not `-short` | Skips in short mode or if `go` tool is unavailable |
| All other tests | Standard Go toolchain; no network; temp dirs under test control (`t.TempDir()`, `SKYFILES_HOME` overrides) | Fail |

The FUSE integration test uses a real mountpoint under `t.TempDir()`, lists
the mounted root/account folders, reads a file through the mount, writes a new
file through the mount and verifies it via the engine, creates/removes a
directory, renames and overwrites a file through the mount, and unmounts.
Daemon tests use a temp data root with a demo account and an in-process
`daemon.Server` over loopback.

## 2. Test inventory by package

Counts below reflect the 0.1.0 tree (158 `Test*` functions across 15 packages
at the time of writing, including the `skyfuse`-tagged FUSE integration test
that is excluded from untagged builds; all named test functions are listed in
the source files).

| Package | Test functions | What is covered |
| --- | --- | --- |
| `internal/activity` | 9 | Start/progress/summary/speed; completion persistence; 500-entry history cap; fail/cancel/history ordering; clear history; interrupted records converted to failed and persisted; corrupt history starts empty; no writes outside the data root; concurrent start/progress/summary/list |
| `internal/appservice` | 3 | `app.info` and invalid JSON envelopes; uninstall plan via Service; E2E against a real built `skyfilesd` process (`AppInfo`, `Service.Call` flows) |
| `internal/cache` | 11 | Range chunk caching and fetching only missing blocks; clamping/zero-length reads; staging promotion and full read; pin/unpin budgets and stats; eviction priority; expired vs fresh hot retention; free-space pressure eviction; staging recovery/persistence; separate thumbnail budget with segmented LRU; clear behavior; defaults and entry dropping |
| `internal/config` | 4 | Account creation and encrypted credential round trip; favorites/recent/account removal cleanup; settings validation and persistence; OS integration manifest dedupe/list/clear |
| `internal/daemon` | 4 | End-to-end with WebDAV mount (bootstrap fields, listings, upload/read/thumbnail, mkdir/copy/move/stat/delete, WebDAV mount read/write via HTTP, handle write/close/read, locks list, pin, cache stats, media URL range, unmount); chunked resumable upload integrity/offset/checksum/listing/finish/download/activity/clear history; media info + direct range + in-app transcode fragmented MP4 (ffmpeg required); settings save validation/persistence and uninstall plan/execute |
| `internal/locks` | 10 | Shared reads; read blocks foreign write; write allows foreign reads; write blocks foreign writes; same-session acquisition; recursive mutation checks; rename checks; TTL expiry; release and release-session; concurrent stress |
| `internal/media` | 10 | Thumbnails from file/bytes/range (image/video); missing ffmpeg behavior; canceled context; ffprobe MP4 WebView compatibility and MKV/AC3 transcode requirement; playback URL validation and loopback ProbeURL; transcode arguments (quality/hardware/software); real fragmented-MP4 transcode output and temp cleanup; H.264 encoder listing (skips if none advertised) |
| `internal/mount` | 5 | WebDAV mount flow; WebDAV account-scoped mount; auto FUSE→WebDAV fallback and invalid mode validation; shutdown unmounts all; tagged real FUSE mount read/write/rename/unmount integration test |
| `internal/oauth` | 3 | PKCE verifier/challenge and authorization URL; loopback authorization flow + token refresh against fake server; invalid state rejection |
| `internal/ops` | 15 | Unified root + local list/stat/search; open/read range cache/leases; write handle edit/flush/promote/abort; flush and write-after-flush; truncate/create/create-conflict; conflict on flush; upload/put/mkdir/download/errors; delete/move lease checks; copy cross-account and move; pin/unpin/stats/too-large; thumbnail caching and disabled setting; staging recovery after reopen; scope resolution and mount path mapping; engine close flushes dirty handles |
| `internal/providers` | 18 | S3 spec/factory, SigV4 known vector and encoding, request signing including `Content-MD5`, CRUD (upload/mkdir/copy/move/delete/stat/list), list pagination, error mapping, resumable multipart full upload/resume/integrity failures/overwrite+zero-byte, remote checksum. WebDAV spec/validation, provider CRUD, namespace/href mapping, read-range 200 slicing and bearer token, error mapping, base-path escaping |
| `internal/providers/cloud` | 28 | Dropbox, Google Drive, OneDrive fake-server core operations and `RemoteChecksum`; for each provider: chunked resumable uploads, checkpoint resume, expired session behavior, overwrite conflicts, zero-byte uploads, integrity mismatch handling; plus Google ambiguous-chunk recovery/update-existing/conflicts, Dropbox incorrect-offset recovery, OneDrive resume query/size mismatch |
| `internal/transfer` | 30 | Hashing helpers and Dropbox content hash; downloads: success with checksum, content-hash/size-only verification, resume after failure, transient retry, corrupted prefix restart, trailing-part truncation, ETag change restart, validation/conflicts, integrity mismatch quarantine preserving destination, checksum provider error pausing for resume, cancel download + pending ordering, in-flight guard; uploads: staged resumable success/checkpoint resume/integrity/preconditions/modified staging; fallback success/read-back mismatch/retry non-retryable/provider checksum mismatch/skip read-back; chunked: complete flow, wrong expected SHA, incomplete/abort, list survives restart, finish resumes provider checkpoint, unknown size |
| `internal/uninstall` | 5 | Plan modes (`everything`, `keep-settings`, `keep-data`); execute everything removes root; keep-settings preserves accounts/secrets; dirty staging blocks deletion unless forced; integration entries removed |
| `internal/vfs` | 3 | Unified root and local operations; search and path traversal validation; demo provider seeds workspace |

CLI (`cmd/skyfilesd`) has no dedicated `_test.go` files in this tree; its
behavior is exercised indirectly through daemon API tests (used by the CLI),
manual CLI checks, and documented CLI contract. Adding command-level tests with
an in-process/temp daemon is a known test gap (see
[improvements.md](improvements.md)).

### Notable test techniques

- **Fake servers:** `httptest.Server` implementations emulate WebDAV, S3
  (including multipart/resume endpoints and SigV4 verification), Google Drive,
  Dropbox and OneDrive Graph APIs, including rate-limit/error responses and
  ambiguous/offset recovery cases. All provider tests are hermetic.
- **Fault injection:** transfer tests use a fake provider with configurable
  read/write/short-read/checksum failures, fake clocks/sleep injection for
  deterministic retry/backoff timing, controllable cleanup/cancel, and
  corrupt/truncate part files to test journal recovery.
- **Temp data roots:** tests set `SKYFILES_HOME` to temp directories and
  assert no writes escape the root (for example `TestNoWritesOutsideRoot`).
- **Media fixtures:** media/playback/daemon tests generate small H.264/AAC MP4
  and H.264/AC3 MKV files with ffmpeg at runtime (skipping if ffmpeg cannot
  generate them) and assert real probe classification, transcode output
  (`ftyp` fragmented MP4 header) and temp cleanup.
- **Concurrency stress:** lock manager and activity tracker include concurrent
  stress tests; transfer manager guards in-flight downloads/uploads by key.
- **Frontend verification:** no Vitest/Jest/React Testing Library or browser
  E2E test suite is present; `npm run build` runs `tsc --noEmit` (strict,
  unused checks) followed by Vite production bundling. `npm run typecheck` is
  the focused type gate. UI flows are verified manually in the standalone mock
  preview and in the Linux Wails build, and screenshots are captured from
  those runs.

## 3. CI jobs

`.github/workflows/ci.yml` runs on pushes to `main` and `dev-01`, pull
requests, and manual `workflow_dispatch`, with read-only repository
permissions (`contents: read`). Environment versions: Go `1.27.x`, Node `26`,
Wails `v3.1.0`.

| Job | Runner(s) | Steps | Coverage/limits |
| --- | --- | --- | --- |
| `linux` — Linux build and test | `ubuntu-24.04`, env `EXTRA_TAGS="skyfuse,fuse3"` | Checkout; setup Go with cache; setup Node with npm cache (`frontend/package-lock.json`); apt install `build-essential pkg-config libx11-dev libgtk-4-dev libwebkitgtk-6.0-dev libfuse3-dev fuse3`; install Wails CLI `v3.1.0`; `npm ci` in `frontend`; `npm run build`; `go test -tags "skyfuse,fuse3" ./...`; `wails3 build`; `go build -tags "skyfuse,fuse3" -trimpath -o bin/skyfilesd ./cmd/skyfilesd` | Full Go suite with FUSE tags, frontend typecheck/build, Wails desktop build and tagged daemon build. apt does not install ffmpeg/ffprobe explicitly (media tests skip unless the runner image provides them). FUSE mount test skips if `/dev/fuse`/fusermount is unavailable on the runner. Runner is amd64 (not arm64). |
| `core` — Core tests matrix | `windows-latest`, `macos-latest` (`fail-fast: false`) | Checkout; setup Go; `go test ./internal/...`; build `skyfilesd` without tags (PowerShell for Windows, bash for macOS) | Shared engine/package tests on Windows/macOS and untagged daemon build. Does not run frontend typecheck/build, Wails desktop build, tagged FUSE tests, or WinFsp/macFUSE verification. FFmpeg absent in setup so media tests may skip depending on image. |

The tag-driven release workflow (`.github/workflows/release.yml`) is separate
from CI; see [RELEASING.md](RELEASING.md) for jobs, platforms, packaging,
signing, SBOM/update manifest and post-release verification. It has not yet
been executed on GitHub runners.

## 4. Gaps and manual verification matrix

Automated coverage is strong for engine logic and fake-server provider
protocols, but the following require manual or future CI testing:

| Area | Automated coverage today | Manual / future verification |
| --- | --- | --- |
| Linux FUSE3 | Real mount integration test with patched cgofuse loader; passed on Debian 13 arm64 (`libfuse3.so.4`) | Verify additional distros (`libfuse3.so.3`) and user permissions/fusermount setups |
| Windows WinFsp | None on Windows in this environment; untagged core tests only in CI | Build with `skyfuse`, mount/unmount/read/write/rename through WinFsp, verify auto fallback to WebDAV when WinFsp absent, installer driver expectations |
| macOS macFUSE/FUSE-T | None on macOS in this environment; untagged core tests only in CI | Build with `skyfuse` (macFUSE headers) and `private_mac_apis`; verify mounts, Liquid Glass transparency/fallback, tray, DMG packaging |
| WebDAV fallback | Real in-process HTTP WebDAV client tests on Linux, account-scope and shutdown tests, daemon E2E mount operations | Verify with external clients (Finder/Explorer/Nextcloud/WebDAV CLI), authentication prompts, long-lived connections and unmount under stalled clients |
| Desktop shell and native materials | Linux Wails build and live screenshot in this environment; `Service.Call` E2E via appservice with real daemon process | Verify macOS/Windows titlebar/glass/Mica/Liquid Glass, high-DPI, tray icons, hide-on-close, quit shutdown, installers/uninstallers |
| OAuth providers | PKCE flow + refresh against fake servers; daemon oauth flow code paths unit/E2E (no live provider accounts) | Live sign-in with maintainer-owned Google/Dropbox/OneDrive OAuth clients, consent screen, refresh rotation, revoked tokens, account type variants |
| Cloud provider resumable uploads | Comprehensive fake-server tests for S3/Google/Dropbox/OneDrive, including resume/expiry/integrity/zero-byte | Live provider smoke tests for large files, rate limits, network interruption, provider quirks (SSE-KMS, shared folders, personal/business OneDrive, Docs/Sheets/Slides) |
| Media playback/transcode | Probe classification for MP4/MKV fixtures, URL validation, transcode args, real ffmpeg fragmented-MP4 output + cleanup, hardware encoder listing; daemon media proxy range and transcode E2E on Linux with ffmpeg | Verify actual WebView decode matrix on macOS WKWebView, Windows WebView2, Linux WebKitGTK; test real GPU encoders (VideoToolbox/NVENC/QSV/AMF/VAAPI); seek/scrub behavior on long videos; MPV host once implemented |
| Frontend behavior | TypeScript strict check + Vite build; manual mock preview and Linux live build; screenshots | Component/unit tests (locks, uploads, transfers panel, activity bar, video player strategies), browser E2E, accessibility screen-reader/keyboard audit, contrast checks, real-OS design QA |
| Large files, streaming and scale | Small fixtures with configurable test chunks; `files.download` 256 MiB cap untested at scale; chunked upload offsets tested with small chunks | Exercise >256 MiB downloads/uploads through CLI/UI, base64 limits, memory/CPU profiling, slow-disk fsync behavior, thousands of files/folders, long-running soak tests |
| Crash/power-loss durability | Journal resume/corruption tests simulate partial parts/journals and restart; atomic write helper tested indirectly | Power-loss/kill -9 during active chunk writes, staging save, cache index update; verify documented resume/quarantine behavior holds on real filesystems |
| Race detector | Not run locally: TSan/`go test -race` could not be validated in this Linux/arm64 environment due to a TSan VMA/shadow-memory limitation; CI has no race job | Add race-detector CI job on x86_64 Linux runners and targeted concurrency tests for cache/journal/activity/session locks |
| Security | Path validation, host/auth behavior, uninstall staging protection and integration removal covered in unit/daemon tests | Add explicit security tests for all host/token cases, fuzz provider XML/JSON and URL validators, sandbox/ffmpeg hardening checks, dependency/vulnerability scanning |

## 5. Test writing conventions

- Use table-driven Go tests with descriptive subtests; isolate filesystem
  state in `t.TempDir()` and pass `paths.New(root)`/`paths.Layout` rather than
  touching the real user data root. Use `t.Setenv("SKYFILES_HOME", ...)` where
  code resolves the default root.
- Use `httptest.Server` fake providers; never require live network accounts or
  real credentials. Keep deterministic timing by injecting clocks/sleep
  functions (as `transfer.Manager` does) rather than long sleeps.
- Assert sentinel errors with `errors.Is`/`errors.As` (`model.ErrIntegrity`,
  `ErrConflict`, `ErrLocked`, `*model.LockedError`, `*transfer.OffsetError`,
  `*uninstall.DirtyStagingError`) and verify lock holder details, activity
  records, and absence of stray files outside the data root when relevant.
- Skip gracefully with `t.Skip`/`t.Skipf` when optional external tools/drivers
  (ffmpeg, ffprobe, FUSE) are absent, and note in the test why; do not mask
  test failures as skips (for example only skip on specific FUSE environment
  errors).
- Verify no temp/journal/staging leftovers after success where the code should
  clean up (`waitForTmpEmpty`-style checks in media tests).
- Frontend changes should at minimum pass `npm run typecheck` and
  `npm run build`; add component tests when the test harness is introduced
  (see [roadmap.md](roadmap.md) and [improvements.md](improvements.md)), and
  update screenshots/docs for user-visible UI changes.
