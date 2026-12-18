# SkyFiles Architecture

This document captures the agreed design for SkyFiles: **every cloud, one sky —
unified cloud files and mounts**. It describes the process model, unified virtual
filesystem, provider contract, lease rules, cache classes and eviction, media
pipeline, data root, uninstaller, visual design, release model, roadmap, and
which parts are in the MVP versus planned.

SkyFiles is **one product** on three desktop platforms. A single Go engine is
shared by the Wails v3 desktop shell, the headless `skyfilesd` daemon/CLI, and
every mount backend. Surfaces are thin; behavior lives in the engine.

---

## 1. Components

```
+-----------------------------------------------------------------------+
|  Wails v3 desktop shell (main.go + embedded frontend/dist)            |
|    React + TypeScript UI, one layout, three skins                     |
|    Tray icon, window lifecycle, auto-start registration               |
+-------------------------------+---------------------------------------+
                                | loopback HTTP + per-run token
                                | (and scoped media-proxy tokens)
+-------------------------------v---------------------------------------+
|  skyfilesd daemon (headless, also the CLI)                            |
|    daemon HTTP API · runtime discovery (runtime/daemon.json)          |
|    +----------------+ +---------+ +--------+ +----------------------+ |
|    | Unified VFS    | | Leases  | | Cache  | | Media (ffmpeg, proxy)| |
|    | /<alias>/...   | | manager | | tiers  | | thumbnails, transcode| |
|    +-------+--------+ +---------+ +--------+ +----------------------+ |
|            | Provider contract                                         |
|    +-------v--------+ +--------+ +---------------+ +----------------+ |
|    | Local / NAS    | | Demo   | | WebDAV / S3*  | | OAuth clouds*  | |
|    +----------------+ +--------+ +---------------+ +----------------+ |
|    Mount manager: FUSE3 (Linux) · WinFsp (Windows) · macFUSE (macOS)  |
|                   WebDAV fallback on every platform                    |
+-------------------------------+---------------------------------------+
                                |
                     one data root per OS
   config/ · secrets/ · state/ · cache/ · staging/ · runtime/ · logs/ · tmp/ · updates/
```

Source packages in `internal/`:

| Package | Responsibility |
| --- | --- |
| `model` | Plain shared types (`Account`, `RemoteFile`, `Quota`, `MountRecord`, `LeaseInfo`, `CacheStats`, `StagingInfo`, `DaemonInfo`, OS integration entries), path normalization, kind classification, sentinel errors |
| `paths` | OS data-root resolution, standard subdirectories, private permissions, atomic writes, child-process environment redirection |
| `config` | Settings, accounts, favorites, recents, encrypted credential vault, OS integration manifest |
| `providers`, `providers/cloud` | Provider interface, registry/specs, factories; local, demo, WebDAV, S3-compatible, Google Drive, Dropbox and OneDrive implementations |
| `vfs` | Unified `/<alias>/...` virtual filesystem and root listing |
| `locks` | Cross-surface lease manager (read/write leases, subtree mutation checks) |
| `cache` | Hot/pinned/stream content cache, budgets, segmented LRU/2Q, thumbnail tier |
| `media` | Restricted ffmpeg invocation for the single 720p local preview tier (the loopback media proxy lives in `daemon`) |
| `ops` | Shared file operations used by UI, CLI, and mounts (copy, move, delete, upload, save) |
| `mount` | Native mount backends (FUSE3/WinFsp/macFUSE), WebDAV fallback, mount records |
| `daemon` | Loopback HTTP API, per-run token auth, runtime discovery, daemon lifecycle, ephemeral media streaming, browser OAuth flows |
| `appservice` | Wails-bound `Call(method, argsJSON)` bridge to the daemon, platform info, local-data cleanup |
| `uninstall` | Plan/execute cleanup modes, OS-integration replay, dirty-staging protection |
| `oauth` | OAuth 2.0 authorization-code + PKCE loopback flow and token refresh |

The desktop entry point is the repo-root Wails v3 app (`main.go`, embedding
`frontend/dist`); `cmd/skyfilesd` is the headless daemon and CLI. Build and
packaging configuration lives in `build/`, and the React + TypeScript UI lives
in `frontend/`.

---

## 2. Process model, tray, and daemon lifecycle

- **One daemon per user session.** The daemon listens on loopback only and writes
  `DaemonInfo` (URL, token, PID, start time, version) to
  `runtime/daemon.json`. Clients discover it from that file.
- **Desktop-managed startup.** If no healthy daemon is found, the desktop shell
  spawns `skyfilesd` (or the daemon entry embedded in the app) and waits for
  `runtime/daemon.json` to become usable. If a daemon is already running, the
  shell attaches to it.
- **Tray lifecycle.** Closing the main window hides to the system tray; the
  daemon keeps serving active mounts and leases while the window is closed. The
  tray menu exposes show/hide, mounts/status, and quit. Quitting the app asks the
  daemon to shut down cleanly: stop accepting operations, wait for/cancel active
  leases safely, unmount mounts, flush state, remove `runtime/daemon.json`.
- **Headless mode.** `skyfilesd serve` runs the same daemon without the shell, so
  CLI and scripted workflows are first-class. A stale `runtime/daemon.json` from
  a crashed process is detected by PID/health checks and replaced.
- **Single-user, local-only.** No network listener is bound to a non-loopback
  interface. Bind address, port, and token are per run.

**Status:** lifecycle, runtime discovery, loopback API, and tray integration are
MVP work in `cmd/skyfilesd`, `internal/daemon`, and the Wails shell. Exact
endpoint paths and CLI flags are being finalized; clients should treat them as
internal contracts shared with the frontend.

---

## 3. Daemon HTTP API and auth

- The daemon exposes a **loopback HTTP API** used by the desktop shell, the CLI,
  mounts/helpers, and internal services. The URL is chosen at startup and stored
  in `runtime/daemon.json` along with a random **per-run token**.
- Every API request must present the current run token (e.g., `Authorization:
  Bearer ...`). The token is regenerated on every daemon start, is never written
  to logs, and is scoped to that daemon run. File mode on `runtime/daemon.json`
  is owner-only (the runtime directory is created `0700`).
- The token is for daemon control/data APIs. UI media playback does **not**
  receive the daemon token; it goes through the dedicated local media proxy with
  scoped per-stream tokens (section 7).
- Requests are processed by the same engine services as the CLI; there is no
  privileged UI-only path around leases or cache policy.
- On clean shutdown the runtime file is removed. Clients tolerate a missing or
  stale file and retry discovery.

**Status:** MVP design target. The exact route list is owned by the daemon
implementation and may evolve without breaking the principle of a loopback-only,
per-run-token API.

---

## 4. Unified virtual filesystem (VFS)

- Layout is **`/<alias>/...`**: the virtual root `/` lists configured accounts as
  virtual folders; each account's provider-relative paths appear under its
  alias. Example: `/demo/Documents/Welcome.md`, `/nas/Photos/2026/`.
- Aliases are sanitized and unique per account. Provider-relative paths are
  POSIX-normalized (`model.NormalizePath`), reject `..` segments, and join via
  `model.JoinRemote`. Child names are validated for cross-platform safety.
- `RemoteFile` metadata is decorated with account ID, account name, provider ID,
  unified path, and a kind classification (`folder`, `image`, `video`, `audio`,
  `archive`, `pdf`, `code`, `text`, `file`) used for icons and preview decisions.
- The virtual root is read-only for mutations; operations that need a backing
  provider resolve the first path segment to an account alias.
- Listing a folder fetches metadata only — no file bodies are downloaded.
- Provider instances are lazily created from config + decrypted credentials and
  cached per account; account edits trigger a VFS reload/close.

**Implemented in current engine:** path model and normalization, error
sentinels, unified `Vfs` scaffolding, account resolution, root listing, and
decorated metadata. Provider calls and full operations are completed as the
engine lands.

---

## 5. Provider contract

Every backend implements the `Provider` interface in `internal/providers` and is
registered with a `ProviderSpec` (ID, display name, description, color, glyph,
config fields, optional OAuth metadata). The UI and CLI render account forms
dynamically from the spec; secret fields are stored only in the encrypted vault.

Required methods:

| Method | Purpose |
| --- | --- |
| `Test(ctx)` | Verify connectivity/credentials; return a short account label |
| `List(ctx, path)` | Direct children of a path (non-recursive) |
| `Stat(ctx, path)` | Metadata; root `/` must always exist |
| `ReadRange(ctx, path, offset, length)` | Bounded ranged read; must not over-read |
| `Upload(ctx, path, r, size, overwrite)` | Create or replace a file |
| `Mkdir(ctx, path)` | Create a directory |
| `Delete(ctx, path)` | Delete file or directory recursively |
| `Move(ctx, src, dst)` / `Copy(ctx, src, dst)` | Server-side or streamed move/copy |
| `Quota(ctx)` | Used/total quota where known |
| `Search(ctx, path, query, limit)` | Native search or `ErrNotSupported` (VFS bounded fallback walk) |
| `Close()` | Release resources |

Optional capability: `ThumbnailProvider` for providers that can supply a
short-lived provider preview image. Returned bytes are transient and are never
uploaded again; generated local thumbnails remain local.

Implementations return the `model` sentinel errors wrapped with `%w`
(`ErrNotFound`, `ErrAlreadyExists`, `ErrPermission`, `ErrLocked`, `ErrAuth`,
`ErrUnavailable`, etc.) so every surface handles failures uniformly.

**Provider status in this repository:**

- **Local or NAS folder** — implemented (`internal/providers/local.go`): root
  folder config, symlinks skipped on list, path traversal guarded, ranged reads,
  filesystem stat/quota.
- **Demo cloud** — implemented (`internal/providers/demo.go`): seeded workspace
  under the SkyFiles data root.
- **WebDAV** and **S3-compatible** — provider targets represented by the shared
  contract/onboarding model; verify availability in the build you are running.
- **OAuth consumer clouds** — planned (Google Drive, Dropbox, OneDrive, etc.);
  not promised by the MVP.

---

## 6. Mandatory cross-surface lease rules

Leases are owned by the daemon's lock manager, not by an individual surface.
The UI, every mount, CLI/API callers, background operations, and media helpers
all acquire leases through the same manager. A lease records account, path,
mode (`read` / `write`), surface, session ID, owner, acquisition/expiry times.

Rules (all mandatory):

1. **Read blocks foreign write and mutations.** A `read` lease on a file blocks
   writes and mutations (upload/overwrite/save, delete, rename, move, copy
   destination overwrite) from any *other* session/surface.
2. **Write allows foreign reads.** A `write` lease on a file permits concurrent
   `read` leases from other sessions/surfaces; the last committed content wins
   only through the normal save path, and writers are serialized against each
   other.
3. **Mutations check the subtree.** Delete, rename/move, and directory
   replacement check leases on the target path **and its descendants** (and on
   any descendant destination being overwritten). If a conflicting lease exists,
   the operation fails with `ErrLocked` / `LockedError` identifying the holder.
4. **Same-session temp + rename saves are allowed.** A session holding a read (or
   write) lease on a target may save by writing a temporary file/staging object
   and atomically renaming it over the target, as long as it does not conflict
   with leases held by *other* sessions. The rename is attributed to the saving
   session and re-checks foreign subtree leases.
5. **Dirty staging is never evicted.** Files in `staging/` are exempt from cache
   eviction, size-pressure cleanup, and automatic trash collection. They persist
   across restarts and are surfaced as recovery/staging entries until the owner
   saves, discards explicitly, or exports them. Uninstall preserves staging
   unless the user explicitly chooses to discard it.
6. **Leases are bounded and observable.** Leases have acquisition and expiry
   metadata; expired leases of dead sessions/processes are reaped, while live
   sessions renew/heartbeat. Lease conflicts return actionable holder info
   (surface, owner, path, mode) to the UI, mounts, and CLI.

**Status:** lease manager and enforcement across all surfaces are MVP
requirements in `internal/locks`, `internal/ops`, `internal/mount`, and
`internal/daemon`. The model types (`LeaseInfo`, `LockedError`, staging info)
exist; enforcement code is in progress.

---

## 7. On-demand virtual files and media pipeline

### On-demand behavior

- Folder listings and navigation fetch metadata only.
- Opening/previewing a file triggers ranged reads; full originals are fetched
  only for full-fidelity views and live transiently in the cache.
- SkyFiles does **not** automatically download entire videos to build previews.
- Mounts expose the VFS dynamically through the daemon; files appear on demand
  rather than being pre-materialized on disk.
- Native OS "Cloud Files" / File Provider integrations (Windows Cloud Files API,
  macOS File Provider extensions) are **future work**, not MVP. MVP native
  mounts are FUSE3/WinFsp/macFUSE, with WebDAV fallback.

### Thumbnails and local-only rule

- **One persistent 720p WebP thumbnail per file**, stored in `cache/thumbs/`
  under its own sub-budget (default 1 GiB).
- Thumbnails are generated locally from the original (or from provider-supplied
  transient thumbnails where available), never uploaded to any cloud provider.
- Generated artifacts — thumbnails, transcodes, proxy files, extracted metadata —
  never leave the machine and are never written back to remote accounts.
- **No cloud writes of generated artifacts** is a hard invariant.
- **No automatic full-video downloads**: previews rely on thumbnails, ranged
  reads, and local streaming/transcoding as needed.
- Optional future feature: an explicitly requested local **offline 720p proxy**
  download for offline viewing. Not in the MVP.

### ffmpeg

- SkyFiles bundles ffmpeg per platform for local probe, thumbnail extraction,
  and codec-compatibility transcoding.
- Invocation is restricted: fixed argument templates, no shell interpolation,
  local files only, no network use, and child process temp environment variables
  (`TMPDIR`, `TMP`, `TEMP`) redirected into the SkyFiles data root via
  `paths.ChildEnv` so nothing lands in the OS temp directory. Binaries are
  located by the app and verified (checksums in release builds).
- Live transcoding is **local only** and used only when a codec is not playable
  natively by the embedded WebView. It is not a cloud transcoding service and
  never writes outputs to a provider.

### Local media proxy

- Media playback in the UI flows through a **loopback media proxy** owned by the
  daemon, decoupled from the daemon control API token.
- The proxy uses an **ephemeral in-memory per-run key** (regenerated each run,
  never persisted) and issues **per-stream scoped tokens** limited to a specific
  file/stream/session and lifetime. The WebView never sees the daemon API token
  or long-lived credentials.
- The proxy streams ranged content from cache/provider, optionally piping
  through the local transcoder, and refuses paths outside the lease/session
  scope.
- Provider credentials never leave the daemon process.

**Status:** provider streaming, cache, thumbnail generation, ffmpeg packaging,
and media proxy are MVP components (in active development in `internal/cache`
and `internal/media`; current repo has the data-root/media dirs, media model
fields, and demo images). Offline 720p proxies and live-transcode refinements
are post-MVP.

---

## 8. Cache classes, budgets, and eviction

Cache lives inside the single data root (`cache/content`, `cache/thumbs`,
`cache/media`). Settings defaults (`internal/config`):

| Setting | Default | Meaning |
| --- | --- | --- |
| `cacheLimitBytes` | 10 GiB | Total content-cache budget |
| `thumbnailLimitBytes` | 1 GiB | Dedicated thumbnail sub-budget |
| `hotRetentionDays` | 14 | Age after which idle hot content may be evicted |
| `minFreeBytes` | 2 GiB | Minimum free space to preserve on the data volume |

Classes:

1. **Hot** — recently accessed/used content. Retained up to the 14-day hot
   retention window and managed by a **segmented LRU/2Q** policy inside the
   content budget: recency/frequency segmentation protects useful working sets
   from scan pollution and avoids evicting a newly re-used item before one-shot
   streams.
2. **Pinned** — files the user explicitly pins for fast/offline access. Never
   evicted by pressure or retention; removed only on explicit unpin/delete.
3. **Stream** — transient byte ranges and in-progress stream data used for
   playback/previews or ranged copies. Evicted first under pressure and bounded
   so streaming a huge video cannot starve pinned/hot content.
4. **Thumbnails** — persistent single 720p WebP thumbnail per file, accounted
   against the separate 1 GiB thumbnail sub-budget (evicted LRU within its
   budget, never against the content budget).
5. **Staging** — dirty edits awaiting save/upload. **Never evicted** by any
   policy, manual "clear cache" action, or uninstall default.

Eviction order under pressure (after reclaiming expired stream entries):

1. Expired/expired-idle **stream** data.
2. **Hot** entries beyond retention or segmented-LRU/2Q victims.
3. **Thumbnails** only within their own sub-budget when it is exceeded.
4. **Pinned** entries never automatically.
5. **Staging** and any paths with active leases are **never** evicted.

Additional invariants:

- Never evict content referenced by an active lease (`read` or `write`) or an
  in-flight operation.
- Respect `minFreeBytes` for the data volume; pressure cleanup runs before new
  large downloads when necessary.
- Full originals fetched for full views live transiently as stream/hot data and
  are bounded; they are not permanently retained unless pinned or recently hot.
- Clear-cache actions affect hot/stream/media/thumbnails as appropriate and leave
  pinned (unless explicitly chosen) and staging untouched.
- All deletions of cache artifacts are local only; they never trigger deletes on
  remote providers.

**Status:** budgets/defaults, `CacheStats` model, and directory layout exist in
the engine today; the segmented LRU/2Q eviction engine is an MVP deliverable
being implemented in `internal/cache`.

---

## 9. One data root

`internal/paths` centralizes every SkyFiles-owned location:

| OS | Root |
| --- | --- |
| Windows | `%LOCALAPPDATA%\SkyFiles` |
| macOS | `~/Library/Application Support/SkyFiles` |
| Linux | `${XDG_DATA_HOME:-~/.local/share}/skyfiles` |

Subdirectories (created with `0700`): `config`, `secrets`, `state`, `cache`
(with `content`, `thumbs`, `media`), `staging`, `runtime`, `logs`, `tmp`,
`updates`.

Rules:

- Every SkyFiles file — config, vault, caches, staging, runtime discovery, logs,
  temp files, downloaded updates — lives inside this root.
- Child processes (ffmpeg/helpers) get an environment whose temp directory
  variables point into `<root>/tmp`; `SKYFILES_HOME` is stripped for children.
- Atomic writes go through `paths` helpers with private permissions.
- `SKYFILES_HOME` overrides the root for tests and development only.
- Moving to a new machine/backup means copying one root; uninstall means removing
  one root (with explicit choice for config/secrets/staging).

---

## 10. Uninstaller manifest

SkyFiles records every external side effect it creates as an
`OSIntegrationEntry` (`kind`: registry, shortcut, login-item, desktop-entry,
credential; `location`; `detail`) in `config.json`'s `osIntegration` list. The
uninstaller (`internal/uninstall`, `skyfilesd uninstall`) executes cleanup in a
safe order and supports keeping or purging data.

Summary (full details in [UNINSTALL.md](UNINSTALL.md)):

1. Stop accepting operations, release leases, stop the daemon.
2. Unmount every mount (FUSE/WinFsp/WebDAV) and remove SkyFiles-created mount
   points.
3. Remove manifest-listed OS integrations.
4. Remove app binaries/package (or app bundle) via platform mechanism.
5. Clean cache/media/thumbs/tmp/logs/updates; handle staging with explicit user
   choice (preserve by default; never auto-delete dirty staging); optionally
   remove config, secrets, state, runtime, and root.
6. Never remove shared drivers/components: WinFsp, macFUSE, FUSE libraries,
   WebView2. Never touch remote provider data.

**Status:** manifest data model and root layout exist; uninstaller execution is
MVP work in progress.

---

## 11. Visual design

- **One layout, three skins.** The same information architecture, navigation,
  and components are used on every OS; only the surface material/theme differs.
- **macOS:** Liquid Glass via Wails `MacBackdropLiquidGlass` with the
  `private_mac_apis` build path.
- **Windows 11:** Mica window backdrop.
- **Linux:** Fluent-inspired CSS fallback with equivalent visual hierarchy.
- **Theming:** light, dark, and system themes (`Settings.Theme`); accessibility
  contrast and keyboard navigation; the default titlebar/window controls follow
  platform conventions.
- **Brand:** sky-blue/teal rounded-square icon with a white cloud and a layered
  files/mountain motif; no text. Generated by `scripts/generate_icon.py`.

**Status:** shell integration (Liquid Glass/Mica) depends on Wails v3 platform
backends and may be refined per OS; the Linux fallback is CSS-only. The UI is
being implemented in `frontend/` with screenshots in `docs/screenshots/`.

---

## 12. Release and distribution

- **Direct distribution through GitHub Releases only.** No Mac App Store, no
  Microsoft Store, no third-party store builds. Release artifacts are draft
  releases created by `.github/workflows/release.yml` on `v*` tags (and
  manually dispatchable).
- **Platform packages:** Linux `.deb` + AppImage + `.tar.gz`, Windows NSIS
  installer + `.zip`, macOS universal `.dmg` + `.zip`, plus headless `skyfilesd`
  archives for Linux/Windows/macOS.
- **Signing and notarization:** macOS Developer ID Application signing + Apple
  notarization/stapling; Windows Authenticode signing (certificate or Azure
  Trusted Signing) for the executable and installer; optional update-manifest
  signing key. CI conditions signing on repository secrets; release managers
  supply credentials out-of-band. Credentials are required for public production
  releases; unsigned builds remain draft/local only.
- **Integrity and metadata:** `SHA256SUMS`, SPDX SBOM, and an update manifest
  (`latest.json`) with per-asset SHA-256 hashes (optionally signed) accompany
  each release.
- **No auto-update in MVP:** the `latest.json` manifest and `updates/` directory
  prepare for a future signed updater; the MVP does not silently self-update.

See [RELEASING.md](RELEASING.md) for the exact workflow, artifact names, and
secrets.

---

## 13. Security model summary

- Loopback-only daemon with per-run bearer token in owner-only runtime file.
- Media proxy uses ephemeral in-memory per-run key and per-stream scoped tokens;
  daemon token never reaches the WebView.
- Credential vault encrypted with AES-GCM; vault key file and secrets directory
  are owner-only. This is at-rest protection tied to the local account, not a
  hardware-backed key store; OS keychain integration is a future option.
- Path traversal guards in `model`, `vfs`, and providers; local provider skips
  symlinks and rejects paths escaping its root.
- No generated media uploaded; no implicit full-video downloads; ffmpeg invoked
  locally with restricted args and temp dirs inside the data root.
- Lease enforcement prevents cross-surface write conflicts and protects open
  files and dirty staging.
- Release artifacts checksummed, SBOM'd, and platform-signed before publication.

---

## 14. Implementation status

| Area | Status |
| --- | --- |
| Desktop shell | Wails v3 app + embedded React/TS UI with native window material options (macOS Liquid Glass, Windows 11 Mica, Linux Fluent-style CSS), tray and hide-on-close, `AppService.Call` bridge. Native materials still need verification on real macOS/Windows hardware. |
| Daemon | `skyfilesd` headless daemon/CLI, loopback HTTP API with per-run token, runtime discovery, auto-start, ephemeral media streaming, browser OAuth polling. Tested end-to-end on Linux. |
| Unified VFS | `/<alias>/...` paths, account root listing, metadata decoration, lazy providers, bounded search fallback. |
| Providers | Local/NAS folder, Demo cloud, WebDAV/Nextcloud, S3-compatible (SigV4), Google Drive (OAuth), Dropbox (OAuth), OneDrive (OAuth). Tested against local fake servers; live-account verification with real OAuth clients still required for the three OAuth providers. |
| Mounts | FUSE via patched cgofuse (`skyfuse`; Linux `fuse3`), WebDAV fallback server, in-process mount manager. Linux FUSE and WebDAV tested end-to-end; Windows WinFsp/macFUSE builds need platform runners. |
| Leases | Cross-surface read/write lease manager, subtree rename/delete checks, temp+rename save support, dirty staging protection; enforced in `ops`, WebDAV and FUSE adapters. Covered by unit and daemon E2E tests. |
| Cache | Block range cache, hot/pinned/stream classes, 14-day hot retention, 10 GiB content + 1 GiB thumbnail budgets, min free space, segmented LRU/2Q, persistent single 720p local preview tier, pinning, staging recovery. |
| Media | Local 720p preview generation via restricted ffmpeg, provider thumbnail normalization, per-session ephemeral media proxy with idle/absolute expiry. Locally generated artifacts never reach provider write paths. |
| Data & uninstall | Single OS data root, AES-256-GCM credential vault with local 0600 key, integration manifest, `skyfilesd uninstall` modes and Settings danger-zone action with dirty-staging protection. OS keychain-backed key wrapping is a future hardening option. |
| Releases | CI + tag-driven release workflow (Linux AppImage/deb/tar + headless, Windows NSIS/zip + headless, macOS universal DMG/zip + headless, checksums, SBOM, optional signing hooks). Not yet executed on GitHub runners; signing credentials are maintainer-provided. |
| Planned | Signed in-app auto-updater, native Windows Cloud Files / macOS File Provider placeholder extensions, multipart/resumable cloud uploads, explicit local offline 720p proxies, in-app video playback polish, live OAuth provider verification on all OSes. |
