# Changelog

All notable changes to SkyFiles are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions use
Semantic Versioning. Author/maintainer: fried0onion.

## [Unreleased]

### Security fixes

- Local provider symlink containment: every operation now resolves the
  longest existing path ancestor with `EvalSymlinks` and requires the result
  to stay inside the evaluated provider root, so a symlink inside a local/NAS
  folder can no longer be used to stat, read, write, or delete files outside
  that folder (previously only a lexical check was applied).
- Uninstall safety: the data root is validated before any removal
  (filesystem root, home directory and its parents, very shallow paths, and
  system directories are refused), and recorded OS-integration file
  removals are validated to integration-like locations outside sensitive
  directories such as `~/.ssh`.
- FUSE `rmdir` now enforces POSIX empty-directory-only semantics
  (`ENOTEMPTY` for non-empty directories) instead of recursively deleting.
- Child processes (ffmpeg, auto-spawned daemon) no longer inherit
  secret-looking environment variables; `ChildEnv` strips token/password/
  credential/API-key and non-allowlisted `SKYFILES_*` values.
- Windows/cross-device download publish and local-provider overwrite no
  longer delete the destination before renaming: the old file is moved
  aside and restored if the rename fails.
- Debug logs collapse the user's home directory to `~`.
- CLI: `accounts add --secret-env key=ENV` and
  `oauth --client-secret-env ENV` read secrets from the environment instead
  of argv; the WebDAV mount token is no longer printed in full by
  `skyfilesd` (masked, as in the app UI).
- CI supply chain: all Actions pinned to full commit SHAs, Go `task` CLI
  pinned by version, release workflow top-level permissions reduced to
  `contents: read` (write only on the publish job), `appimagetool` verified
  against pinned SHA-256 hashes, and bundled ffmpeg downloads verified
  against publisher checksums (johnvansickle `.md5`, BtbN
  `checksums.sha256`).
- CI green-up: the Linux CI job now generates TypeScript Wails bindings
  (`wails3 generate bindings -ts`) before the standalone frontend build;
  the local provider's search no longer leaks evaluated temp paths on
  macOS/Windows; media local-path validation canonicalizes symlinked data
  roots (`/var` -> `/private/var`); `skyfilesd serve` now exits the process
  on `daemon.shutdown` instead of lingering as a stopped daemon; thumbnail
  assertions in the daemon E2E test skip when ffmpeg is unavailable.
- Frontend: the MPV option is now labelled "MPV (not yet available)" instead
  of implying a bundled engine, and browser mock mode shows a clear
  "Demo mode" banner.

### Fixed

- Files actually open now, of every type: double-clicking any file opens
  the in-app viewer — video player, image lightbox, text/code reader with
  real content, inline PDF/audio rendering from bounded file bytes, or a
  generic preview with Download for everything else. The Open actions
  (context menu / inspector) open the same viewer instead of only showing
  an "opening" toast. Previously only video opened anything, other types
  merely selected themselves, and Open just recorded a recent entry.
- Inspector pane no longer vanishes on navigation: it was gated to the
  Files/Favorites views (and the toolbar toggle button likewise), so going
  to Recent, Mounts, or Settings hid it although its open state never
  changed. The pane and its toggle now follow only their own open state in
  every view. The activity bar now toggles the Transfers pane closed on a
  second click instead of only ever opening it.

- Duplicate window controls in real desktop builds: the frontend drew fake
  macOS traffic lights (and Windows/Linux caption buttons) on top of the
  native frame buttons (macOS HiddenInset titlebar / OS titlebar). Fake
  controls now render only in the browser mock preview; real builds show
  just the native buttons (macOS reserves an empty spacer so toolbar
  content clears the inset traffic lights), and the toolbar's reserved
  caption-button padding is dropped in real builds. macOS pane geometry is
  now uniform: sidebar, main, and inspector panes share the same 10px inset
  and panel radius on every corner, so their tops and bottoms line up
  (previously the sidebar was a flush square slab and the workspace was
  inset only on the right/bottom).

### Added

- Release packaging now ships native installers for normal builds: Linux `.deb`
  and AppImage include `skyfilesd` plus best-effort bundled ffmpeg/ffprobe,
  the Windows NSIS installer includes `skyfilesd.exe` and bundled
  `ffmpeg.exe`/`ffprobe.exe` (with app + daemon Authenticode signing), and the
  macOS universal DMG bundles `skyfilesd` and portable ffmpeg/ffprobe inside
  `SkyFiles.app` before signing/notarization. Portable `-debug` archives remain
  diagnostic tools and are not installers; normal desktop zip/tarball variants
  were removed from releases (optional headless daemon archives remain).
- Debug logging size budget: `logs/debug.log` now rotates at 4 MiB (one backup,
  ~8 MiB total), lines are capped at 4 KiB, and the auto-spawned `daemon.log`
  rotates at 1 MiB with one backup while the child silences its stderr mirror,
  keeping the logs directory near a 10 MiB budget even in verbose `skydebug`
  builds.

- Frontend unit test suite (Vitest 3, headless Node, no jsdom): `vitest`
  devDependency, `frontend/vitest.config.ts`, `npm test` / `npm run
  test:watch` scripts, and a minimal `localStorage` stub in
  `frontend/src/test/setup.ts`. Four suites (94 test cases, 300+ assertions)
  cover `src/lib/format.ts` helpers (bytes/speed/ETA/clock and relative-date
  edge cases), the `src/api.ts` path helpers and `ApiError`, the
  `src/lib/platform.ts` prefs/URL helpers, and `MockSkyApi` behavior
  (seeded accounts and listings, folder/rename/delete, metadata uploads,
  pin/favorite, transfer list/summary/history clearing, settings clamping,
  mount suggestions, account secret handling, search/recent) using a fresh
  mock instance per test and fake timers for its simulated latency and
  elapsed-time transfer animation. The Wails adapter module is mocked in
  Vitest so no desktop host or generated bindings are needed, and the tests
  are type-checked by `npm run typecheck` without being bundled by Vite.
- Opt-in debug logging and debug builds: new `internal/debuglog` package
  (enabled by `SKYFILES_DEBUG=1`, or by default in `skydebug`-tagged builds)
  writing redacted, rotating `logs/debug.log` plus stderr, instrumented
  across the daemon, transfers, ops/handles, locks, config, cache, media,
  mounts, providers (including a sanitized HTTP debug transport), app
  service, and OAuth; matching frontend console logging (`?debug=1`) in the
  Wails adapter. See `docs/debugging.md`.

### Documentation

- Rewrote `docs/testing.md` as the canonical test inventory: exact Go test
  counts per package and per file (170 `Test*` functions across 16 packages,
  including the `skyfuse`-tagged FUSE test and `internal/debuglog`), how to
  run Go tests (`-count=1`, tagged FUSE run, `-race` ThreadSanitizer VMA
  caveat on Linux/arm64), frontend unit-test commands, coverage commands
  (`go test -coverprofile=coverage.out` + `go tool cover`), CI job roles
  (including the Dev Builds packaging workflow in `docs/ci-builds.md`),
  debugging-failing-tests guidance, test-writing conventions, and the
  remaining gaps (no live OAuth, Windows/macOS runtime, GPU encoders, or
  component/browser E2E coverage; release workflow not yet run on GitHub
  runners; CLI has no dedicated package tests).
- Added a Frontend tests section to `frontend/README.md` with the test
  commands and a summary of the Vitest suites.

## [0.1.0] - 2026-12-18

Initial public-preview implementation of SkyFiles: a Wails v3.1.0 desktop app
(Go + React/TypeScript) with a background daemon/CLI (`skyfilesd`), unified
on-demand files, resumable verified transfers, local-only media previews and
in-app playback, cross-surface leases, native/fallback mounts, three platform
skins, and direct GitHub Releases packaging.

### Added

#### Core engine and daemon

- Single Go engine (`internal/ops`) shared by the desktop shell, CLI, mounts
  and media endpoints; loopback-only daemon HTTP API with per-run bearer token
  in `runtime/daemon.json` (mode `0600`), host validation, discovery and
  auto-start, and graceful shutdown removing the runtime file only for the
  owning process/token.
- Single OS data root per OS (Windows `%LOCALAPPDATA%\SkyFiles`, macOS
  `~/Library/Application Support/SkyFiles`, Linux
  `${XDG_DATA_HOME:-~/.local/share}/skyfiles`) with `0700` subdirectories for
  config, secrets, state, cache/content/thumbs/media, staging, runtime, logs,
  temp and updates; atomic file writes and child-process temp environment
  redirection into the data root.
- Configuration store (`internal/config`) with accounts, alias
  sanitization/uniqueness, favorites, recent entries, OS integration manifest
  model, settings validation, and an AES-256-GCM credential vault using a
  random nonce, account-ID AAD, and a local `0600` vault key.
- Unified virtual filesystem (`/<alias>/...`), root listing, lazy provider
  instances, metadata decoration, path normalization/validation, and bounded
  search fallback for providers without native search.
- Cross-surface mandatory lease manager (`internal/locks`): shared read leases,
  serialized writes, subtree mutation/rename checks, TTL expiry, same-session
  saves, lease-holder `LockedError` details, and enforcement across engine,
  WebDAV and FUSE operations.
- Cache manager (`internal/cache`): 4 MiB streaming blocks, hot/pinned/stream
  classes with segmented LRU/2Q eviction, separate 720p thumbnail sub-budget
  with segmented eviction, configurable content/thumbnail/min-free-space/hot
  retention limits, staging with crash recovery metadata, pin/unpin, clear
  actions preserving pinned entries and dirty staging, and cache statistics.
- Activity tracker (`internal/activity`): active progress tracking, rolling
  6-second speed window, persistent `state/transfers/history.json` capped at
  500 records, interrupted-transfer conversion on load, summary aggregation
  and clear-history.

#### Providers

- Provider contract with optional `ChecksumProvider`, `ResumableUploader` and
  `ThumbnailProvider` capabilities plus transfer option/result contracts.
- Local/NAS and Demo providers (demo seeds sample workspace under the data
  root).
- WebDAV/Nextcloud provider: PROPFIND/GET/PUT/MKCOL/MOVE/COPY/DELETE, ranged
  reads with 200-slice fallback, Basic auth (plus internal Bearer token
  support not yet exposed in account fields), base-path escaping and error
  mapping.
- S3-compatible provider: AWS S3 and custom endpoints (R2, MinIO, B2, Wasabi),
  SigV4 request signing, path-style/virtual-hosted addressing, pagination,
  batch delete, optional prefix, ranged reads and multipart resumable uploads.
- OAuth cloud providers with PKCE loopback sign-in and refresh-token flow:
  Google Drive (Drive v3, provider thumbnails, resumable uploads with MD5
  verification; Google Docs/Sheets/Slides read-only entries), Dropbox (upload
  sessions, `correct_offset`/session-expiry recovery, content_hash
  verification), and Microsoft OneDrive (Graph `/me/drive`, upload sessions,
  SHA-1 verification, provider thumbnails).
- Resumable upload checkpoint journals for S3, Google Drive, Dropbox and
  OneDrive; verification metadata parsing (content hash, SHA-256/SHA-1
  headers, multipart ETag trees, single-part ETags/MD5).

#### Resumable, integrity-first transfers

- `transfer.Manager` resumable range downloads: 8 MiB sequential chunks,
  journals and parts under the data root, prefix SHA-256 validation and
  trailing-byte truncation on resume, ETag/size version checks, 4-attempt
  retry with 200 ms exponential backoff, full SHA-256/MD5/SHA-1 hashing,
  provider checksum comparisons (MD5/SHA-1/SHA-256/content hash/size),
  quarantine on integrity mismatch preserving existing destination, atomic
  publish (including cross-device hidden-file copy and Windows replace
  fallback), and zero-byte file support.
- `transfer.UploadStaged` pipeline: native provider multipart/resumable uploads
  with opaque checkpoints persisted after durable steps, plus whole-file
  retry with remote size check, read-back SHA-256 verification and provider
  checksum comparison for fallback providers (local, demo, WebDAV).
- Chunked client upload sessions: `uploads.create/append/finish/abort/list`
  with exact-offset enforcement, optional chunk/full SHA-256 verification,
  crash-resumable staging journals under `staging/uploads/`, lease/ETag
  wiring and activity integration; `uploads.uploadLocal` and CLI `put` use
  the session pipeline (stdin buffered inside `<data root>/tmp`).
- Daemon `transfers.download`, CLI `get` using the resumable verified transfer
  path for file destinations, and `transfers.list/summary/clearHistory` with
  CLI `transfers [list|summary|clear-history]`.
- Frontend real adapter chunked upload sessions with resume of matching
  pending sessions and local SHA-256 chunk hashing.

#### Media, thumbnails and in-app playback

- Local-only 720p thumbnail tier generated via restricted ffmpeg invocations
  (fixed args, no shell, temp dirs under data root, bounded fetch sizes,
  concurrency semaphore, timeout), provider thumbnail normalization into the
  local tier, and no upload of generated artifacts.
- ffprobe playback probing (`ProbeURL`/`ProbeFile`), container/codec
  simplification and compatibility evaluation (MP4/MOV/M4V + H.264 with
  AAC/MP3/Opus/Vorbis; WebM VP8/VP9 caveat; MKV/other containers and
  unsupported codecs require transcode).
- Daemon `/media/<token>` range-capable proxy with memory-only per-session
  tokens (3 minute idle TTL, 4 hour max life, janitor, no-store/no-referrer
  headers) streaming through cache/leases; `media.url` and `media.info`
  (including engine setting, playback metadata and H.264 encoder discovery).
- Daemon `/transcode/<token>` in-app ffmpeg fallback streaming fragmented MP4
  (H.264 + AAC stereo) with `start`, `quality` (480/720/1080/original) and
  `hw` (auto/none/videotoolbox/nvenc/qsv/amf/vaapi) options, input URL
  validation (loopback HTTP(S) only, local paths inside data root only),
  bounded stderr and temp cleanup.
- Frontend `VideoPlayer` modal: Auto/WebView direct playback, automatic
  in-app local transcode fallback on decode error, transcode seeking by
  reloading with `?start=<seconds>`, play/pause, timeline, volume/mute,
  fullscreen, engine/fallback/codec chips, error actions (Try local
  transcode/Retry), and simulated demo playback in the mock dataset.
- `Video playback` settings section with Auto/Bundled MPV/Local transcode
  selector; MPV documented as not yet bundled/integrated (setting currently
  degrades to in-app direct/transcode with a conditional note).

#### Frontend UI and design

- React 18 + TypeScript + Vite UI with three visual skins (macOS Liquid Glass,
  Windows Fluent/Mica, Linux Fluent CSS over a sky-aurora backdrop), light and
  dark themes, reduced-motion support, solid transparency-off fallback,
  bundled Inter variable font and brand mark.
- Component set: Sidebar, Toolbar, FilesView, FileItems, Thumbnail, Inspector
  (Details/Activity/Transfers tabs), TransfersPanel, ActivityBar, VideoPlayer,
  MountsPage, MountDialog, RecentView, SettingsPage, AddCloudModal (two-step
  wizard from provider specs, hidden refresh-token field, BYO OAuth client
  note), CommandPalette, ContextMenu, Dialogs (new folder, rename, delete,
  uninstall, lightbox), Toasts, EmptyState, Modal, Logo, ProviderGlyph.
- ActivityBar bottom bar with active counts, two live progress lines, upload
  and download bandwidth, idle/verified states, failure warning badge and
  disclosure for the Transfers inspector tab; TransfersPanel active/history
  sections, filters, progress, ETA, protocol/status chips, verification label
  and short SHA-256, expandable details, click-through to file, and Clear
  history; frontend polls `transfers.list`/`transfers.summary` once per second.
- File states and lease UX: mount/offline/editing badges, lock banners and
  alerts, folder lock banner pausing uploads/new folders, lock-aware dialogs
  and selection bar, recovery-aware uninstall dialog copy.
- Command palette (Cmd/Ctrl+K) quick actions/clouds/favorites/file search,
  Cmd/Ctrl+F search focus, Escape handling, modal focus trap/restore,
  ARIA roles/labels, drag-and-drop upload overlay and upload strip.
- Standalone browser mock backend with seeded demo data, procedural SVG
  previews, simulated transfers and demo playback; dev Preview panel and URL
  query overrides for platform/theme/transparency and deep links.
- Real Wails adapter with snapshot caching, error-code mapping, thumbnail and
  video metadata enrichment (`media.info`), chunked upload sessions,
  transfer listing/summary/clear, mounts, settings, uninstall execution.

#### Mounts

- In-process mount manager with FUSE backend via cgofuse behind the `skyfuse`
  build tag (Linux FUSE3, Windows WinFsp, macOS macFUSE/FUSE-T), per-mount
  lease session mapping, derived mountpoints under `Settings.MountBase`,
  empty-directory cleanup on unmount and dead-mount reconciliation.
- Vendored patched cgofuse v1.6.0 (`third_party/cgofuse`) with documented
  Linux soname fallback loader.
- Loopback WebDAV fallback server (`127.0.0.1:0`) with constant-time Basic
  auth (`skyfiles` user + random per-mount token), engine-backed filesystem
  mapping, graceful shutdown with 2-second force-close fallback, and `auto`
  mode FUSE-then-WebDAV fallback; non-`skyfuse` builds compile a clear FUSE
  stub error.

#### Desktop shell, CLI, uninstall and release tooling

- Wails v3 desktop shell (`main.go`) with embedded frontend assets, 1360x880
  window (min 1000x680), Liquid Glass/Mica/Linux window options, hide-on-close
  window hook, tray menu (Open, status, Quit), shutdown hook stopping the
  daemon, and AppService bridge (`Call` envelope, platform info, app
  info/quit/restartDaemon/diagnostics, uninstall plan/execute).
- Headless CLI commands: `serve`, `start`, `stop`, `status`,
  `accounts [providers|list|add|remove]`, `oauth`, `ls`, `stat`, `search`,
  `cat`, `get`, `put`, `mkdir`, `rm`, `mv`, `cp`, `thumb`, `mount`,
  `mount-all`, `mounts`, `unmount`, `transfers list|summary|clear-history`,
  `uninstall`, `help`, `version`.
- Uninstaller modes `everything`, `keep-settings`, `keep-data` in CLI and
  Settings Danger zone; dirty-staging protection requiring `--force`;
  daemon stop/unmount before cleanup; OS-integration manifest replay
  (Windows HKCU registry helper and file-based kinds), never removing remote
  data or shared drivers.
- Build/packaging setup: Wails v3 config, platform Taskfiles, brand icon
  generator script, Linux `.deb`/AppImage/rpm/aur tasks, Windows NSIS/zip,
  macOS universal DMG/zip.
- CI workflow: Ubuntu 24.04 full job (Go 1.27.x, Node 26, Wails v3.1.0,
  GTK4/WebKitGTK 6.0/FUSE3 deps, frontend build, `go test -tags
  "skyfuse,fuse3" ./...`, `wails3 build`, tagged `skyfilesd` build) plus
  Windows/macOS core Go tests and untagged `skyfilesd` builds.
- Release workflow: tag/manual-dispatch draft GitHub Releases for Linux
  amd64/arm64 packages + headless, Windows NSIS/zip + headless, macOS
  universal DMG/zip + headless, `SHA256SUMS`, SPDX SBOM via Syft,
  `latest.json` update manifest with optional signature, conditional
  macOS signing/notarization and Windows Authenticode signing.
- Documentation set under `docs/`: architecture, features, design,
  screenshots gallery, transfers, media playback, daemon API, security,
  development, testing, roadmap, improvements, changelog, uninstall and
  releasing guides, with `docs/ARCHITECTURE.md` retained as a pointer.

### Changed

- Consolidated all architecture documentation under `docs/` with the new
  canonical lowercase `docs/architecture.md` and compatibility pointer
  `docs/ARCHITECTURE.md`.
- Download verification policy compares every checksum field exposed by a
  provider and records the matched verification labels; uploads require
  provider-resumable verification or fallback read-back verification by
  default.
- Settings validation rejects invalid cache/thumbnail/hot-retention/free-space
  and engine/theme values and reloads engine limits after save.
- Media endpoints issue memory-only per-session tokens instead of exposing the
  daemon bearer token to media elements; all media HTTP responses send
  no-store/no-referrer/nosniff headers.

### Fixed

- **Linux FUSE with `libfuse3.so.4`:** Debian 13 (arm64) ships libfuse3 3.x
  with soname `libfuse3.so.4`, while cgofuse hard-coded
  `libfuse3.so.3`, causing mount failures. The vendored patched cgofuse loader
  now tries `libfuse3.so.3`, then `libfuse3.so.4`, then `libfuse3.so`; Linux
  FUSE mount/read/write/rename/unmount verified on Debian 13 arm64.
- **WebDAV unmount force close:** unmounting a WebDAV mount could hang while
  keep-alive or streaming clients held graceful shutdown open. Shutdown now
  waits up to 2 seconds and then force-closes active connections so unmount
  completes.
- **Zero-byte download:** downloads of empty remote files now complete
  correctly, publishing an empty verified destination and reporting verified
  size 0, including range/stream endpoint handling.
- **Frontend BlobPart TypeScript type:** fixed the download path in the real
  adapter where a `Uint8Array` slice was passed to `new Blob`, by copying the
  decoded bytes into an explicit `ArrayBuffer` before constructing the Blob,
  keeping `tsc --noEmit`/`vite build` clean under strict TypeScript.
- Various transfer/lease edge cases covered by tests: stale journal
  invalidation, prefix corruption restart, trailing-part truncation, ETag
  change restart, in-flight duplicate guard, remote checksum provider errors,
  sparse/moved chunked session paths, and interrupted activity conversion.

### Documentation and CI

- Updated `docs/UNINSTALL.md` cleanup modes and dirty-staging behavior,
  `docs/RELEASING.md` tag/versioning/workflow details, and CI/release build
  tag documentation (`skyfuse,fuse3` Linux, `skyfuse` Windows,
  `private_mac_apis` macOS).
- Added a complete cross-linked documentation set and screenshot gallery;
  verified relative links across `docs/**/*.md`.

### Verification status for 0.1.0

**Tested in this repository / environment (Linux, Debian 13 arm64):**

- `go test ./...` and tagged `go test -tags "skyfuse,fuse3" ./...` suites
  (158 test functions including the tagged FUSE mount test, across engine,
  providers fake servers, resumable download/upload fault injection, chunked
  sessions, activity, cache, locks, config, oauth loopback fake flow,
  uninstall, WebDAV/FUSE mounts, daemon E2E, media probe/transcode and
  appservice) where external tools are available.
- Linux FUSE3 mount integration test (using patched cgofuse loader with
  `libfuse3.so.4`), WebDAV fallback mount tests, daemon E2E with WebDAV mount,
  daemon media info/direct range/transcode fragmented-MP4 test, and frontend
  `tsc --noEmit` + Vite production build on Linux.
- Wails desktop build running on Linux against the real daemon (captured in
  `docs/screenshots/ui-linux-live.png` and
  `docs/screenshots/ui-linux-live-transfers.png`).

**Platform-unverified or not yet validated in this environment:**

- Windows WinFsp and macOS macFUSE/FUSE-T builds/runtime; Windows/macOS Wails
  desktop builds and native window materials (Liquid Glass fallback on real
  macOS, Mica/Fluent on Windows) have not been run here.
- Google Drive, Dropbox and OneDrive against live provider accounts with real
  OAuth clients (they are tested against local fake servers); Google
  Docs/Sheets/Slides remain read-only entries without download/edit.
- Hardware transcode encoder paths (VideoToolbox, NVENC, QSV, AMF, VAAPI) are
  validated only as ffmpeg argument construction and encoder-list parsing; no
  GPU hardware is available here, and `hw=auto` currently selects software
  encoding.
- ffmpeg/ffprobe and MPV are not bundled in release artifacts yet; development
  builds require ffmpeg/ffprobe on `PATH`/override. MPV native host integration
  is planned, not shipped.
- The GitHub release workflow has not yet been executed on GitHub runners;
  signing/notarization steps are conditional on maintainer credentials and
  unverified in CI. No auto-updater is implemented.
- Race-detector (`go test -race`/TSan) runs could not be validated in this
  Linux/arm64 environment due to a TSan VMA limitation; concurrency coverage
  relies on stress tests and mutex discipline.
