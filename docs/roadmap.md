# SkyFiles Roadmap

This roadmap lists planned work with phases, priorities and acceptance
criteria. Only implemented behavior is documented in
[features.md](features.md); this file is intentionally forward-looking.
Technical debt and smaller improvement candidates are tracked separately in
[improvements.md](improvements.md).

Priority key: **P0** blocks a trustworthy public release in that phase; **P1**
important next capability; **P2** later/optional. Phases are themes, not
strictly serial dates.

## Phase 0 — Release readiness and verification (0.1.x)

| Item | Priority | Current gap | Acceptance criteria |
| --- | --- | --- | --- |
| First signed release dry run on GitHub runners | P0 | The release workflow exists and produces draft artifacts but has not been run on GitHub runners; signing/notarization steps are unverified in CI | `workflow_dispatch` completes all jobs (Linux amd64/arm64, Windows, macOS, publish); draft contains every artifact, `SHA256SUMS` verifies, SBOM valid, `latest.json` hashes match; signed builds pass macOS codesign/notarization/stapler and Windows Authenticode checks; installers and uninstallers smoke-tested on one machine per OS |
| Live OAuth verification | P0 | Google Drive, Dropbox and OneDrive are tested against local fake servers only | With maintainer-owned OAuth test clients, browser PKCE sign-in, refresh-token rotation/refresh, account test, list/stat/read/download and resumable upload succeed on each provider; token refresh after expiry works; disconnected/revoked token errors are surfaced clearly; results recorded in docs |
| Cross-platform native verification (Windows/macOS) | P0 | FUSE mounts and native window materials are verified only on Linux (Debian 13 arm64); Windows WinFsp, macOS macFUSE/FUSE-T and macOS/Windows Wails builds are unverified | Windows and macOS builds compile with documented tag sets; WinFsp and macFUSE/FUSE-T mount/read/write/unmount pass manual test matrix; Linux/macOS/Windows window materials render or fall back correctly; `ui-linux-live`-equivalent live-build evidence captured and platform gaps documented |
| Auto-start, tray behavior and OS integration manifest wiring | P1 | `autoStart` and `mountOnlyTray` are persisted settings only; close always hides to tray; production code records no OS integration entries; uninstaller replay is tested only with synthetic entries | Enabling start at login registers a login item/registry Run value/desktop autostart entry through validated helpers and records it in `config.json` `osIntegration`; disabling removes it; mount-only tray behavior matches the setting; uninstall removes exactly the recorded entries; tests cover record → uninstall → removed; shared drivers untouched |
| Bundled ffmpeg/ffprobe per platform with checksum verification | P1 | Release installers/dev archives bundle ffmpeg/ffprobe best-effort beside the app, but macOS Homebrew builds are often non-portable, and binaries are not yet checksum-verified or license-packaged | Release packages include per-platform ffmpeg/ffprobe next to the app (or documented resource dir); resolver prefers bundled binaries in release builds over env/`PATH`; checksums verified before execution; licensing/attribution included; missing/corrupt binaries produce a clear disabled-media state and UI explanation |
| CI matrix expansion | P1 | CI runs full tests/build only on Linux, with core Go tests/build on Windows/macOS; no race detector, frontend build on core runners, or release smoke tests | CI runs frontend typecheck/build on all OS where feasible, tagged FUSE test where `/dev/fuse` is available, race detector job (or documented TSan limitation), `govulncheck`/dependency scan, and uploads smoke artifacts; matrix documented in [testing.md](testing.md) |
| Security hardening pass (0.1.x) | P1 | Known gaps include `ErrIntegrity` API code mapping, uninstall manifest path trust, parameterized security tests/fuzzing, no WebView/CSP audit | `ErrIntegrity` maps to `integrity` end-to-end; settings validation maps to `invalid_request`; uninstall manifest paths validated; fuzz tests for provider/XML/URL parsers added; internal security review completed against [security.md](security.md) checklist |

## Phase 1 — Transfer and interaction depth

### 1.1 Per-file transfer controls (pause/resume/cancel)

- **Priority:** P1.
- **Current gap:** Chunked upload sessions can be aborted through
  `uploads.abort`, and context cancellation pauses downloads/aborts provider
  work, but the UI has no per-file pause/resume/cancel buttons and the daemon
  exposes no `transfers.cancel`/pause endpoints for downloads or staged
  uploads.
- **Scope:** Add daemon methods for download cancel/pause and resumable upload
  pause/resume/cancel; record active operation handles per transfer ID so
  context cancellation can be triggered safely; expose actions in the
  TransfersPanel active rows and ActivityBar; persist paused state in
  journals; add confirmation/toast feedback.
- **Acceptance criteria:** Pausing an upload during chunk upload stops further
  remote progress and keeps the provider checkpoint; resuming continues from
  the acknowledged offset; canceling a download removes part/journal or marks
  it canceled per user choice and records canceled activity; restarting the
  daemon still resumes paused chunked sessions; CLI and UI both use the same
  endpoints; tests cover pause/resume/cancel during downloads and for S3,
  Google Drive, Dropbox and OneDrive session resumes.

### 1.2 Parallel range downloads

- **Priority:** P1.
- **Current gap:** Downloads fetch sequential 8 MiB ranges; large-file speed is
  bounded by one stream and provider latency.
- **Scope:** Add opt-in parallel range downloads to `transfer.Manager` with
  bounded worker count (configurable/sane default), per-range retry/backoff,
  journal tracking of completed ranges, prefix/full-file verification, and
  sequential fallback for providers/servers that ignore ranges or when the
  range size is too small.
- **Acceptance criteria:** A download can use N concurrent ranged reads for a
  single file with no duplicate/corrupt bytes; journals record range state and
  survive crash/restart; corrupted ranges are retried or restart cleanly; full
  SHA-256 + provider checksum verification still gates atomic publish; parallel
  downloads respect leases/cache and do not bypass activity speed accounting;
  fault-injection tests cover out-of-order completion, partial range failures
  and cancellation; sequential remains default or configurable with benchmark
  evidence.

### 1.3 WebDAV / Nextcloud chunked and resumable uploads

- **Priority:** P1.
- **Current gap:** WebDAV uploads use whole-file `Upload` with retries and
  read-back SHA-256; no Nextcloud chunking protocol or WebDAV chunk resume.
- **Scope:** Implement resumable/chunked WebDAV uploads (Nextcloud
  `Upload`/chunk directory protocol where detected, standard WebDAV fallback
  with retry/resume semantics documented honestly), wire into
  `ResumableUploader` or a WebDAV-specific upload session with checkpoints and
  server-side finalization (`MOVE`/assembly).
- **Acceptance criteria:** Large WebDAV uploads survive connection failure and
  resume from durable chunks where the server supports chunking; final file
  appears atomically at the destination (or documented finalize step); remote
  size and checksum/read-back verification passed before success; fallback
  whole-file retry behavior remains for plain WebDAV servers; fake-server
  tests cover resume, collision/overwrite rules and cleanup of abandoned chunk
  sessions; docs updated.

### 1.4 Large-file streaming browser/CLI download and upload endpoints

- **Priority:** P1.
- **Current gap:** `files.download` returns base64 JSON capped at 256 MiB via
  `tmp/spool`; `files.upload` uses base64 JSON with the same cap; chunked
  upload uses base64 JSON chunks.
- **Scope:** Add raw streaming loopback HTTP endpoints for downloads (for
  example `GET /download/<token>` with Range/HEAD and resumable transfer
  semantics, plus explicit expiration) and raw-body chunk upload append
  (`PUT`/`POST` bytes with offset/checksum headers) so browsers/CLI can handle
  multi-gigabyte files without base64 memory amplification. Keep token/scoping
  model consistent with media tokens; stream directly from provider/cache or
  verified staging without buffering whole files.
- **Acceptance criteria:** Files > 256 MiB download and upload through the
  frontend/CLI without base64 or full-file memory buffering; range requests and
  cancellation work; integrity verification and atomic placement are
  preserved; aborted streams clean temp/journal state; headers/limits and
  token lifetime documented in [daemon-api.md](daemon-api.md); integration
  tests cover > 256 MiB (or simulated large streams), cancellation and resume.

### 1.5 Live events instead of transfer polling

- **Priority:** P1.
- **Current gap:** The frontend polls `transfers.list(80)` and
  `transfers.summary` every second while booted; the mock updates on its own
  animation; daemon/engine changes have no push channel.
- **Scope:** Emit Wails events (via AppService or generated runtime events)
  for transfer progress/completion/summary and other long-lived changes
  (mounts, account updates, scanning if added); keep a low-frequency fallback
  reconciliation poll; batch/throttle events to avoid UI floods.
- **Acceptance criteria:** ActivityBar and Transfers panel update within
  sub-second latency during real transfers without 1-second polling; event
  payloads are typed and covered by frontend/store tests; missed events recover
  via fallback snapshot polling; CPU/battery impact measured and documented;
  mock backend simulates the same event interface.

### 1.6 Optional OS default-app "Open with" action

- **Priority:** P2.
- **Current gap:** The real frontend adapter's `openFile` records a recent
  entry and shows a guidance toast; it does not launch the OS default
  application for a downloaded/streamed copy. The mock simulates it. Editing in
  the UI directs users to mounted drives for cross-app leases.
- **Scope:** Implement an explicit, optional **Open with default app** action
  that downloads/materializes a verified temporary copy inside the data root
  (or uses a mounted path), respects read leases, reveals the app's default
  handler via OS APIs, and cleans temporary artifacts. Never wire the video
  player engine to launch external players automatically.
- **Acceptance criteria:** Context menu/Inspector can open a supported file type
  in the OS default app after explicit user action; temp files live under the
  data root and are cleaned on exit/expiry; locks/conflicts are respected;
  unsupported/headless environments show a clear fallback toast; mock behavior
  and copy accurately reflect real capability.

### 1.7 Remaining provider and transfer capability polish

- **Priority:** P2.
- **Current gap:** S3 uses `UNSIGNED-PAYLOAD` for streamed single PUTs and
  lacks SSE-C/custom header fields; Dropbox/OneDrive/Google provider capacity
  and throttling handling could be expanded; provider thumbnails are
  implemented for Google Drive and OneDrive but live behavior is unverified
  and Dropbox thumbnail support is absent.
- **Scope:** Evaluate SigV4 streaming payload signing and optional SSE header
  fields; live-verify provider thumbnails and add provider-native thumbnails
  where APIs offer them (normalized locally, never uploaded); improve provider
  rate-limit mapping/backoff and error hints.
- **Acceptance criteria:** S3 upload paths optionally sign streamed payloads
  with tests; SSE-C/custom header support is explicit and documented; provider
  thumbnails return normalized 720p local previews in live accounts or cleanly
  fall back to ffmpeg generation; no generated artifact ever writes to a
  provider; rate-limit tests cover 429/503 responses and retry-after semantics.

## Phase 2 — Media stack

### 2.1 Embedded bundled MPV native host per OS

- **Priority:** P1 (high user value); gated on licensing decision.
- **Current gap:** MPV is not bundled, linked or hosted. Selecting `mpv` in
  Settings currently uses in-app direct WebView playback or local transcode
  and shows a conditional note; there is no libmpv vendoring, no native
  surface host, and no default mpv executable fallback (and none should open
  an external window).
- **Scope:** Integrate libmpv (or an equivalent native embedded host) inside
  the SkyFiles window on macOS/Windows/Linux with a native rendering surface
  owned by the Wails host; stream from local cache/loopback media endpoints;
  support play/pause/seek/volume/fullscreen/audio-track/subtitle selection;
  fall back to the existing Auto/transcode path when the host is unavailable;
  ship licensed binaries/libraries with attribution and reproducible builds.
- **Acceptance criteria:** With MPV available, selecting the MPV engine plays
  compatible and previously non-WebView formats (for example MKV/HEVC/AC3 or
  VP9/Opus depending on MPV support) inside the SkyFiles window region with no
  external process window, no terminal, and no external player invocation;
  seeking, volume, fullscreen and modal close work; no source file is fully
  downloaded to start playback; subtitle/audio track selection works; on
  platforms where libmpv is missing/unusable the setting degrades cleanly to
  Auto/transcode with an explanatory message; memory/process cleanup verified
  on window close/quit; licensing review signed off; automated tests cover
  host availability/fallback/option parsing and manual QA covers all three OS
  builds.

### 2.2 Subtitle support and sidecar files

- **Priority:** P2.
- **Current gap:** Probe counts `subtitleStreams` and direct-mode reason notes
  embedded subtitles are not shown; transcode strips subtitles (`-sn`);
  sidecar subtitle files are not loaded.
- **Scope:** Render embedded subtitle tracks (WebVTT conversion via ffprobe/
  ffmpeg where needed, native `<track>` in WebView direct mode, and MPV
  subtitle selection in the MPV host) and optional sidecar subtitle discovery
  (same-name `.vtt`/`.srt` files in the same folder or explicit user attach),
  with safe parsing, timing offsets and accessible captions.
- **Acceptance criteria:** Users can enable/disable and select subtitle tracks
  in the player; embedded subtitles work in direct WebView, transcode and MPV
  paths (or clearly report when not supported for a strategy); sidecar
  subtitles load locally without uploading or converting remote files; no
  subtitle content is logged or sent to providers; malformed subtitles fail
  gracefully; UI controls are keyboard accessible and tested.

### 2.3 Hardware encoder auto-selection and validation

- **Priority:** P2.
- **Current gap:** `HardwareEncoders` lists H.264 encoders from
  `ffmpeg -encoders` and is cached syntactically; `/transcode` `hw=auto`
  currently normalizes to `none` (software libx264); no GPU is available in
  this environment, so hardware paths are syntactically tested only.
- **Scope:** Probe runtime encoder availability (not just listed names) per
  platform/hardware, select a working hardware encoder in `auto` with cached
  result and safe fallback to `libx264` on failure; expose optional quality/
  hardware choice (or keep internal) with clear telemetry-free diagnostics.
- **Acceptance criteria:** `hw=auto` selects a verified hardware encoder when
  available and falls back to software on missing driver/device or runtime
  failure; failed transcode start retries once with software and reports the
  effective engine in response headers/UI; tests simulate encoder
  availability/failure; manual QA validates actual encode on representative
  hardware for each backend claimed (VideoToolbox, NVENC, QSV, AMF, VAAPI);
  documentation lists verified hardware and leaves unverified ones marked.

### 2.4 Codec/container matrix and player polish

- **Priority:** P2.
- **Current gap:** Direct-play compatibility evaluation is conservative
  (MP4/MOV/M4V with H.264 plus WebM VP8/VP9 with Opus/Vorbis; audio-only media
  is not supported; only first audio stream is used; no codec matrix page in
  UI; fullscreen/seek polish possible).
- **Scope:** Expand/validate a documented codec/container matrix per platform
  and strategy (direct, transcode, future MPV); support audio-only playback
  where reasonable (or clearly state unsupported); audio track selection;
  improve transcode seek accuracy/restart UX and expose quality choices;
  ensure probe heuristics and error copy stay accurate.
- **Acceptance criteria:** A maintained matrix in
  [media-playback.md](media-playback.md) lists tested codecs/containers per
  strategy/platform; automated probe tests cover representative fixtures;
  manual QA checklist exists and is executed on macOS/Windows/Linux; audio-only
  behavior is either implemented (in-app audio player) or clearly rejected
  with honest messaging; player controls remain accessible.

### 2.5 ffmpeg licensing and distribution completion

- **Priority:** P1 (release blocker for public distribution with media
  features).
- **Current gap:** release installers/dev archives bundle ffmpeg/ffprobe
  best-effort when a portable/platform build is available, but the licensing
  choice (GPL/LGPL build, codec patents), checksum verification and bundled
  license notices are unresolved in the repository; ffmpeg resolution still
  prefers env/adjacent/PATH over a verified bundled binary.
- **Scope:** Decide GPL vs LGPL ffmpeg builds and MPV libmpv licensing mode
  (GPLv2+ vs LGPL), produce per-platform binaries, include license/attribution
  files and checksums, bundle into release packages, verify signatures/checksums
  at runtime, and document codec availability per platform.
- **Acceptance criteria:** Release artifacts contain verified ffmpeg/ffprobe
  (and MPV when shipped) with license notices; runtime prefers bundled tools
  over PATH; checksum mismatch or missing files disable media cleanly with a
  visible explanation; legal/licensing notes captured in
  [improvements.md](improvements.md)/release notes; media tests run in release
  smoke tests.

## Phase 3 — Native platform integration and updates

### 3.1 Signed auto-updater

- **Priority:** P1.
- **Current gap:** The release workflow can generate `latest.json` and an
  optional `latest.json.sig`, but SkyFiles has no updater, does not verify
  update manifests at runtime, and does not self-update.
- **Scope:** Implement an in-app updater that checks the release manifest,
  verifies the detached signature with an embedded public key (when signed),
  validates asset size and SHA-256, stages downloads under
  `<data root>/updates/`, verifies platform signatures, prompts the user, and
  applies updates safely on restart with rollback on failure.
- **Acceptance criteria:** Update checks are user-initiated or clearly opt-in
  with no silent installs; signed manifests and assets are verified before
  execution; unsigned/invalid signatures are rejected; interrupted downloads
  resume or restart cleanly and stay inside `updates/`; update apply preserves
  data root/accounts/mount behavior and stops the daemon safely; rollback path
  tested; CLI/UI status and errors are clear; update-manifest schema and
  verification documented in [security.md](security.md) and
  [RELEASING.md](RELEASING.md).

### 3.2 Windows Cloud Files API / macOS File Provider / FSKit

- **Priority:** P2.
- **Current gap:** Native mounts are FUSE-based (cgofuse/WinFsp/macFUSE) with
  WebDAV fallback; no Windows Cloud Files API provider or macOS File Provider/
  FSKit extension exists.
- **Scope:** Design and implement OS-native cloud filesystem providers that
  expose SkyFiles accounts through platform placeholder APIs (Windows Cloud
  Files API with sync root registration; macOS File Provider/FSKit extension
  where supported), reusing engine leases/cache/transfer safely and integrating
  install/uninstall manifests and provisioning.
- **Acceptance criteria:** On supported Windows and macOS versions, a user can
  expose a SkyFiles scope through the native provider with on-demand hydration,
  range reads, uploads and rename/delete operations backed by the engine;
  placeholder states and errors surface in the OS file manager; no full
  download on listing; uninstall removes registrations/extensions cleanly and
  leaves shared components intact; signing/provisioning requirements documented
  and tested; fallback to existing FUSE/WebDAV mounts remains available.

### 3.3 Native mounts verification and packaging polish

- **Priority:** P1.
- **Current gap:** WinFsp and macFUSE/FUSE-T runtime paths are unverified;
  installers/signing/notarization are only wired as workflow steps.
- **Scope:** Validate cgofuse mounts on Windows/macOS, document driver
  prerequisites and failure fallbacks, ensure packaging places `skyfilesd`
  correctly for auto-start, test app/daemon lifecycle and tray behavior across
  OS versions, and add platform-specific smoke tests.
- **Acceptance criteria:** Installation, first-run auto-start, mount/unmount,
  conflict errors and uninstall work on clean Windows and macOS test machines;
  WebDAV fallback appears when drivers are missing; app/daemon shutdown leaves
  no stray processes or mounts; docs/RELEASING updated with verified steps.

## Phase 4 — Hardening and experience

### 4.1 OS keychain-wrapped vault key

- **Priority:** P1.
- **Current gap:** The AES-256-GCM vault key is a local `0600` file beside
  `vault.enc`; no macOS Keychain, Windows DPAPI/Credential Manager, or Linux
  Secret Service/libsecret wrapping exists.
- **Scope:** Generate/store/wrap the vault key via OS secure storage with safe
  migration from the local key file, fallback behavior on headless/unsupported
  environments (with explicit user-visible state), and uninstall credential
  cleanup hook.
- **Acceptance criteria:** Mac/Windows/Linux desktop builds store/wrap the key
  in the OS keychain/secure store with clear migration from existing roots;
  declining/failing keychain access falls back safely or explains the state;
  crypto tests cover migration and tamper detection; uninstall removes the
  keychain entries; [security.md](security.md) updated; no secrets logged.

### 4.2 Accessibility and design QA on real OS builds

- **Priority:** P1/P2.
- **Current gap:** Automated ARIA roles/labels, focus trap and reduced-motion
  CSS exist, but there has been no screen-reader audit, contrast audit or
  systematic visual QA of native window materials on macOS/Windows/Linux.
- **Scope:** Run keyboard/screen-reader checks on major flows (files, context
  menu, palette, dialogs, inspector, transfers, player, mounts, add cloud,
  settings), measure contrast in all skins and transparency modes, verify
  reduced-motion parity and high-DPI scaling, and QA native materials on real
  OS builds.
- **Acceptance criteria:** Documented audit with fixes for blocking findings;
  all primary flows operable by keyboard and announced sensibly by screen
  readers; contrast meets target thresholds (or documented exceptions); solid
  mode and reduced motion verified; visual QA screenshots/notes recorded for
  each skin; [design.md](design.md) updated.

### 4.3 Index and performance evolution

- **Priority:** P2.
- **Current gap:** Cache index/transfer state/activity history use JSON files
  rewritten atomically under locks; large histories/roots rewrite whole files;
  staging and download hashing can repeat work; frontend polling adds load
  until events ship.
- **Scope:** Evaluate SQLite (or append-only journal) for cache index and
  transfer/activity history where scale warrants; reduce redundant hashing;
  add performance benchmarks for cache eviction, range reads, provider listing
  and transfers.
- **Acceptance criteria:** Benchmarks quantify current bottlenecks and
  improvements; migration from JSON state is safe/reversible or documented;
  crash-safety tests cover persistence changes; no regression in single-binary
  simplicity/data-root portability.

### 4.4 Cloud-scale and collaboration-adjacent capabilities

- **Priority:** P2 (post-1.0 candidates).
- **Current gap:** SkyFiles is single-user/local-first and explicitly does not
  implement shared team libraries, offline 720p proxy downloads, or concurrent
  editing sessions beyond leases.
- **Scope:** Evaluate explicit local offline proxy downloads, richer search
  indexing, shared-folder semantics, and cross-device conflict UX only with
  clear product demand and security review.
- **Acceptance criteria:** Each candidate gets its own design note, threat
  model, data-root impact analysis and acceptance tests before implementation;
  no violation of the local-only generated-artifact invariant.

## Cross-cutting release gates

Before declaring a stable 1.0:

1. Phase 0 verification items complete, including signed release dry run and
   live OAuth validation.
2. MPV/ffmpeg bundling decision and licensing resolved; media docs match
   shipped behavior.
3. Auto-start/tray and integration manifest wiring complete with uninstall
   replay tested on all OSes.
4. Security hardening pass complete (API error typing, keychain vault key,
   parser fuzzing, update signature verification if updater shipped).
5. Accessibility audit fixes complete for primary flows and design QA
   recorded per OS.
6. Roadmap/features/changelog/README reflect only shipped behavior, with
   platform-unverified items clearly labeled.
