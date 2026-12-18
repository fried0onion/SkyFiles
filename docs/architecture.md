# SkyFiles Architecture

SkyFiles is **one product** across macOS, Windows and Linux: a shared Go engine
served by a background daemon (`skyfilesd`), a Wails v3 desktop shell hosting a
React + TypeScript UI, a command-line client on the same daemon API, and native
mount backends backed by the same filesystem, lease manager and cache. Surfaces
are thin; behavior lives in the engine.

This document is the canonical architecture description. Feature details live
in [features.md](features.md), transfer internals in [transfers.md](transfers.md),
in-app playback in [media-playback.md](media-playback.md), the daemon method
reference in [daemon-api.md](daemon-api.md), and security in
[security.md](security.md).

## 1. System overview

```text
+-----------------------------------------------------------------------+
| Wails v3 desktop shell (main.go + embedded frontend/dist)             |
|   React 18 + TypeScript UI, one layout, three skins                   |
|   tray, hide-on-close window lifecycle                                |
|   AppService.Call(method, argsJSON) JSON envelope bridge              |
+-------------------------------+---------------------------------------+
                                | loopback HTTP + per-run bearer token
                                | (and scoped media-proxy tokens)
+-------------------------------v---------------------------------------+
| skyfilesd daemon (headless; also the CLI client entry point)          |
|   HTTP API: /api/v1/call, /media/<token>, /transcode/<token>, /health |
|   runtime discovery in runtime/daemon.json                            |
|   +-----------+ +--------+ +-------+ +---------+ +------------------+ |
|   | ops.Engine| | locks  | | cache | | media   | | transfer manager | |
|   | handles   | | leases | | tiers | | ffmpeg  | | journals/checksum| |
|   | VFS ops   | | TTL    | | 4MiB  | | ffprobe | | chunked uploads  | |
|   +-----+-----+ +--------+ +-------+ +---------+ +------------------+ |
|         | Provider contract + optional capabilities                    |
|   +-----v------+ +------+ +---------+ +-------------+ +-------------+ |
|   | local /    | | demo | | WebDAV  | | S3-compat   | | Google      | |
|   | NAS folder | |      | | /Nextcl.| | (SigV4)     | | Drive,      | |
|   |            | |      | |         | |             | | Dropbox,    | |
|   |            | |      | |         | |             | | OneDrive    | |
|   +------------+ +------+ +---------+ +-------------+ +-------------+ |
|   Mount manager: FUSE (skyfuse; Linux fuse3, Windows WinFsp, macOS    |
|   macFUSE/FUSE-T) and loopback WebDAV fallback on every platform      |
+-------------------------------+---------------------------------------+
                                |
                     one data root per OS
  config/ · secrets/ · state/ · cache/{content,thumbs,media}/ · staging/ ·
  runtime/ · logs/ · tmp/ · updates/ · demo/
```

## 2. Process model and daemon lifecycle

- **One daemon per user session.** `skyfilesd serve` listens on
  `127.0.0.1:0` (loopback only) and writes `model.DaemonInfo` (URL, random
  per-run bearer token, PID, start time, version) to `runtime/daemon.json` with
  mode `0600` inside a `0700` runtime directory.
- **Discovery and auto-start.** `daemon.Discover` reads `runtime/daemon.json`
  and verifies liveness with `GET /health`. `daemon.EnsureRunning` starts a
  detached `skyfilesd serve` child when no healthy daemon is found, redirects
  the child's temp environment into the data root, logs output to
  `logs/daemon.log`, and waits up to 15 seconds for discovery. The binary is
  located via `SKYFILES_DAEMON_BIN`, next to the current executable, or `PATH`.
  Stale discovery files are removed before a fresh start.
- **Desktop shell.** `main.go` creates the Wails v3 application and window
  (default 1360 x 880, minimum 1000 x 680), registers the tray menu and binds
  `internal/appservice.Service`. `Service.Call` lazily ensures the daemon is
  running (health-checking an existing client and restarting it if dead).
- **Tray and close behavior.** Closing the main window cancels the close event
  and hides the window. The tray menu opens/focuses the window, shows a status
  item, and provides **Quit SkyFiles**. Quitting marks the shell as quitting and
  triggers `OnShutdown`, which asks the daemon to stop (12 second timeout).
- **Engine shutdown.** `Server.Stop` shuts down the mount manager (unmounting
  FUSE/WinFsp drives and stopping WebDAV servers), shuts down the HTTP server,
  closes the engine (flushing dirty handles, releasing leases, closing the VFS
  and cache), and removes `runtime/daemon.json` only if it still describes this
  process/token.
- **CLI.** `cmd/skyfilesd` commands connect through `daemon.EnsureRunning` too,
  so a CLI command starts the daemon when needed. `skyfilesd serve` refuses to
  start when a daemon is already discoverable.

## 3. Source packages

| Package | Responsibility |
| --- | --- |
| `internal/model` | Plain shared wire types (`Account`, `ProviderSpec`, `FieldSpec`, `RemoteFile`, `Quota`, `MountRecord`, `LeaseInfo`, `CacheStats`, `RecentEntry`, `OSIntegrationEntry`, `DaemonInfo`, `StagingInfo`, `RecoveryFile`, `TransferRecord`, `TransferSummary`, `PlaybackInfo`, `PlatformInfo`), path helpers, kind classification and sentinel errors including `ErrIntegrity` |
| `internal/paths` | OS data-root resolution, standard subdirectories, private permissions, atomic writes, child-process temp environment redirection |
| `internal/config` | Settings, accounts, favorites, recents, AES-256-GCM credential vault with local `0600` key, OS integration manifest |
| `internal/providers` | Provider contract (`Provider`, optional `ChecksumProvider`, `ResumableUploader`, `ThumbnailProvider`, transfer option/result contracts), registry/specs/factories; local, demo, WebDAV and S3-compatible implementations |
| `internal/providers/cloud` | Google Drive, Dropbox and OneDrive implementations using OAuth refresh tokens, native resumable uploads and provider checksum verification |
| `internal/vfs` | Unified `/<alias>/...` virtual filesystem, account resolution, metadata decoration, bounded search fallback |
| `internal/locks` | Cross-surface mandatory lease manager with TTL expiry, subtree mutation and rename checks |
| `internal/cache` | 4 MiB range-chunk content cache, hot/pinned/stream classes, segmented LRU/2Q eviction, single 720p thumbnail tier, staging area, budgets |
| `internal/media` | Restricted ffmpeg thumbnail generation and probing; `playback.go` adds ffprobe `ProbeURL`/`ProbeFile`, compatibility evaluation, transcode argument builder, in-app fragmented MP4 transcode streaming and hardware encoder discovery |
| `internal/ops` | `Engine` combining VFS, locks, cache, media, activity tracker and transfer manager: handles, flush/upload, pin, thumbnails, scopes, download-to-file, upload sessions, activity wiring |
| `internal/transfer` | Resumable range download with journals/prefix SHA-256/retry/atomic publish; `UploadStaged` with provider checkpoints or verified fallback; chunked client upload sessions; Dropbox content hash and hashing helpers |
| `internal/activity` | Active progress tracking, rolling bandwidth speed, persistent transfer history under `state/transfers/history.json` |
| `internal/mount` | In-process mount manager, cgofuse FUSE backend behind `skyfuse` (Linux `fuse3`), loopback WebDAV fallback with Basic auth and per-mount token |
| `internal/daemon` | Loopback HTTP server and client, per-run token auth, runtime discovery, browser OAuth flow polling, media proxy `/media` and `/transcode` endpoints |
| `internal/appservice` | Wails-bound `Service.Call` envelope bridge, platform info, app lifecycle methods, uninstall plan/execute |
| `internal/oauth` | OAuth 2.0 authorization-code + PKCE loopback flow and token refresh |
| `internal/uninstall` | Cleanup plan/execute modes, dirty-staging protection, OS-integration replay |
| `cmd/skyfilesd` | Headless daemon modes and CLI client commands |
| `frontend/` | React + TypeScript UI, three platform skins, mock demo backend, real Wails adapter |
| `third_party/cgofuse/` | Patched cgofuse v1.6.0 with Linux `libfuse3.so.3`/`.so.4`/`.so` soname fallback |

## 4. Unified virtual filesystem

- Layout is **`/<alias>/...`**. The virtual root `/` lists configured accounts
  as virtual folders sorted case-insensitively by alias; the root is read-only
  for mutations.
- Account aliases are sanitized (forbidden filesystem characters and control
  characters removed, trimmed, max 64 runes) and made unique case-insensitively
  with numeric suffixes (`Cloud 2`, ...).
- `model.NormalizePath` converts backslashes to slashes, makes paths absolute,
  removes `.` and resolves `..` without escaping above `/`. `model.HasDotDot`
  checks raw segments; provider writes reject `..` segments and child names
  containing `/`, `\` or NUL via `model.ValidateName`.
- Provider instances are lazily created per account from config plus decrypted
  credentials and cached in the VFS. `Reload`/account changes drop cached
  instances so credentials or config changes take effect.
- Listings return metadata only; no file bodies are downloaded. `RemoteFile`
  records are decorated with account ID, account name, provider ID, unified
  path and a kind (`folder`, `image`, `video`, `audio`, `archive`, `pdf`,
  `code`, `text`, `file`).
- Search prefers a provider's native `Search`. When a provider returns
  `ErrNotSupported`, the VFS performs a bounded breadth-first walk of up to
  2500 visited entries, depth 6 and the requested limit (default 200, also
  the CLI's limit).
- Local provider skips symlinks on listing and rejects paths escaping its
  root. Demo provider seeds a sample workspace under `<data root>/demo` on
  first use.

## 5. Provider contract and capabilities

Every backend implements `providers.Provider`:

| Method | Purpose |
| --- | --- |
| `Test(ctx)` | Verify connectivity and credentials; return a short account label |
| `List(ctx, path)` | Direct children of a path, non-recursive |
| `Stat(ctx, path)` | Metadata; root `/` always exists |
| `ReadRange(ctx, path, offset, length)` | Bounded ranged read, never over-reads, short only at EOF |
| `Upload(ctx, path, r, size, overwrite)` | Whole-file create/overwrite |
| `Mkdir(ctx, path)` | Create directory |
| `Delete(ctx, path)` | Delete file or directory recursively |
| `Move(ctx, src, dst)` / `Copy(ctx, src, dst)` | Move/copy within the account |
| `Quota(ctx)` | Used/total storage where known |
| `Search(ctx, path, query, limit)` | Native search or `ErrNotSupported` |
| `Close()` | Release resources |

Optional capability interfaces:

| Interface | Methods | Used by |
| --- | --- | --- |
| `ChecksumProvider` | `RemoteChecksum(ctx, path) (RemoteChecksum, error)` | S3, Google Drive, Dropbox, OneDrive; downloads compare exposed MD5/SHA-1/SHA-256/content hash |
| `ResumableUploader` | `ResumableUpload(ctx, src io.ReaderAt, opts) (*ResumableUploadResult, error)` | S3 multipart, Google Drive resumable, Dropbox upload sessions, OneDrive upload sessions |
| `ThumbnailProvider` | `Thumbnail(ctx, path) ([]byte, string, error)` | Google Drive (`thumbnailLink`), OneDrive thumbnail endpoint |

The transfer contracts require providers to report integrity honestly: compare
every checksum the provider exposes, return `ErrIntegrity` on mismatch, never
report `Verified: true` without comparison, preserve a remote upload session
when `OnCheckpoint` returns an error, and only swap an existing destination at
the final commit where the API supports it. Full details are in
[transfers.md](transfers.md) and [features.md](features.md).

## 6. Cross-surface leases

Leases are owned by the daemon's `locks.Manager` (in memory, default TTL 15
minutes). A lease records account, unified path, mode (`read` or `write`),
surface, session ID, owner, version token, acquisition time and expiry time.
The UI, FUSE/WebDAV mounts, CLI/daemon callers, transfer operations and media
streams all pass through this manager.

Rules:

1. **Read leases block foreign writes and mutations.** A `read` lease on a
   file blocks write/overwrite/save, delete, rename/move and destination
   overwrite from any other session/surface.
2. **Write leases allow foreign reads.** Other sessions may hold concurrent
   `read` leases, while foreign writers are serialized (a second write fails
   with `LockedError`).
3. **Mutations check the subtree.** Delete and directory replacement check
   the target and descendants; rename/move checks source, destination and
   descendants on both sides. Conflicts return `ErrLocked`/`LockedError` with
   holder details (`path`, `holder`, `mode`, `surface`) so callers can present
   actionable messages.
4. **Same-session operations are allowed.** A session's own leases do not
   block its own mutations or re-acquire. Handles hold their lease until
   closed/flushed; reads renew the lease on use.
5. **Dirty staging is never evicted.** Staging files under `staging/` are
   protected from cache pressure, clear-cache actions and default uninstall;
   they persist across restarts and are surfaced as recovery entries until
   saved, discarded explicitly, or exported.
6. **Expiry.** Expired leases are pruned lazily on lease operations/list. Live
   handles renew leases. Leases are local to the daemon process and are not
   persisted across restarts; after a restart, remote edits are caught by
   version/ETag conflict checks on flush where the provider supports ETags.
7. **Staging edits are conflict-checked.** Write handles hydrate a staging copy,
   and `Flush`/`Close` compares the current remote version/ETag with the
   version recorded when the handle opened; a mismatch returns
   `ErrConflict` and keeps staging dirty for recovery.

## 7. Cache, staging and budgets

Everything is under the data root: content entries and chunks in
`cache/content/`, thumbnails in `cache/thumbs/`, cache index at
`state/cache-index.json`, staging at `staging/<id>.part` with
`staging/<id>.json` metadata, and transfer journals under
`state/transfers/`.

Settings defaults (`internal/config`):

| Setting | Default | Meaning |
| --- | --- | --- |
| `cacheLimitBytes` | 10 GiB | Content cache budget |
| `thumbnailLimitBytes` | 1 GiB | Dedicated thumbnail sub-budget |
| `hotRetentionDays` | 14 | Days idle hot content stays protected |
| `minFreeBytes` | 2 GiB | Free-space floor on the data volume |
| `thumbnailsEnabled` | true | Local 720p preview generation |

Classes and eviction:

- **Stream**: partial ranged blocks; probationary entries (fewer than two
  accesses) are evicted first, then more frequently accessed stream entries.
- **Hot**: recently accessed/promoted full blobs within the retention window
  (segmented 2Q/LRU behavior protects fresh hot entries); expired hot content
  is evicted before fresh hot content, and newest fresh hot is protected from
  bleeding-edge eviction.
- **Pinned**: explicitly pinned offline full blobs; never auto-evicted, removed
  only by explicit unpin/delete.
- **Thumbnails**: one 720p WebP/JPEG preview per file version accounted against
  the separate thumbnail budget, with segmented 2Q/LRU eviction (probationary
  entries with one access evicted before reused entries). Thumbnails are never
  uploaded to providers.
- **Staging**: dirty edits and crash-recovery data; never evicted.

When new data would exceed the content limit or the minimum free-space floor,
victims are evicted in the order stream probation, stream protected, expired
hot, fresh hot; if the limits still cannot be met the operation fails with
`ErrInsufficientStorage`. `Clear("content" | "thumbs" | "all")` never removes
pinned entries or staging. `InvalidatePath` drops content and thumbnails for a
deleted/moved path (recursively when requested). Cache index writes use the
atomic write helper under the data root.

## 8. Transfers and activity

- **Downloads** are sequential ranged reads (default 8 MiB chunks) managed by
  `transfer.Manager`: a journal per account/remote path/destination stores
  ETag, size, chunk size, bytes done, prefix SHA-256 and state. Resume verifies
  the prefix SHA-256, truncates trailing bytes, and restarts on version
  changes, corrupt parts, or ETag/size mismatch. Transient read failures retry
  four total attempts with exponential backoff (200 ms base); checksum
  mismatches fail with `ErrIntegrity` and quarantine the partial part while
  preserving any existing destination. Complete verified parts are published
  atomically (rename; cross-device copy through a hidden file in the
  destination directory; Windows replace fallback).
- **Uploads**: `UploadStaged` uses the provider's `ResumableUploader` with an
  opaque checkpoint journal (persisted after each durable step) when available,
  otherwise a whole-file `Upload` with four-attempt backoff, remote size check,
  read-back SHA-256 verification (default) and optional provider checksum
  comparison. Staging files are never modified or deleted by the manager.
- **Chunked client upload sessions** assemble bytes in `staging/uploads/` via
  create/append/finish/abort/list API methods, support expected SHA-256 and
  per-chunk checksums, enforce exact sequential offsets, verify final bytes,
  then delegate to `UploadStaged`. The CLI `put`, the real frontend adapter's
  upload path and `uploads.uploadLocal` (local file or buffered stdin) use
  these sessions.
- **Activity tracker**: active records live in memory; finished records are
  prepended to `state/transfers/history.json` (cap 500). Rolling speed uses a
  6 second sample window with at least three samples. On load, records left in
  `running`, `queued` or `verifying` state are marked `failed` with
  "Interrupted by app exit". Summary aggregates active counts, upload/download
  bandwidth, pending bytes and history completed/failed counts. The frontend
  polls `transfers.list(80)` and `transfers.summary` every second.

See [transfers.md](transfers.md) for journals, checksum matrix and API details.

## 9. Media and in-app playback

- **Thumbnails** are generated locally through restricted ffmpeg invocations
  (fixed argument vectors, no shell, temp directories under `tmp/media/`,
  child temp environment inside the data root, 45 second timeout, concurrency
  semaphore of 2, bounded image/video fetch ranges: 64 MiB images, 8 MiB video
  probe). Provider thumbnails, when available, are transient inputs normalized
  into the single local 720p tier and never uploaded anywhere. Generated
  artifacts are local-only.
- **Media playback** uses daemon loopback endpoints `/media/<token>` and
  `/transcode/<token>`. `media.info` validates the path, stats the file, creates
  a random 32-byte per-session token in memory (3 minute idle TTL, 4 hour max
  life, revoked by janitor/expiry/restart), probes with ffprobe over the
  loopback URL, and returns direct/transcode URLs, `PlaybackInfo`, the user's
  engine setting and available H.264 encoders. `media.url` is the simpler URL
  issuer.
- `/media/<token>` serves byte ranges with `Accept-Ranges`, handles suffix and
  explicit ranges, streams 512 KiB chunks through the engine cache/lease path,
  and allows zero-byte files. `/transcode/<token>` runs ffmpeg on the loopback
  input and pipes H.264/AAC fragmented MP4 (`frag_keyframe+empty_moov+
  default_base_moof`) with `?start=<seconds>&quality=<480|720|1080|original>&hw=
  <auto|none|videotoolbox|nvenc|qsv|amf|vaapi>`.
- **Current engine status:** ffmpeg/ffprobe are resolved from
  `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`, the executable directory, or `PATH`.
  They are required on `PATH` in development; release installers and dev
  archives bundle them best-effort beside the app when portable/platform
  builds are available. MPV is not bundled or integrated yet; the `mpv`
  setting currently falls back
  to in-app WebView direct playback or local transcode. See
  [media-playback.md](media-playback.md) for the full matrix and plans.

## 10. Mounts

`mount.Manager` owns active mounts in memory; dead serving goroutines are
reconciled lazily by `List`/`Unmount`, and all mounts stop on daemon shutdown.

- **FUSE backend** (`skyfuse` build tag; `fuse3` on Linux): cgofuse v1.6.0 with
  a local patch in `third_party/cgofuse` that tries `libfuse3.so.3`,
  `libfuse3.so.4` and `libfuse3.so` so Debian 13 (`libfuse3.so.4`) works.
  Linux uses kernel FUSE3/fusermount3; Windows uses WinFsp; macOS uses
  macFUSE/FUSE-T. The filesystem maps operations through `ops.Engine` with a
  per-mount session; handles hold leases; errors map to FUSE errno values.
  Target directories are validated/derived under `Settings.MountBase`; a
  directory created by SkyFiles is removed on unmount only if still empty.
- **WebDAV fallback**: in-process `golang.org/x/net/webdav` handler on
  127.0.0.1:0 with Basic auth user `skyfiles` and a random per-mount token
  (constant-time comparison). All WebDAV filesystem operations map through
  `Engine.MountPath` and the same lease checks. Unmount attempts graceful
  shutdown for 2 seconds, then force-closes active connections so a mounted
  client cannot block unmount.
- **Mode `auto`** uses FUSE when compiled in and a mount attempt succeeds;
  when FUSE is unavailable or mount fails, it falls back to WebDAV. Explicit
  `fuse` returns the FUSE error. WebDAV ignores a target path.
- **Builds without `skyfuse`** compile a stub that reports a clear
  "built without FUSE support" error, leaving WebDAV fully available.
- **Platform status:** Linux FUSE3 and WebDAV are verified in this repository's
  environment (Debian 13 arm64 for FUSE). Windows WinFsp and macOS
  macFUSE/FUSE-T builds/runtime are implemented but not verified in this
  Linux environment. Native Cloud Files / File Provider extensions are future
  work.

## 11. Daemon API, appservice and frontend bridge

- The daemon exposes:
  - `GET /health` — unauthenticated liveness (`ok`, `app`, `version`, `pid`),
    loopback host check only.
  - `POST /api/v1/call` — authenticated JSON envelope
    `{"method": "...", "args": {...}}` → `{"ok": true, "result": ...}` or
    `{"ok": false, "error": {"code", "message", "locked"?}}`. Requires
    `Authorization: Bearer <per-run token>` and a loopback `Host`. Body limit
    256 MiB.
  - `GET|HEAD /media/<token>` — scoped media range stream.
  - `GET|HEAD /transcode/<token>` — in-app ffmpeg transcode stream.
- `internal/appservice.Service` is the only Wails-bound service. Its `Call`
  method handles local-only methods (`app.info`, `app.quit`,
  `app.restartDaemon`, `app.diagnostics`, `uninstall.plan`, `uninstall.execute`)
  itself, and forwards all other methods to the daemon with a 10 minute timeout
  (20 second startup timeout when ensuring the daemon). For `bootstrap` it adds
  `platform` and the ephemeral UI `sessionId`. Error envelopes preserve codes
  and lock details.
- The frontend talks only through `SkyApi` (`frontend/src/api.ts`):
  `src/wails.ts` is the real adapter using the generated Wails binding for
  `AppService.Call`; `src/mock/mockApi.ts` is the in-memory demo backend used
  by the standalone browser preview. `selectApi()` chooses based on protocol,
  Wails host presence and `?mock=1`/`?wails=1` overrides.
- The real adapter enriches file records with local thumbnails
  (`files.thumbnail`) and video playback metadata (`media.info`), uses chunked
  upload sessions (`uploads.create/append/finish`, resuming pending sessions
  from `uploads.list`), calls `transfers.download` for direct downloads where
  appropriate, and polls transfer list/summary every second while booted.
- The frontend includes components for Sidebar, Toolbar, FilesView/FileItems,
  Thumbnail, Inspector (Details/Activity/Transfers), TransfersPanel,
  ActivityBar, VideoPlayer, MountsPage/MountDialog, RecentView, SettingsPage,
  AddCloudModal, CommandPalette, ContextMenu, Dialogs (new folder, rename,
  delete, uninstall, lightbox), Toasts, EmptyState, Modal, Logo and
  ProviderGlyph. See [design.md](design.md) and [development.md](development.md).

## 12. OAuth sign-in

- `internal/oauth` implements authorization-code + PKCE (S256) with a random
  state value, a loopback callback listener on `127.0.0.1:0`, state validation,
  and token refresh that keeps the previous refresh token when the provider
  does not rotate it.
- The daemon's `oauth.start` opens the system browser (best-effort) and
  returns `{flowId, url}`; a background goroutine waits up to 5 minutes,
  exchanges the code, requires a refresh token, creates the account
  (`client_id` config, optional client secret/account type, encrypted
  `refresh_token`), and tests the connection. `oauth.poll` reports
  `pending` or `complete` with the account; `oauth.cancel` closes the flow. The
  janitor expires flow entries after 15 minutes.
- There is no shared SkyFiles OAuth client application: users supply their own
  provider client ID (and secret where required). The UI hides the internal
  `refresh_token` field and explains BYO OAuth clients in real mode.
- OAuth providers are tested against local fake servers; live-account
  verification remains outstanding.

## 13. Data root and uninstaller

One data root per OS (`SKYFILES_HOME` overrides for tests/development only):

| OS | Data root |
| --- | --- |
| Windows | `%LOCALAPPDATA%\SkyFiles\` |
| macOS | `~/Library/Application Support/SkyFiles/` |
| Linux | `${XDG_DATA_HOME:-~/.local/share}/skyfiles/` |

Subdirectories created `0700`: `config/`, `secrets/`, `state/`,
`cache/content/`, `cache/thumbs/`, `cache/media/`, `staging/`, `runtime/`,
`logs/`, `tmp/`, `updates/` (plus seeded `demo/` when the demo provider is
used). Config lives at `config/config.json`; the credential vault is
`secrets/vault.enc` with a local `secrets/vault.key` (`0600`); the daemon log
is `logs/daemon.log`; FUSE/WebDAV mounts are runtime-only. Child processes get
`TMPDIR`/`TMP`/`TEMP` pointed at `<root>/tmp` and `SKYFILES_HOME=<root>` via
`paths.ChildEnv`; `SKYFILES_HOME` from the parent environment is stripped from
the inherited copy. All atomic writes create their temp file under `tmp/`,
fsync, chmod, and rename (with a Windows remove-before-rename fallback).

The uninstaller supports `everything`, `keep-settings` and `keep-data` modes,
blocks destructive modes when dirty staging exists unless `--force`, stops the
daemon, replays the OS-integration manifest, removes data per mode, and never
touches remote provider data or shared drivers. See
[UNINSTALL.md](UNINSTALL.md).

## 14. Implementation status

| Area | Status |
| --- | --- |
| Desktop shell | Wails v3 app with embedded React/TS UI, tray, hide-on-close, Liquid Glass/Mica/Linux Fluent materials, `AppService.Call` bridge. Runs on Linux in this environment; native window materials need real macOS/Windows verification. |
| Daemon | `skyfilesd` headless daemon and CLI, loopback API with per-run token, discovery/auto-start, media proxy, transcode endpoint, browser OAuth flows. Tested end-to-end on Linux. |
| Unified VFS | `/<alias>/...`, root listing, lazy providers, metadata decoration, bounded search fallback. Implemented and unit tested. |
| Providers | Local, demo, WebDAV, S3-compatible (SigV4), Google Drive, Dropbox, OneDrive with resumable uploads and checksum verification. Tested against local fake servers; live OAuth accounts not yet verified. |
| Transfers | Sequential resumable range downloads with integrity checks, provider-checkpoint uploads for S3/Google/Dropbox/OneDrive, verified fallback uploads, chunked client upload sessions, activity tracker/history, CLI `get`/`put`/`transfers`. Unit and daemon E2E tested. |
| Leases | Cross-surface read/write manager, subtree rename/delete checks, same-session saves, staging protection; enforced in `ops`, mounts and WebDAV. Unit tested. |
| Cache | 4 MiB blocks, hot/pinned/stream classes, segmented eviction, separate thumbnail budget, staging/recovery, budgets and free-space floor. Unit tested. |
| Media | Local 720p thumbnails, provider thumbnail normalization, ffprobe probing, `/media` ranges, `/transcode` fragmented MP4, hardware encoder discovery. Tested with local ffmpeg; no GPU hardware available for real encoder validation. |
| Playback UI | `VideoPlayer` modal with Auto/WebView direct, local transcode fallback, seeking via `?start`, settings selector, demo simulation in mock. MPV is not bundled/integrated yet. |
| Mounts | FUSE via patched cgofuse (`skyfuse`, Linux `fuse3`) and WebDAV fallback; Linux FUSE and WebDAV tested here. Windows WinFsp/macOS builds unverified. |
| Activity UI | Bottom ActivityBar with live progress and bandwidth; TransfersPanel in inspector with active/history filters and details; transfers.list/summary/clearHistory backend. |
| Data and uninstall | Single OS data root, encrypted vault, integration manifest, CLI/UI uninstall modes and dirty-staging protection. Login-item/autostart registration is not yet wired in production (setting persisted only). |
| Visual design | Three skins with light/dark and transparency toggle, CSS tokens, dev platform/theme switcher, mock and real adapters. Verified in browser demo and Linux Wails build; native macOS/Windows materials unverified. |
| Releases | CI on Linux plus core tests on Windows/macOS; tag-driven release workflow producing packages, checksums, SBOM and optional signed `latest.json`. Workflow has not yet run on GitHub runners. |
| Planned | Embedded native MPV host, signed auto-updater, native Cloud Files/File Provider, WebDAV/Nextcloud chunked uploads, parallel range downloads, resumable upload pause/cancel UI, live OAuth verification, hardware encoder auto-selection, subtitles, browser streaming download endpoint, keychain-wrapped vault key. See [roadmap.md](roadmap.md). |
