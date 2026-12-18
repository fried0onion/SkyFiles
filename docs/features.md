# SkyFiles Features

This document lists **implemented** features by area, what the user sees,
and the current limits. Items that are planned rather than implemented are in
[roadmap.md](roadmap.md). Architecture details are in
[architecture.md](architecture.md); transfer internals in
[transfers.md](transfers.md); playback in [media-playback.md](media-playback.md).

Status labels used here:

- **Implemented and tested** — exercised by automated tests in this repository
  (and, where stated, verified on Linux in this environment).
- **Implemented, platform-unverified** — code and tests exist, but runtime
  behavior has not been verified on that OS in this Linux environment.
- **Partial** — UI or API exists with known gaps called out explicitly.

## 1. Accounts and providers

Seven providers are registered with dynamic configuration specs used by both
the UI wizard and `skyfilesd accounts providers`:

| Provider | ID | Status | Authentication / configuration | Notes and limits |
| --- | --- | --- | --- | --- |
| Local or NAS folder | `local` | Implemented and tested | Folder path | Path traversal and symlink-escape guarded (evaluated-path containment for every operation); symlinks skipped on list; supports any local/mounted share |
| Demo cloud | `demo` | Implemented and tested | None (seeded under data root) | Creates sample Documents, Photos, Projects, Notes and README inside `<data root>/demo` on first use |
| WebDAV / Nextcloud | `webdav` | Implemented and tested against fake server | Server URL, optional username, secret password | PROPFIND/GET/PUT/MKCOL/MOVE/COPY/DELETE; `Range` reads with 200-slice fallback; Basic auth; URL credentials rejected. Bearer token support exists in provider code/tests but is not yet exposed as a provider field. |
| S3-compatible | `s3` | Implemented and tested against fake server | Endpoint (optional; AWS default), region, bucket, access key, secret key, optional prefix | SigV4; path-style for custom endpoints and virtual-hosted-style for AWS; multipart resumable uploads with checkpointing; checksum headers/ETag verification where exposed |
| Google Drive | `gdrive` | Implemented, tested against fake server; live OAuth unverified | BYO OAuth client ID + secret; refresh token encrypted | Drive v3 scope `drive`; resumable uploads in 8 MiB chunks with MD5 verification; provider thumbnails; Google Docs/Sheets/Slides are read-only entries that cannot be downloaded/edited/exported inline |
| Dropbox | `dropbox` | Implemented, tested against fake server; live OAuth unverified | BYO app key + optional app secret; refresh token encrypted | Upload sessions in 8 MiB chunks; Dropbox content_hash (4 MiB block SHA-256 tree) verified; `content_hash` used as ETag |
| Microsoft OneDrive | `onedrive` | Implemented, tested against fake server; live OAuth unverified | BYO client ID + optional client secret; refresh token encrypted; account type common/consumers/organizations | Microsoft Graph `/me/drive`; upload sessions in 10 MiB chunks (320 KiB multiple); SHA-1 verification; provider thumbnails |

Account behavior:

- Accounts are added through **Add cloud** (two-step wizard: provider picker
  and dynamic form) or `skyfilesd accounts add`. The daemon validates required
  fields, stores non-secret config in `config.json`, encrypts secrets in the
  vault, reloads the VFS and runs a connection `Test`, rolling back on failure.
- Removing an account unmounts any mount scoped to that account and deletes
  its config, credentials, favorites and recent entries.
- OAuth clouds use the browser authorization-code + PKCE loopback flow from
  **Add cloud** or `skyfilesd oauth <provider>`. SkyFiles has no shared OAuth
  app; the UI explains that users must create their own desktop/public OAuth
  client and hides the internal `refresh_token` field. The browser flow stores
  the encrypted refresh token and verifies the account after sign-in. OAuth
  providers have not been validated against live provider accounts yet.
- Favorites and recent activity are stored locally (`config.json`).

Known provider limitations:

- Google Docs/Sheets/Slides appear as read-only entries and cannot be
  downloaded or edited inline.
- WebDAV uploads fall back to whole-file upload with retries and read-back
  SHA-256; there is no Nextcloud chunked-upload protocol yet.
- S3 requests support the configured endpoint/bucket/prefix and standard
  SigV4 headers. Custom SSE-C headers, extra request headers, and streaming
  chunk-signing are not exposed; multipart checks rely on ETags/checksum
  headers when the provider exposes them. With SSE-KMS, multipart/object MD5
  ETags are not reliable, so verification uses exposed checksum headers or
  size where available.
- Uploads fall back to a whole-file retry model for providers without a
  native resumable API; downloads are sequential range reads, not parallel.

## 2. Unified files and accounts workspace

- Every account appears as `/<alias>/...` in a single VFS; the root lists
  account folders and is read-only for mutations.
- Browse in grid or list view, sort by name, size, modified time or kind,
  search across clouds with the toolbar search or command palette, navigate
  with breadcrumbs and back/forward history, and select single or multiple
  items with a contextual selection bar.
- Folders show item counts/summaries where available; files are classified as
  folder, image, video, audio, archive, PDF, code, text or generic file for
  icons and preview decisions.
- Create folders, rename, delete, move and copy. Same-account moves/copies use
  the provider natively; cross-account moves/copies stream recursively through
  cached ranges. Names are validated for cross-platform filesystem safety.
- Favorite files/folders and the current folder; view Favorites and Recent
  views. Recent entries are grouped by day (Today, Yesterday, Earlier this
  week, Earlier) and record opened/previewed/edited/downloaded/uploaded/created
  actions; missing entries are flagged.
- Pin/unpin files for offline access (pinned full blobs in the cache).
- Drag-and-drop or pick files to upload into the current folder when the
  folder is writable. Uploads show a progress strip and appear in activity.
- The virtual root disables uploads/new folders; locked folders explain why
  writes are paused.

## 3. On-demand virtual files and cache

- Listings, navigation and stat operations fetch metadata only. File bytes
  stream on demand through ranged reads cached in 4 MiB blocks, so opening a
  large file does not download it wholesale.
- Four content budget controls are exposed in Settings with defaults: 10 GiB
  content cache, 1 GiB thumbnail sub-budget, 14-day hot retention and 2 GiB
  minimum free space.
- Cache classes:
  - **Stream** blocks (least-used stream entries evicted first).
  - **Hot** full blobs kept within retention and protected by segmented
    2Q/LRU behavior.
  - **Pinned** offline files, never auto-evicted, unbounded by LRU but bounded
    by the content budget (a file larger than the content budget cannot be
    pinned and returns an insufficient-storage error).
  - **Thumbnails** under their own sub-budget with segmented LRU/2Q eviction.
  - **Staging** dirty edits and recovery data, never evicted.
- Clear cache actions (`thumbs`, `content`, `all`) free the selected classes
  while preserving pinned files and staging. Turning thumbnails off clears
  cached thumbnails; re-enabling allows generation again.
- Cache stats (by class, total, free space, counts) are shown in Settings and
  the sidebar cache meter.
- Settings saved in the UI include persistence for cache limits, thumbnail
  toggle, mount base, theme, transparency reduction, auto-start and
  mount-only-tray preferences (see Section 12 for the status of auto-start and
  tray behavior wiring).

## 4. Open/edit handles, leases and close-safe staging

- The daemon arbitrates open files with mandatory cross-surface leases; UI,
  mounts, WebDAV clients and CLI use the same manager.
- Read leases allow other readers but block foreign writes and destructive
  operations. Write leases allow foreign reads while blocking foreign writers;
  writers are serialized.
- Folder/file mutations check subtree leases (delete, rename/move source and
  destination, directory replacement, copy destination overwrite). Conflicts
  return lock details identifying the holder and surface.
- The UI surfaces locks as badges (**In use**, **Mounted drive**, **Editing**),
  lock banners in the inspector, a folder lock banner, and disabled actions
  with explanatory alerts/toasts in rename/delete/new-folder dialogs and the
  selection bar.
- Opening a file for write hydrates a staging copy under `staging/`. Writes
  are non-destructive until flush/close; a failed save keeps staging dirty and
  the handle/lease alive for retry.
- Dirty staging survives daemon restarts and is reported through
  `staging.list`/bootstrap `recovery` with a recovery path and size. Explicit
  discard via `staging.discard` (UI surfaces recovery data through Settings and
  daemon responses) or uninstall with `--force`.
- Flush compares the current remote ETag/version with the opened version and
  returns a conflict error if the remote changed since opening where the
  provider exposes ETags (otherwise a modified-time+size version token).
- Same-session temp+rename style saves work through staging promotion: after a
  successful upload the staging file becomes a hot cached blob for the new
  version and old cached versions are dropped.

## 5. Transfers: resumable downloads and uploads

Downloads (`transfers.download`, `skyfilesd get <remote> <local>`):

- Sequential ranged reads in 8 MiB chunks with journals under
  `state/transfers/downloads/` and partial files under `tmp/downloads/`; temp
  and journals always live inside the data root, never the OS temp directory.
- Resume validates the prefix SHA-256, truncates trailing unjournaled bytes and
  restarts cleanly when the remote ETag/size changed or the part is corrupt.
- Transient range reads retry four total attempts with 200 ms exponential
  backoff. Checksum mismatches return `ErrIntegrity`, quarantine the partial
  part and preserve an existing destination.
- On completion, the full file is hashed (SHA-256, MD5, SHA-1), compared with
  every remote checksum the provider exposes (`ChecksumProvider`) and the
  verification label is recorded (`sha256+md5`, `sha256+sha1`,
  `sha256+content_hash`, `sha256+size`, etc.). The verified part is published
  atomically to the destination (rename, cross-device hidden temp + rename,
  Windows replace fallback). Zero-byte files are supported.
- Downloads are sequential, not parallel. A download to the same
  account/remote/destination key is guarded against concurrent duplicates; a
  different destination for the same remote gets its own journal/part.
- CLI `skyfilesd get <remote> -` streams to stdout using the compatibility
  `files.download` API (base64 over loopback, capped at 256 MiB) and therefore
  cannot resume to disk; the direct destination form uses `transfers.download`.

Uploads:

- `uploads.uploadLocal` / `skyfilesd put` uploads an existing local file or
  buffers stdin inside `<data root>/tmp` into a resumable chunked staging
  session (8 MiB chunks), resuming a matching incomplete session when present
  (same account, remote path, size, overwrite flag and SHA-256).
- Upload sessions (`uploads.create/append/finish/abort/list`) accept exact
  sequential offsets, optional per-chunk SHA-256 and an optional expected full
  SHA-256; offset mismatches return a conflict error; final bytes are verified
  before `UploadStaged`.
- Provider uploads use native multipart/resumable protocols with checkpoint
  journals when the provider implements `ResumableUploader`:
  - S3: multipart, default 8 MiB parts, up to 10,000 parts, per-part MD5
    verification against ETag, checkpoint resume validated against
    `ListParts`; final verification checks multipart ETag tree, SHA-256 header
    when exposed, or single-part ETag/MD5; zero-byte upload supported.
  - Google Drive: resumable sessions with 8 MiB chunks, ambiguous-chunk status
    recovery, update-in-place for existing files, MD5 or size verification;
    corrupt new uploads are removed best-effort.
  - Dropbox: upload sessions in 8 MiB chunks, `correct_offset` recovery,
    session expiry restart (bounded), post-commit `content_hash` verification.
  - OneDrive: Graph upload sessions in 10 MiB chunks, status query recovery,
    SHA-1 or size verification.
- Providers without `ResumableUploader` (local, demo, WebDAV) use whole-file
  `Upload` with four-attempt backoff, remote size check, read-back SHA-256
  verification by default and provider checksum comparison when available.
  These are whole-file retries, not chunk-resumable uploads.
- The frontend real adapter uploads through the chunked session API and
  resumes pending sessions from `uploads.list`; `files.upload` remains a
  small base64 compatibility path for API callers.

See [transfers.md](transfers.md) for protocol details, JSON shapes, checksum
matrix and caveats.

## 6. Integrity verification

- `model.ErrIntegrity` is a first-class sentinel error; integrity failures
  fail the transfer, are reported in activity history, and are never reported
  as verified.
- Every download computes full SHA-256/MD5/SHA-1 and compares all checksum
  fields exposed by the provider's `RemoteChecksum` (MD5, SHA-1, SHA-256,
  Dropbox content hash) plus size.
- Resumable uploads verify the remote size and every exposed checksum (size +
  MD5, size + SHA-1, size + content_hash, size + multipart_etag, size + etag,
  size), and the manager independently cross-checks returned `Checksum` values
  against local digests.
- Fallback uploads read the uploaded file back through ranged reads and
  compare SHA-256 with the local staging file; `SkipReadBackVerify` exists for
  explicit opt-out, not default behavior.
- Checksum preferences are conservative: if a provider does not expose remote
  checksum fields, the recorded verification is local `sha256+size` (download)
  or `sha256+readback` (upload). S3 with SSE-KMS may not expose a usable MD5
  ETag, so verification relies on size and any checksum headers the provider
  returns.

## 7. Thumbnails and local-only media previews

- One persistent 720p thumbnail per file version (max 1280 x 720 WebP/JPEG)
  stored under `cache/thumbs/` and reused by grid cards, inspector previews and
  lightboxes.
- Generated locally with restricted ffmpeg invocations (fixed args, no shell,
  temp dirs inside data root, 45 s timeout, bounded fetch ranges: 64 MiB for
  images, 8 MiB probe for videos). Provider-generated previews from
  `ThumbnailProvider` (Google Drive, OneDrive) are transient inputs normalized
  into the local tier.
- Concurrent thumbnail requests for the same file/version coalesce onto one
  generation call.
- **Local-only invariant:** generated artifacts (thumbnails, transcodes,
  probes, caches) are never uploaded to any provider; only explicit user
  upload/save operations write to providers.
- No automatic full-video downloads to build previews. If ffmpeg is missing,
  thumbnail requests return a not-supported/unavailable error and the UI falls
  back to generated file glyphs/procedural art in the mock preview.
- ffmpeg/ffprobe lookup order: `SKYFILES_FFMPEG` / `SKYFILES_FFPROBE`, the
  executable directory, then `PATH`. Development builds require ffmpeg on
  `PATH`; release installers and dev archives bundle ffmpeg/ffprobe
  best-effort beside the app when a portable/platform build is available.

## 8. In-app media playback

- All playback is in-app inside the SkyFiles window. The player appears in the
  Lightbox modal for video files and stays inside the window.
- Backend `media.info` stats the file, creates a per-session media token,
  probes with ffprobe over the loopback `/media/<token>` URL and returns
  direct/transcode URLs, codec/container/duration/width/height info,
  `webViewCompatible`, `recommendedEngine`, the current engine setting and
  detected H.264 encoders. If probing is unavailable, extension heuristics
  choose direct for `.mp4/.m4v/.mov/.webm` and transcode otherwise.
- Direct path: `/media/<token>` supports range requests and streams through the
  cache/lease path, so WebView/OS hardware decode can play compatible H.264/AAC
  MP4/WebM directly without transcode.
- Transcode fallback: `/transcode/<token>` runs ffmpeg from the loopback media
  URL and streams fragmented MP4 (H.264 video, AAC stereo audio) for in-app
  `<video>` playback. Query parameters: `start` seconds, `quality`
  (`480`, `720` default, `1080`, `original`), and `hw` (`auto`/`none`,
  `videotoolbox`, `nvenc`, `qsv`, `amf`, `vaapi`). Hardware flags are validated
  syntactically; no GPU hardware is available in this environment to validate
  actual encoder paths.
- Seeking in transcode mode reloads the transcode URL with `?start=<seconds>`
  (integer seconds); direct mode seeks inside the element with range requests.
  No full source download is required.
- Player UI: play/pause, timeline scrubber, volume/mute, fullscreen,
  loading/buffering state, error state with **Try local transcode** and
  **Retry**, engine chip, local-transcode fallback badge, codec chip, and
  demo simulated playback in the browser mock (with a clear "Demo playback"
  badge because mock files have no bytes).
- **Video player engine setting** (`auto` / `mpv` / `transcode`): `auto`
  prefers direct WebView playback for compatible media and automatically falls
  back to local ffmpeg transcode on decode error; `transcode` always uses the
  local transcoder; `mpv` is a forward-looking setting. **MPV is not
  physically bundled or integrated yet**; choosing `mpv` currently uses direct
  WebView playback when available with transcode fallback and labels the path
  with a note that the embedded native host activates when available. No
  external MPV window or default `mpv` executable fallback is implemented.
- The context menu offers **Open** for non-preview files and the inspector
  offers **Edit**, but in the current real adapter these record recent activity
  and show a guidance toast (edit is directed through a mounted drive for
  cross-app leases) rather than launching an OS application. The mock simulates
  opening in a default app (demo). The player engine never launches an external
  player by default; an optional real default-app integration is planned in
  [roadmap.md](roadmap.md).

See [media-playback.md](media-playback.md) for the compatibility matrix,
endpoint security and MPV plans.

## 9. Activity bar and transfer history

- **ActivityBar** (bottom bar): live active transfer indicator and progress
  bars for up to two active transfers, upload/download bandwidth readouts,
  counts for active transfers, idle/all-complete/verified state, failed/verified
  history summary, warning state on failures, and a button that opens the
  Transfers inspector tab.
- **TransfersPanel** (right inspector, Transfers tab): active and history
  sections, filters for all/upload/download/completed/failed, progress bars,
  percentage, transferred/total bytes, speed, ETA, status chips (paused,
  verifying, resumed, protocol), verification label + short SHA-256 for
  completed transfers, error messages for failures, expandable detail rows
  (local path, remote path, started/finished, SHA-256, error), click-through
  to the file when it exists in the loaded pool, and **Clear history** which
  removes finished history while active transfers keep running.
- The backend exposes `transfers.list` (limit default 200 server-side; UI
  polls 80), `transfers.summary` and `transfers.clearHistory`. CLI commands
  `skyfilesd transfers [list|summary|clear-history]` print the same data.
- Activity history persists to `state/transfers/history.json` and is capped at
  500 records. Interrupted active transfers found at startup are converted to
  failed with "Interrupted by app exit". Corrupt history is ignored without
  crashing or clobbering until the next write.
- The frontend polls transfer list and summary every second (no Wails push
  events yet); the mock backend animates seeded/created transfers and verifies
  them on a timer.

## 10. Mounts

- Mount all clouds or a single account as a local drive via FUSE
  (`skyfuse` build tag) or as a loopback WebDAV share. Mode `auto` uses FUSE
  when available and falls back to WebDAV when FUSE is absent or mounting
  fails.
- FUSE mapping: Linux kernel FUSE3 via patched cgofuse (build tags
  `skyfuse,fuse3`; vendored patch tries `libfuse3.so.3`, `.so.4`, `.so`);
  Windows WinFsp (`skyfuse`); macOS macFUSE/FUSE-T (`skyfuse`). The filesystem
  exposes unified paths under the mount, maps operations through the engine
  and applies lease checks.
- Default FUSE mountpoints are derived under `Settings.MountBase` (default
  `~/SkyFiles`); an explicit target overrides it. SkyFiles removes a
  mountpoint directory it created on unmount only if it is still empty.
- WebDAV fallback binds `127.0.0.1:0`, requires Basic auth user `skyfiles`
  plus a random generated token, serves the same engine/leases/cache, and
  force-closes connections if graceful shutdown is held open (2 second wait).
- Mount records are in memory for the daemon lifetime; dead mounts are cleaned
  up lazily. Unmounting by ID, location or scope works via CLI; the Mounts
  page shows mode, path/URL, PID, elapsed time, token copy/reveal controls and
  an Unmount button.
- Platform status: Linux FUSE3 and WebDAV are verified here (Debian 13 arm64
  for FUSE). Windows WinFsp and macOS FUSE builds/runtime are
  platform-unverified; macOS without `skyfuse` uses the WebDAV fallback.
  Native Windows Cloud Files / macOS File Provider extensions are planned.

## 11. CLI (`skyfilesd`)

Commands:

| Area | Commands |
| --- | --- |
| Lifecycle | `serve`, `start`, `stop`, `status`, `help`, `version` |
| Accounts and OAuth | `accounts [providers\|list\|add\|remove]`, `oauth <gdrive\|dropbox\|onedrive> --client-id ...` |
| Files | `ls`, `stat`, `search`, `cat`, `get`, `put`, `mkdir`, `rm`, `mv`, `cp`, `thumb` |
| Mounts | `mount`, `mount-all`, `mounts`, `unmount` |
| Transfers | `transfers [list\|summary\|clear-history]` |
| Data lifecycle | `uninstall [--mode ...] [--force] [--yes]` |

Notable behavior:

- Commands auto-start/connect to the daemon; `accounts add` routes values to
  config or secret buckets based on provider field specs; `oauth` starts the
  daemon browser flow and polls until completion.
- `cat` reads the file in ranges through `files.read` (chunked base64 over
  loopback). `get` to a file path uses verified resumable `transfers.download`
  and prints size/resume/verification/SHA-256; `get -` streams via
  `files.download`.
- `put` uses `uploads.uploadLocal` for a local file; stdin (`-`) is buffered
  in `<data root>/tmp/cli-upload-*` before upload. Supports `--no-overwrite`.
- `thumb` writes a local 720p thumbnail or streams to stdout with `-`.
- `mount` accepts positional scope or `--scope`, `--mode
  auto|fuse|webdav`, `--target`; prints WebDAV URL and generated credentials
  for WebDAV mounts. `unmount` matches ID, location or scope.
- `uninstall` is dry-run unless `--yes`; dirty staging blocks destructive modes
  unless `--force`.

## 12. Settings, desktop shell and visual skins

- Settings areas: Appearance (theme system/light/dark, transparency
  effects, platform skin preview in dev), Video playback (engine selector,
  per-OS detection note), Storage & cache (data folder copy button, cache,
  thumbnail, retention, free-space, thumbnails toggle), Mounting (mount base
  path, start at login, keep mounts running in tray), Danger zone (remove local
  data/uninstall).
- Persisted settings include `theme`, `reduceTransparency`,
  `videoPlayerEngine`, cache limits/retention, `thumbnailsEnabled`,
  `mountBase`, `autoStart` and `mountOnlyTray`. Note: the **start at login**
  and **mount-only tray** switches are stored as preferences today; OS login
  registration and conditional tray behavior are not yet wired into the
  production code (window close always hides to tray; OS integration manifest
  recording has no production callers yet). See [roadmap.md](roadmap.md) and
  [improvements.md](improvements.md).
- Tray menu: Open SkyFiles, a disabled status line, Quit SkyFiles. Window
  close hides to tray; explicit quit stops the daemon and unmounts.
- Three visual skins share one layout: macOS Liquid Glass, Windows
  Fluent/Mica, Linux Fluent CSS over an in-app sky-aurora backdrop, each with
  light and dark themes and a solid-surface fallback when transparency effects
  are off. Window materials are configured natively in `main.go`; Linux build
  is verified, macOS/Windows native materials are platform-unverified.
- Standalone browser preview provides platform/theme/transparency switchers
  and a mock backend; the Wails adapter uses the real daemon.

## 13. Data root, uninstall and packaging

- One OS data root holds config, encrypted vault, state, cache, thumbnails,
  staging, runtime discovery, logs, temp, updates and demo data. All atomic
  writes and temporary artifacts stay inside it; child processes inherit temp
  paths there.
- Uninstall modes `everything`, `keep-settings`, `keep-data` via
  `skyfilesd uninstall` or Settings Danger zone. Destructive modes refuse to
  delete dirty staging unless `--force`; the daemon is stopped first so mounts
  unmount and WebDAV servers stop; recorded OS integration entries are
  replayed; shared system components and remote provider data are never
  removed. See [UNINSTALL.md](UNINSTALL.md).
- Security model: loopback-only API with per-run token, host validation,
  AES-256-GCM vault with local `0600` key (OS keychain wrapping not yet
  implemented), OAuth PKCE loopback flow, ephemeral media tokens with idle and
  max lifetime, ffmpeg input URL validation to loopback and local paths inside
  the data root, restricted child environments. See [security.md](security.md).
- Packaging and distribution: direct GitHub Releases only. CI runs Linux build
  and tests plus core tests/builds on Windows and macOS. The release workflow
  builds native installers — Linux `.deb`/AppImage, Windows NSIS `setup.exe`,
  macOS universal DMG — plus portable `-debug` archives and optional headless
  daemon archives, generates checksums, an SPDX SBOM and `latest.json`
  (optionally signed). Installers include `skyfilesd` and best-effort bundled
  ffmpeg/ffprobe. Signing hooks are conditional on maintainer-provided
  secrets. The release workflow has not yet been run on GitHub runners, and
  auto-update is not implemented (only manifest generation). See
  [RELEASING.md](RELEASING.md).
