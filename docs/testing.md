# SkyFiles Testing and Verification

SkyFiles is verified in layers:

- **Go unit/E2E tests** (`internal/**`, 180 `Test*` functions across 17
  packages in 31 `*_test.go` files at the time of writing) cover the engine,
  providers, daemon, mounts, media, transfers, OAuth, uninstall and the
  appservice bridge. They avoid live network providers: cloud/WebDAV/S3
  behavior is exercised against local `httptest` fake servers and on-disk
  temp data roots, with real ffmpeg/ffprobe and FUSE used when available.
- **Frontend unit tests** (Vitest, headless in Node — no jsdom, no browser)
  cover the pure TypeScript helpers and the in-memory mock backend that
  powers the standalone demo.
- **Strict typecheck + production build** (`tsc --noEmit` with
  `noUnusedLocals`/`noUnusedParameters`, then Vite) gates every frontend
  change, including the test files themselves.

Related documents: [development.md](development.md),
[features.md](features.md), [architecture.md](architecture.md),
[ci-builds.md](ci-builds.md), [transfers.md](transfers.md),
[media-playback.md](media-playback.md), [improvements.md](improvements.md),
[RELEASING.md](RELEASING.md).

## 1. How to run tests

### 1.1 Go tests

```bash
# All Go tests, bypassing the test cache (FUSE mount test is not compiled
# without the skyfuse tag)
go test ./... -count=1

# Tagged run matching CI on Linux (includes internal/mount FUSE test)
go test -tags "skyfuse,fuse3" ./... -count=1

# Focused packages
go test ./internal/transfer -v -count=1
go test ./internal/providers/cloud -v -count=1
go test ./internal/media -v -count=1
go test ./internal/daemon -v -count=1

# A single test (subtests: -run 'TestName/SubName')
go test ./internal/transfer -run TestDownloadResumeAfterFailure -v -count=1

# Real FUSE mount integration test (requires skyfuse tag, /dev/fuse, fusermount3)
go test -tags "skyfuse,fuse3" ./internal/mount -run TestFuseMountReadWrite -v -count=1

# Short mode skips the appservice real-daemon E2E test
go test -short ./... -count=1

# Race detector
go test -race ./internal/...
```

Race-detector caveat: `-race` is **not validated on this Linux/arm64 host**
due to a ThreadSanitizer VMA/shadow-memory limitation, so a TSan startup
failure here is an environment limitation, not a code regression. Run the
race detector on an x86_64 machine (or a future CI race job) and rely on the
concurrency stress tests on this host meanwhile.

### 1.2 Frontend unit tests

```bash
cd frontend
npm install          # installs vitest (devDependency) from package-lock.json
npm test             # vitest run — headless, exits non-zero on failure
npm run test:watch   # vitest in watch mode for local development

# Focused runs
npx vitest run src/mock/mockApi.test.ts
npx vitest run -t "formatBytes"

# The rest of the frontend gates (typecheck runs over the test files too)
npx tsc --noEmit
npm run build        # tsc --noEmit && vite build
```

Test prerequisites and skip behavior:

| Test area | Requirement | If missing |
| --- | --- | --- |
| FUSE mount (`TestFuseMountReadWrite`) | `skyfuse` build tag (and Linux `fuse3`/libfuse3-dev at build); `/dev/fuse` + `fusermount3` at runtime | Test is not compiled without `skyfuse`; with `skyfuse` it calls `t.Skipf` if FUSE reports unavailable, permission or mount errors |
| Media/probe/transcode/thumbnail tests | `ffmpeg` and `ffprobe` (resolved from `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`, sibling path or `PATH`) | Tests calling media operations call `t.Skip`/`t.Skipf` when ffmpeg/ffprobe is unavailable or cannot generate fixtures; `TestMissingFFmpeg` still runs using explicit nonexistent paths |
| AppService E2E (`TestServiceCallEndToEnd`) | Go toolchain available to build the `skyfilesd` binary; not `-short` | Skips in short mode or if the `go` tool is unavailable |
| All other Go tests | Standard Go toolchain; no network; temp dirs under test control (`t.TempDir()`, `SKYFILES_HOME` overrides) | Fail |
| Frontend Vitest suites | Node 20+ (tested on Node 26) and `npm install`; no network, browser, jsdom or Wails host needed at run time | Fail to start until dependencies are installed |

The FUSE integration test uses a real mountpoint under `t.TempDir()`, lists
the mounted root/account folders, reads a file through the mount, writes a new
file through the mount and verifies it via the engine, creates/removes a
directory, renames and overwrites a file through the mount, and unmounts.
Daemon tests use a temp data root with a demo account and an in-process
`daemon.Server` over loopback.

### 1.3 Coverage

```bash
# Go: per-package percentages, then inspect the profile
go test ./... -count=1 -cover
go test ./... -count=1 -coverprofile=coverage.out
go tool cover -func=coverage.out        # per-function percentages
go tool cover -html=coverage.out -o coverage.html

# Focused package
go test ./internal/transfer -count=1 -coverprofile=coverage.out
go tool cover -func=coverage.out
```

`coverage.out`/`coverage.html` are gitignored build artifacts; do not commit
them. There is no frontend coverage gate: Vitest runs with its default
reporter, and the frontend suites are written as behavior assertions over
helpers and the mock backend rather than coverage-chasing snapshots. If you
need frontend coverage numbers locally, add `@vitest/coverage-v8` explicitly
instead of changing the committed dependency set by accident.

## 2. Go test inventory by package

Counts below reflect the current tree (180 `Test*` functions across 17
packages, including the `skyfuse`-tagged FUSE integration test that is
excluded from untagged builds). `internal/transfer/transfer_test.go`
contributes shared fakes/helpers only and contains no `Test*` functions;
`cmd/skyfilesd` has no dedicated `_test.go` files (see gaps below). A
per-file table with exact counts is in the appendix (section 6).

| Package | Test functions | What is covered |
| --- | --- | --- |
| `internal/activity` | 9 | Start/progress/summary/speed; completion persistence; 500-entry history cap; fail/cancel/history ordering; clear history; interrupted records converted to failed and persisted; corrupt history starts empty; no writes outside the data root; concurrent start/progress/summary/list |
| `internal/appservice` | 3 | `app.info` and invalid JSON envelopes; uninstall plan via Service; E2E against a real built `skyfilesd` process (`AppInfo`, `Service.Call` flows) |
| `internal/cache` | 11 | Range chunk caching and fetching only missing blocks; clamping/zero-length reads; staging promotion and full read; pin/unpin budgets and stats; eviction priority; expired vs fresh hot retention; free-space pressure eviction; staging recovery/persistence; separate thumbnail budget with segmented LRU; clear behavior; defaults and entry dropping |
| `internal/config` | 4 | Account creation and encrypted credential round trip; favorites/recent/account removal cleanup; settings validation and persistence; OS integration manifest dedupe/list/clear |
| `internal/daemon` | 4 | End-to-end with WebDAV mount (bootstrap fields, listings, upload/read/thumbnail, mkdir/copy/move/stat/delete, WebDAV mount read/write via HTTP, handle write/close/read, locks list, pin, cache stats, media URL range, unmount); chunked resumable upload integrity/offset/checksum/listing/finish/download/activity/clear history; media info + direct range + in-app transcode fragmented MP4 (ffmpeg required); settings save validation/persistence and uninstall plan/execute |
| `internal/debuglog` | 14 | Debug-log env parsing (`SKYFILES_DEBUG` truthy/falsy/empty, `skydebug` build default, stderr toggle); disabled logging creates no file; file creation layout/format; log-before-init falls back to stderr; concurrent writes; rotation cap; secret redaction (including home-directory collapsing to `~`); init failure falls back to stderr; idempotent close; malformed format strings do not panic |
| `internal/locks` | 10 | Shared reads; read blocks foreign write; write allows foreign reads; write blocks foreign writes; same-session acquisition; recursive mutation checks; rename checks; TTL expiry; release and release-session; concurrent stress |
| `internal/media` | 10 | Thumbnails from file/bytes/range (image/video); missing ffmpeg behavior; canceled context; ffprobe MP4 WebView compatibility and MKV/AC3 transcode requirement; playback URL validation and loopback ProbeURL; transcode arguments (quality/hardware/software); real fragmented-MP4 transcode output and temp cleanup; H.264 encoder listing (skips if none advertised) |
| `internal/mount` | 5 | WebDAV mount flow; WebDAV account-scoped mount; auto FUSE→WebDAV fallback and invalid mode validation; shutdown unmounts all; tagged real FUSE mount read/write/rename/unmount integration test |
| `internal/oauth` | 3 | PKCE verifier/challenge and authorization URL; loopback authorization flow + token refresh against fake server; invalid state rejection |
| `internal/ops` | 15 | Unified root + local list/stat/search; open/read range cache/leases; write handle edit/flush/promote/abort; flush and write-after-flush; truncate/create/create-conflict; conflict on flush; upload/put/mkdir/download/errors; delete/move lease checks; copy cross-account and move; pin/unpin/stats/too-large; thumbnail caching and disabled setting; staging recovery after reopen; scope resolution and mount path mapping; engine close flushes dirty handles |
| `internal/providers` | 21 | S3 spec/factory, SigV4 known vector and encoding, request signing including `Content-MD5`, CRUD (upload/mkdir/copy/move/delete/stat/list), list pagination, error mapping, resumable multipart full upload/resume/integrity failures/overwrite+zero-byte, remote checksum. WebDAV spec/validation, provider CRUD, namespace/href mapping, read-range 200 slicing and bearer token, error mapping, base-path escaping. Local provider: symlink-aware root containment (escaping symlinks rejected for stat/read/delete/upload, internal symlinks allowed, normal ops unaffected) |
| `internal/providers/cloud` | 28 | Dropbox, Google Drive, OneDrive fake-server core operations and `RemoteChecksum`; for each provider: chunked resumable uploads, checkpoint resume, expired session behavior, overwrite conflicts, zero-byte uploads, integrity mismatch handling; plus Google ambiguous-chunk recovery/update-existing/conflicts, Dropbox incorrect-offset recovery, OneDrive resume query/size mismatch |
| `internal/transfer` | 30 | Hashing helpers and Dropbox content hash; downloads: success with checksum, content-hash/size-only verification, resume after failure, transient retry, corrupted prefix restart, trailing-part truncation, ETag change restart, validation/conflicts, integrity mismatch quarantine preserving destination, checksum provider error pausing for resume, cancel download + pending ordering, in-flight guard; uploads: staged resumable success/checkpoint resume/integrity/preconditions/modified staging; fallback success/read-back mismatch/retry non-retryable/provider checksum mismatch/skip read-back; chunked: complete flow, wrong expected SHA, incomplete/abort, list survives restart, finish resumes provider checkpoint, unknown size |
| `internal/uninstall` | 7 | Plan modes (`everything`, `keep-settings`, `keep-data`); execute everything removes root; keep-settings preserves accounts/secrets; dirty staging blocks deletion unless forced; integration entries removed; dangerous data roots (filesystem root, home and its parents) refused; arbitrary integration locations (e.g. inside `~/.ssh`) refused |
| `internal/paths` | 1 | ChildEnv strips secret-looking variables (tokens, AWS keys, API keys) and redirects temp variables into the layout |
| `internal/vfs` | 3 | Unified root and local operations; search and path traversal validation; demo provider seeds workspace |

### Notable Go test techniques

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

## 3. Frontend unit tests (Vitest)

Runner: Vitest 3 (`frontend/vitest.config.ts`, `environment: 'node'`, no
jsdom). Suites live next to the code under test and run headless with
`npm test` (`vitest run`); `npm run test:watch` is the interactive variant.
At the time of writing there are 4 test files with 94 test cases and
300+ assertions:

| File | Tests | What is covered |
| --- | --- | --- |
| `frontend/src/lib/format.test.ts` | 34 | `formatBytes` (0/negative/NaN/Infinity, byte/KB/MB/GB/TB scaling, `.0` trimming, `precise` mode), `formatStorage`, `formatGBFromBytes`, `formatSpeed`, `formatEta`, `formatClock`/`parseClock` (including malformed input and round-trips), `relativeTime`, `formatDateTime`, `elapsedSince`, `dayGroup`, `pluralize`, `hashString`, `modKey`, `titleCase` |
| `frontend/src/api.test.ts` | 13 | Path helpers `fileKey`, `unifiedPath`, `parentPath`, `baseName`, `joinPath` at root and nested depths (including alias slash-stripping and trailing-slash joining), `ApiError` shape, and the no-window mock fallback of `selectApi()` |
| `frontend/src/lib/platform.test.ts` | 18 | `readUiPrefs`/`writeUiPrefs` against a stubbed `localStorage` (round-trip, corrupt/non-object values return `{}`, write failures are swallowed), `readQueryOverrides` parsing/validation, `hasWailsHost`, `showDevTools` `?dev=` override, `syncQueryParams` URL rewriting, `platformFromUserAgent`, skin label tables |
| `frontend/src/mock/mockApi.test.ts` | 29 | `MockSkyApi` behavior on a fresh instance per test: seeded accounts/providers/root+nested listings; create/rename/delete folders and files (including subtree rename, duplicate/invalid/missing rejections, locked-file and locked-folder refusals); metadata-only uploads (no `rawFile` needed) with name de-duplication, size clamping and completed verified transfer records; pin/unpin cache-stat accounting and too-large/folder rejections; favorite toggling; transfer list/summary consistency, elapsed-time progress, and `clearTransferHistory` removing only finished transfers; `updateSettings` clamping/defaults/persistence; mount suggestions (FUSE path vs WebDAV URL) and mount create/remove lifecycle; `addAccount` secret-field dropping; search and recent activity |

### Frontend test techniques and testability notes

- **No DOM needed.** The suites test pure helpers and the in-memory mock
  backend in the Node environment. `src/test/setup.ts` installs only a
  minimal in-memory `localStorage` (the mock and platform helpers read UI
  prefs from it inside try/catch, so a missing global would be survivable;
  the stub makes prefs tests deterministic and leak-free). Suites that need
  `window.location`/`navigator` stub them locally with `vi.stubGlobal` and
  unstub in `afterEach`.
- **Wails adapter is mocked, not imported.** `src/api.ts` imports
  `src/wails.ts`, which imports the generated Wails bindings and
  `@wailsio/runtime` — neither works without a desktop host. The suites that
  import `api.ts` therefore `vi.mock` the `./wails` module with a stub that
  throws if constructed. The real adapter's pure helpers are not unit-tested
  (they are unexported); its behavior is covered indirectly by the Go
  appservice/daemon suites and the production build.
- **Fresh mock state per test.** Tests construct `new MockSkyApi()` instead
  of using the `mockApi` singleton exported from `src/api.ts`/`mockApi.ts`,
  so seed state never leaks between tests.
- **Deterministic time.** The mock simulates latency with `setTimeout`
  (randomized, but bounded well under the advance window) and animates
  running transfers from `Date.now()`. Tests use `vi.useFakeTimers()` with a
  fixed system time, start each call, advance timers past its latency, then
  await the promise. Assertions on animated transfers check monotonic,
  in-range progress rather than exact byte counts.
- **No snapshot tests.** Assertions are explicit values/shapes so a behavior
  change fails with a readable diff instead of a snapshot-update ritual.
- Test files are included by `tsconfig.json` (`include: ["src"]`), so
  `npm run typecheck`/`npm run build` type-check them under the same strict
  settings (`noUnusedLocals` included). They are never imported by the app
  entry, so Vite does not bundle them into the production build.

## 4. CI jobs

`.github/workflows/ci.yml` runs on pushes to `main` and `dev-01`, pull
requests, and manual `workflow_dispatch`, with read-only repository
permissions (`contents: read`). Environment versions: Go `1.27.x`, Node `26`,
Wails `v3.1.0`.

| Job | Runner(s) | Steps | Coverage/limits |
| --- | --- | --- | --- |
| `linux` — Linux build and test | `ubuntu-24.04`, env `EXTRA_TAGS="skyfuse,fuse3"` | Checkout; setup Go with cache; setup Node with npm cache (`frontend/package-lock.json`); apt install `build-essential pkg-config libx11-dev libgtk-4-dev libwebkitgtk-6.0-dev libfuse3-dev fuse3 libayatana-appindicator3-dev`; install Wails CLI `v3.1.0`; `npm ci` in `frontend`; `npm test` (Vitest unit suite); `npm run build`; `go test -tags "skyfuse,fuse3" ./...`; `wails3 build`; `go build -tags "skyfuse,fuse3" -trimpath -o bin/skyfilesd ./cmd/skyfilesd` | Full Go suite with FUSE tags, frontend typecheck/build, Wails desktop build and tagged daemon build. apt does not install ffmpeg/ffprobe explicitly (media tests skip unless the runner image provides them). FUSE mount test skips if `/dev/fuse`/fusermount is unavailable on the runner. Runner is amd64 (not arm64). |
| `core` — Core tests matrix | `windows-latest`, `macos-latest` (`fail-fast: false`) | Checkout; setup Go; `go test ./internal/...`; build `skyfilesd` without tags (PowerShell for Windows, bash for macOS) | Shared engine/package tests on Windows/macOS and untagged daemon build. Does not run frontend typecheck/build, Wails desktop build, tagged FUSE tests, or WinFsp/macFUSE verification. FFmpeg absent in setup so media tests may skip depending on image. |

Related workflows (see [ci-builds.md](ci-builds.md) for the dev-build
artifacts): the **Dev Builds** workflow (`.github/workflows/dev-build.yml`)
builds unsigned ready-to-run artifacts on pushes to `dev-01`/`main` and
manual dispatch — it is a packaging workflow, not a test gate. The
tag-driven release workflow (`.github/workflows/release.yml`) is separate
from CI; see [RELEASING.md](RELEASING.md) for jobs, platforms, packaging,
signing, SBOM/update manifest and post-release verification. It has not yet
been executed on GitHub runners.

## 5. Gaps and manual verification matrix

Automated coverage is strong for engine logic, fake-server provider
protocols, pure frontend helpers and the mock backend, but the following
require manual or future CI testing:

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
| Frontend behavior | Vitest unit suites for `lib/format`, `api` path helpers, `lib/platform` prefs/URL helpers and the full `MockSkyApi` behavior (headless Node, no DOM); strict TypeScript check + Vite build; manual mock preview and Linux live build; screenshots | Component/DOM rendering tests, Wails-adapter tests against a fake binding, browser E2E, accessibility screen-reader/keyboard audit, contrast checks, real-OS design QA |
| CLI (`cmd/skyfilesd`) | No dedicated package tests; behavior exercised indirectly through daemon API tests, manual CLI checks and the documented CLI contract | Add command-level tests with an in-process/temp daemon (known gap; see [improvements.md](improvements.md)) |
| Large files, streaming and scale | Small fixtures with configurable test chunks; `files.download` 256 MiB cap untested at scale; chunked upload offsets tested with small chunks | Exercise >256 MiB downloads/uploads through CLI/UI, base64 limits, memory/CPU profiling, slow-disk fsync behavior, thousands of files/folders, long-running soak tests |
| Crash/power-loss durability | Journal resume/corruption tests simulate partial parts/journals and restart; atomic write helper tested indirectly | Power-loss/kill -9 during active chunk writes, staging save, cache index update; verify documented resume/quarantine behavior holds on real filesystems |
| Race detector | Not run on this host: TSan/`go test -race` could not be validated in this Linux/arm64 environment due to a TSan VMA limitation; no race job in CI yet | Add race-detector CI job on x86_64 Linux runners and targeted concurrency tests for cache/journal/activity/session locks |
| Security | Path validation, host/auth behavior, uninstall staging protection and integration removal covered in unit/daemon tests; mock drops secret config fields (unit-tested) | Add explicit security tests for all host/token cases, fuzz provider XML/JSON and URL validators, sandbox/ffmpeg hardening checks, dependency/vulnerability scanning |
| Release workflow | Workflow defined (tag/manual draft releases, signing conditional on credentials) but **not yet executed on GitHub runners** | First tagged run end-to-end (packaging, SBOM, update manifest, signature/notarization when secrets are present) |

## 6. Debugging failing tests

- **Reproduce narrowly first.** Run the single failing test with `-v` and
  `-count=1` (Go test caching can otherwise replay a stale pass/fail):
  `go test ./internal/transfer -run TestDownloadResumeAfterFailure -v -count=1`.
  For frontend suites: `npx vitest run src/mock/mockApi.test.ts -t "pattern"`.
- **Read the skip reasons.** With `-v`, media/FUSE/appservice tests print
  why they skipped (missing ffmpeg, no `/dev/fuse`, `-short` mode). A skip
  on this host usually means a missing optional tool, not broken code —
  check `ffmpeg`/`ffprobe` on `PATH` or set `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`.
- **Keep state isolated.** Go tests must use `t.TempDir()` data roots (via
  `SKYFILES_HOME`/`paths.New`), never the real user data root. Frontend mock
  tests construct a fresh `MockSkyApi` per test; do not share the singleton
  `api` across tests that mutate state.
- **Watch the clocks.** Go transfer tests inject fake clocks/sleep; frontend
  mock tests use fake timers (see section 3). If a test hangs, it is usually
  waiting on a simulated timer that was never advanced, or on wall-clock
  time the mock's elapsed-time transfer animation is consuming — advance
  fake time explicitly instead of adding real sleeps.
- **Use coverage to find the untested branch.** After a focused pass, run
  `go test ./internal/<pkg> -coverprofile=coverage.out` and
  `go tool cover -func=coverage.out` (or `-html`) to see exactly which lines
  your reproduction did not reach.
- **Distinguish environment failures.** A `-race` TSan VMA abort on
  Linux/arm64, a FUSE mount permission error, and a SmartScreen/Gatekeeper
  refusal on dev artifacts are environment limits documented above — record
  them as such instead of chasing them as regressions.
- **Frontend import failures** mentioning `window`, `@wailsio/runtime` or
  the generated bindings mean a suite lost its `vi.mock('../wails')` /
  `vi.mock('./wails')` stub (or is running outside `frontend/` without the
  Vitest config). Run tests from `frontend/` after `npm install`.

## 7. Test writing conventions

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
- Frontend tests: test pure helpers and mock-backend behavior directly;
  construct a fresh `MockSkyApi` per test; drive its timers with
  `vi.useFakeTimers()` and advance past latency instead of sleeping; mock
  `./wails` rather than importing the generated bindings; avoid snapshot
  tests. Keep them type-clean — `tsc --noEmit` covers `src/**/*.test.ts`.
- Frontend changes should at minimum pass `npm test`, `npm run typecheck`
  and `npm run build`; update screenshots/docs for user-visible UI changes.

## Appendix: per-file Go test counts

Counted with `grep -c '^func Test'` over `internal/**/*_test.go` (31 files,
180 functions; untagged run excludes the one `skyfuse`-tagged FUSE test):

| File | `Test*` functions |
| --- | --- |
| `internal/activity/activity_test.go` | 9 |
| `internal/appservice/appservice_test.go` | 2 |
| `internal/appservice/appservice_e2e_test.go` | 1 |
| `internal/cache/cache_test.go` | 11 |
| `internal/config/config_test.go` | 4 |
| `internal/daemon/daemon_test.go` | 4 |
| `internal/daemon/client_test.go` | 1 |
| `internal/debuglog/debuglog_test.go` | 14 |
| `internal/locks/locks_test.go` | 10 |
| `internal/media/media_test.go` | 4 |
| `internal/media/playback_test.go` | 7 |
| `internal/mount/mount_test.go` | 4 |
| `internal/mount/fuse_mount_test.go` (`skyfuse` tag) | 1 |
| `internal/oauth/oauth_test.go` | 3 |
| `internal/ops/ops_test.go` | 15 |
| `internal/providers/s3_test.go` | 6 |
| `internal/providers/s3_resumable_test.go` | 6 |
| `internal/providers/webdav_test.go` | 6 |
| `internal/providers/cloud/cloud_test.go` | 3 |
| `internal/providers/cloud/google_resumable_test.go` | 9 |
| `internal/providers/cloud/dropbox_resumable_test.go` | 8 |
| `internal/providers/cloud/onedrive_resumable_test.go` | 8 |
| `internal/transfer/download_test.go` | 12 |
| `internal/transfer/upload_test.go` | 10 |
| `internal/transfer/chunked_test.go` | 6 |
| `internal/transfer/hash_test.go` | 2 |
| `internal/transfer/transfer_test.go` (helpers/fakes only) | 0 |
| `internal/paths/paths_test.go` | 1 |
| `internal/providers/local_test.go` | 3 |
| `internal/uninstall/uninstall_test.go` | 7 |
| `internal/vfs/vfs_test.go` | 3 |
