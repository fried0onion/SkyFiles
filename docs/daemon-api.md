# SkyFiles Daemon HTTP API

`skyfilesd` exposes a local-only HTTP API used by the Wails app service, the
`skyfilesd` CLI, mounts and internal helpers. The daemon binds `127.0.0.1:0`
and authenticates every control/data call with a random per-run bearer token.
Media streaming uses separate scoped tokens on raw `/media` and `/transcode`
endpoints.

Related documents: [architecture.md](architecture.md),
[transfers.md](transfers.md), [media-playback.md](media-playback.md),
[security.md](security.md), [development.md](development.md).

> **Stability caveat:** this API is an internal contract shared by the bundled
> frontend, CLI and mount helpers in the same release, not a separately
> versioned public API. Paths, method names, argument names and response shapes
> may evolve without a compatibility guarantee. The endpoint paths are
> versioned under `/api/v1/call`, but individual methods do not carry schema
> versions. External scripts should prefer the `skyfilesd` CLI and expect to
> update alongside SkyFiles releases.

## 1. Discovery, authentication and transport

- **Discovery:** on start the daemon writes `runtime/daemon.json` (mode `0600`
  in a `0700` runtime directory inside the data root):
  ```json
  {
    "url": "http://127.0.0.1:43210",
    "token": "<64 hex characters>",
    "pid": 12345,
    "startedAt": "2026-12-18T12:00:00Z",
    "version": "0.1.0"
  }
  ```
  Clients read this file and probe `GET /health`. On clean shutdown the file
  is removed only if it still describes the stopping process/token. A stale
  file is ignored/removed by `daemon.EnsureRunning`, which spawns `skyfilesd
  serve` when no healthy daemon is reachable.
- **Token scope:** the token is regenerated on every daemon start from 32
  random bytes hex-encoded. It is valid for that run only, is never written to
  logs, and is sent as `Authorization: Bearer <token>`.
- **Host validation:** `/api/v1/call`, `/health`, `/media` and `/transcode`
  check the request `Host` and accept only `127.0.0.1` or `localhost` (port
  optional). Other hosts receive `403 forbidden` (or plain `forbidden` on raw
  endpoints). This mitigates DNS-rebinding attacks against the loopback
  listener.
- **HTTP status behavior:**
  - Wrong method on `/api/v1/call`: HTTP `405` with JSON error code `method`.
  - Invalid `Host`: HTTP `403` with JSON error code `forbidden`.
  - Missing/mismatched bearer token: HTTP `401` with JSON error code `auth`.
  - Body over 256 MiB (`maxBodyBytes`): HTTP `413` with `invalid_request`.
  - Other request/method errors: normally HTTP `200` with `{"ok": false, ...}`
    (clients must inspect the envelope). Malformed JSON returns HTTP `200` with
    `invalid_request` unless it is a max-body error.
  - Raw `/media` and `/transcode` use plain HTTP status codes and error text.
- **Loopback transport:** plain HTTP on `127.0.0.1`; no TLS. Other local
  processes running as the same user can reach the port, but lack the token
  (which is file-permission protected in `runtime/daemon.json`) and media
  tokens. Treat the data root and user account as the trust boundary.
- **Body limits:** control call bodies are capped at 256 MiB
  (`maxBodyBytes`). `handles.read`/`files.read` cap a single read at 64 MiB
  (default 4 MiB). `files.download` caps direct base64 downloads at 256 MiB.
  The daemon client also caps response reading at 256 MiB + 1 for API calls.

### Envelope

Request:

```json
{
  "method": "files.list",
  "args": { "path": "/Demo/Documents" }
}
```

Success:

```json
{
  "ok": true,
  "result": [ /* method-specific JSON */ ]
}
```

Failure:

```json
{
  "ok": false,
  "error": {
    "code": "locked",
    "message": "file is open in Mounted drive (FUSE): /Demo/Documents/a.txt",
    "locked": {
      "path": "/Demo/Documents/a.txt",
      "holder": "FUSE",
      "mode": "read",
      "surface": "fuse"
    }
  }
}
```

`locked` is present for lock conflicts and carries holder details when known.
`result` is omitted for `null`/empty results. Arguments are decoded as JSON;
an absent or `null` args value is treated as `{}` for most methods. Unknown
methods return code `unknown_method`.

### Error codes

| Code | Meaning | Typical source |
| --- | --- | --- |
| `locked` | Conflicting lease held by another session/surface; see `error.locked` | `model.LockedError` / `ErrLocked` |
| `not_found` | Path, account, mount, lease, upload session or OAuth flow not found | `ErrNotFound` |
| `already_exists` | Destination/account/folder already exists | `ErrAlreadyExists` |
| `not_dir` | Path is not a directory | `ErrNotDir` |
| `not_file` | Path is not a file (for example folder download/open/pin) | `ErrNotFile` |
| `dir_not_empty` | Directory operation requires empty directory | `ErrDirNotEmpty` |
| `permission` | Permission denied / write on read-only handle | `ErrPermission` |
| `not_supported` | Unsupported operation, disabled feature or provider capability | `ErrNotSupported` |
| `insufficient_storage` | Cache/pin/staging exceeds budget, free-space floor or file too large to pin | `ErrInsufficientStorage` |
| `conflict` | Remote version/ETag conflict, upload offset mismatch, in-flight duplicate, incomplete upload | `ErrConflict` |
| `invalid_path` | Invalid path/name/argument value | `ErrInvalidPath` |
| `auth` | Authentication failed (daemon token or provider auth) | `ErrAuth` / HTTP 401 |
| `unavailable` | Service/provider/daemon not available | `ErrUnavailable` |
| `canceled` | Context cancelled | `context.Canceled` |
| `timeout` | Context deadline exceeded | `context.DeadlineExceeded` |
| `internal` | Unclassified internal error | fallback |
| `invalid_request` | Bad JSON, missing/invalid arguments, bad base64, required field missing | `APIErrorf` / decode helpers |
| `method` | Wrong HTTP method on `/api/v1/call` | `handleCall` |
| `forbidden` | Invalid `Host` header | loopback host validation |
| `unknown_method` | Unrecognized method name | `dispatch` |
| `too_large` | `files.download` file exceeds 256 MiB direct-download cap | `filesDownload` |
| `oauth_failed` | OAuth flow finished with an error (user denied, no refresh token, etc.) | `oauth.poll` |
| `daemon_unavailable` | AppService could not reach/start the daemon | `appservice` envelope |
| `dirty_staging` | `uninstall.execute` blocked by unsaved staging (appservice response also carries top-level `staging`) | `uninstall` |
| `invalid_response` | Client-side: daemon returned non-envelope/unexpected HTTP response | `daemon.Client` |

`model.ErrIntegrity` maps to the dedicated `integrity` error code (and
`APIError.Unwrap` resolves it back to `model.ErrIntegrity`). Settings validation
errors raised outside an `APIError` still surface as `internal`, so callers
should show the message for those.

## 2. AppService-only methods

The frontend does not call the daemon HTTP API directly; it calls the
Wails-bound `AppService.Call(method, argsJSON)`, which returns the same
`{ok, result, error}` envelope as a JSON string. `internal/appservice` handles
these methods locally before forwarding anything else to the daemon:

| Method | Args | Result / notes |
| --- | --- | --- |
| `app.info` | `{}` | `{name, version, dataRoot, sessionId, platform}`. `sessionId` is an ephemeral `ui-<16 hex>` lease session ID; `platform` is `PlatformInfo`. |
| `app.quit` | `{}` | `{quitting: true}`; triggers the Wails quit callback asynchronously. |
| `app.restartDaemon` | `{}` | `{restarted: true}`; stops the daemon via discovery then ensures a new client/daemon is running. |
| `app.diagnostics` | `{}` | `app.info` fields plus `{logs, runtime}` directory paths. |
| `uninstall.plan` | `{mode?}` (`everything` default, `keep-settings`, `keep-data`) | Uninstall plan `{root, mode, items, totalBytes, reclaimBytes, staging, integration, warnings?}`. See [UNINSTALL.md](UNINSTALL.md). |
| `uninstall.execute` | `{mode?, force?}` | Uninstall result `{mode, freedBytes, removedRoot, removedItems, removedIntegration, warnings?}`; on dirty staging returns `{"ok":false,"error":{"code":"dirty_staging","message":"..."},"staging":[RecoveryFile...]}` and deletes nothing. |

`bootstrap` is forwarded to the daemon, then AppService adds `platform` and
`sessionId` to the result. All other method errors preserve the daemon error
code/message; AppService maps context/unavailable/not-found/not-supported/
locked/invalid-path errors and attaches lock details from daemon API errors.
Forwarded calls use a 10 minute timeout; daemon startup/restart uses up to 20
seconds (health check 3 seconds).

`PlatformInfo` fields: `os` (`macOS` | `Windows` | `Linux`), `skin` (`macos` |
`windows` | `linux`), `material` (`liquid-glass` | `mica` | `fluent`), plus
optional `osVersion`, `reducedMotion`, `reduceTransparen` (note the existing
JSON tag spelling) and `accentColor`. The current `PlatformInfo()` function
populates only `os`, `skin` and `material`.

## 3. Daemon methods by group

All methods below are called through `POST /api/v1/call`. Unless stated,
`surface` defaults to `"ui"` and `sessionId` defaults to `"ui-default"` in
daemon argument handling (engine helpers may use `"default"`).

### 3.1 Daemon, bootstrap and providers

| Method | Args | Result |
| --- | --- | --- |
| `daemon.status` | `{}` | `{version, pid, startedAt, dataRoot}` |
| `daemon.shutdown` | `{}` | `{stopping: true}`; schedules `Server.Stop` after ~150 ms (unmounts, stops HTTP/engine, removes runtime file) |
| `bootstrap` | `{}` | See below |
| `providers.list` | `{}` | `ProviderSpec[]`: `{id, name, description, color, glyph, fields: FieldSpec[], oauth?, docsUrl?}` |
| `accounts.list` | `{}` | `Account[]`: `{id, provider, name, alias, config, createdAt}` (non-secret config only) |
| `locks.list` | `{}` | `LeaseInfo[]`: `{id, accountId, path, mode, surface, sessionId, owner?, acquiredAt, expiresAt}` |

`bootstrap` result keys:

```json
{
  "version": "0.1.0",
  "dataRoot": "/home/user/.local/share/skyfiles",
  "accounts": [ /* Account[] */ ],
  "providerSpecs": [ /* ProviderSpec[] */ ],
  "settings": { /* Settings */ },
  "favorites": ["/Demo/Photos"],
  "recent": [ /* RecentEntry[] */ ],
  "mounts": [ /* MountRecord[] */ ],
  "cache": { /* CacheStats */ },
  "recovery": [ /* RecoveryFile[] */ ],
  "pinned": ["/Demo/Photos/Ocean.png"],
  "daemon": { "url": "http://127.0.0.1:...", "pid": 12345, "startedAt": "..." }
}
```

Through AppService, `bootstrap` additionally contains
`"platform": PlatformInfo` and `"sessionId": "ui-..."`. If cache stats fail
(rare), `cache` contains only `{root}` with zero values.

### 3.2 Accounts and OAuth

| Method | Args | Result |
| --- | --- | --- |
| `accounts.add` | `{provider, name, alias?, config?, credentials?}` | `Account` |
| `accounts.remove` | `{id}` | Removed `Account` |
| `oauth.start` | `{provider, name?, alias?, clientId, clientSecret?, accountType?}` | `{flowId, url}` |
| `oauth.poll` | `{flowId}` | `{status: "pending"}` or `{status: "complete", account: Account}` |
| `oauth.cancel` | `{flowId}` | `{ok: true}` |

`accounts.add` resolves the provider spec, fills values from `config` and
`credentials` (secret fields only read from `credentials`), applies defaults,
requires required fields (`invalid_request` with "<Label> is required"),
defaults the demo root to `<dataRoot>/demo`, stores non-secret config and
encrypts secrets, reloads the VFS, and runs `Test` with a 20 second timeout. On
provider/test failure the account and secrets are removed and the error is
returned (wrapped as "connection test failed: ..."). `alias` uniqueness is
enforced by the store. `accounts.remove` looks up by ID (or alias/name), unmounts
any mount scoped to that account (best-effort), removes account credentials and
local favorites/recent entries, and reloads the VFS.

`oauth.start` requires a provider with OAuth enabled (`gdrive`, `dropbox`,
`onedrive`) and a non-empty `clientId`; `name` defaults to the provider name.
It builds the provider OAuth definition (Google Drive scope `drive` with
offline consent; Dropbox offline access; OneDrive tenant based on
`accountType` default `common` with `Files.ReadWrite.All offline_access
User.Read`), begins a PKCE loopback flow on `127.0.0.1:0`, stores an in-memory
flow (janitor expires entries after 15 minutes), launches the system browser
best-effort, and returns the authorization URL so callers can open it manually.
The background flow waits up to 5 minutes, exchanges the code, requires a
refresh token, adds the account (provider-specific `client_id` / optional
`client_secret` / `account_type` config plus encrypted `refresh_token`), and
tests it. `oauth.poll` returns pending until finished, then removes the flow;
flow errors return `oauth_failed`, unknown/expired flows return `not_found`.
`oauth.cancel` closes the loopback listener and removes the flow.

### 3.3 Files, thumbnails and cache

| Method | Args | Result |
| --- | --- | --- |
| `files.list` | `{path?}` (default `/`) | `RemoteFile[]` (unified paths under `/<alias>/...`) |
| `files.stat` | `{path}` | `RemoteFile` |
| `files.search` | `{path? (default `/`), query, limit?}` | `RemoteFile[]` |
| `files.thumbnail` | `{path}` | `{data: base64, mimeType}` |
| `files.read` | `{path, offset?, length? (default 4 MiB, max 64 MiB), sessionId?}` | `{data: base64, offset, length, size, etag, file?}` |
| `files.download` | `{path, sessionId?}` | Base64 download envelope (see below) |
| `files.upload` | `{path, data: base64, overwrite? (default true), sessionId?, owner?}` | `RemoteFile` |
| `files.mkdir` | `{path, sessionId?, surface?}` | `{ok: true}` |
| `files.delete` | `{path, sessionId?, surface?}` | `{ok: true}` |
| `files.move` | `{src, dst, sessionId?, surface?}` | `{ok: true}` |
| `files.copy` | `{src, dst, sessionId?, surface?}` | `{ok: true}` |
| `files.pin` | `{path, sessionId?, surface?}` | `{ok: true}` |
| `files.unpin` | `{path, sessionId?, surface?}` | `{ok: true}` |
| `cache.stats` | `{}` | `CacheStats` |
| `cache.clear` | `{kind?}` (`all` default; `content`, `thumbs`, `all`) | `{ok: true}` |

Notes:

- `files.list` on `/` returns account folders (path `/<alias>`, kind `folder`,
  extra `accountRoot: "true"`, `provider`). Listing an account path lists
  provider children decorated with unified paths, account/provider metadata and
  kind. Listings do not download content.
- `files.read` opens a temporary read handle with surface `ui` and session
  `sessionOr(sessionId)` (`ui-default` when empty), reads up to length bytes,
  closes the handle, and includes the stat record as `file` when available.
  `length <= 0` becomes 4 MiB; values above 64 MiB return `invalid_request`
  ("length too large"); negative offsets/lengths return `invalid_path` from the
  engine.
- `files.upload` decodes base64 into memory, defaults overwrite to true and
  owner to `SkyFiles UI`, and calls `Engine.Upload` (write lease, staging,
  verified upload pipeline, hot cache promotion). Bodies are bounded by the
  256 MiB request cap; use `uploads.*` sessions for large files and resume.
- `files.mkdir/delete/move/copy` apply lease checks (subtree checks for delete
  and rename/move); `move`/`copy` across accounts stream recursively when the
  destination is new. `pin` hydrates a full blob as pinned (read lease held
  only during hydration, error if larger than content budget); `unpin`
  demotes it.
- `files.thumbnail` checks settings (`thumbnailsEnabled` and thumbnail budget;
  disabled returns `not_supported`), serves cached thumbnail bytes or generates
  one via provider thumbnail normalization / ffmpeg and stores it in the
  thumbnail tier. Returns base64 bytes and MIME type (`image/webp`,
  `image/jpeg`, etc.).
- `cache.clear` removes cached content/thumbs/all while preserving pinned
  entries and staging. `kind` is passed through to `cache.Clear(kind)`.

`files.download` result:

```json
{
  "path": "/Demo/Documents/report.pdf",
  "name": "report.pdf",
  "mimeType": "application/pdf",
  "size": 12345,
  "sha256": "lowercase-hex",
  "verified": true,
  "verification": "sha256+size",
  "resumed": false,
  "data": "<base64 bytes>"
}
```

This compatibility path rejects directories (`not_file`), rejects files over
256 MiB (`too_large` with guidance to use mounts or `skyfilesd get`), spools
through `DownloadToFile` into `tmp/spool/dl-*.bin` (removed after reading), and
returns the bytes inline. It is not resumable over HTTP; use
`transfers.download` or mounts for larger files. `files.read` likewise uses
base64 JSON and is intended for previews/small ranges.

### 3.4 Transfers and chunked uploads

Full protocol details and wire shapes are in [transfers.md](transfers.md).
Summary:

| Method | Args | Result |
| --- | --- | --- |
| `transfers.list` | `{limit?}` (default 200 when <=0) | `TransferRecord[]` |
| `transfers.summary` | `{}` | `TransferSummary` |
| `transfers.clearHistory` | `{}` | `{ok: true}` |
| `transfers.download` | `{path, destination, surface?, sessionId?}` | `DownloadResult` (`destination`, `size`, `sha256`, `md5`, `sha1`, `verified`, `verification`, `resumed`, `bytesFetched`) |
| `uploads.create` | `{path, size, overwrite, sha256?, surface?, sessionId?, owner?}` | `UploadSession` |
| `uploads.append` | `{id, offset, data: base64, sha256?}` | Updated `UploadSession` |
| `uploads.finish` | `{id, surface?, sessionId?, owner?}` | `{file: RemoteFile, sha256, verified, verification, resumed, resumable}` |
| `uploads.abort` | `{id}` | `{ok: true}` |
| `uploads.list` | `{}` | Pending `UploadSession[]` newest first |
| `uploads.uploadLocal` | `{localPath, path, overwrite, surface?, sessionId?, owner?}` | `{file, sha256, verified, verification, resumed, resumable, bytesFetched}` |

`UploadSession` JSON:

```json
{
  "id": "upl_0123456789abcdef01234567",
  "accountId": "acc_...",
  "remotePath": "/Documents/report.pdf",
  "localPath": "<data root>/staging/uploads/upl_....part",
  "size": 12345,
  "received": 4096,
  "overwrite": true,
  "sha256": "expected-or-empty-hex",
  "createdAt": "...",
  "updatedAt": "...",
  "state": "staging"
}
```

`transfers.download` resolves the unified path, acquires a read lease,
records activity with protocol `resumable-range`, runs the verified resumable
download to `destination` (supports `~/` expansion and relative paths resolved
against the daemon working directory/absolute clean path), and returns the
result. On cancellation activity is marked canceled; other errors fail it.
`uploads.append` rejects offsets that do not equal `received` with `conflict`
and base64 that does not decode with `invalid_request`; chunk SHA-256 mismatches
return `internal`-wrapped integrity errors until the integrity code gap above
is fixed (message describes mismatch). `uploads.finish` requires all declared
bytes received (`conflict` otherwise).

### 3.5 Open file handles and leases

| Method | Args | Result |
| --- | --- | --- |
| `handles.open` | `{path, mode?, surface?, sessionId?, owner?}` | Handle DTO |
| `handles.read` | `{id, offset?, length?}` (length default 4 MiB, max 64 MiB) | `{data: base64, length}` |
| `handles.write` | `{id, offset, data: base64}` | `{written}` |
| `handles.truncate` | `{id, size}` | `{ok: true}` |
| `handles.flush` | `{id}` | `{ok: true}` |
| `handles.close` | `{id}` | `{ok: true}` |
| `handles.abort` | `{id}` | `{ok: true}` |

`handles.open` modes: omitted/`r`/`read` opens an existing file for reading;
`w`/`write` opens an existing file for writing (hydrates a staging copy and
holds a write lease; a foreign lock returns `locked`); `create` creates or
truncates a new write handle with an empty staging file marked dirty
(`already_exists` if the path is a directory or parent missing errors
propagate). Other modes return `invalid_request`. Defaults: surface `ui`,
session `ui-default`, owner `SkyFiles UI`. `handles.read` caps length at
64 MiB (`invalid_request`) and defaults to 4 MiB; reads on write handles read
staged content. `handles.write` writes at arbitrary offsets (staging grows as
needed) and marks the handle dirty. `handles.truncate` resizes staged content
(write handles only; read handles get `permission`). No `handles.list` method is
exposed by the daemon API; leases are observable via `locks.list`.

Handle DTO:

```json
{
  "id": "h_0123456789abcdef01234567",
  "path": "/Demo/Documents/notes.md",
  "accountId": "acc_...",
  "mode": "w",
  "size": 128,
  "version": "etag-or-version-token",
  "etag": "remote-etag",
  "leaseId": "lease-id",
  "dirty": true
}
```

Semantics:

- `handles.flush` syncs and closes the staging file, checks the current remote
  version/ETag against the opened version (`conflict` if changed), uploads via
  `UploadStaged` with the opened ETag precondition (recording an upload
  activity), promotes the staging file into the hot cache for the new version,
  drops the old cached version, updates handle ETag/version/size and clears
  `dirty`. If upload fails, staging stays dirty and the handle/lease stay
  alive. Flushing a clean handle is a no-op success.
- `handles.close` flushes a dirty write handle first; if flush fails the close
  fails and the handle/lease remain for retry. On success (or read/clean
  handles) it closes the staging file, discards staging, releases the lease
  and removes the handle.
- `handles.abort` closes staging without uploading, discards staging, releases
  the lease and removes the handle.
- `locks.list` shows active leases from all surfaces including handle leases,
  media stream leases, mount sessions and chunked upload sessions.

### 3.6 Favorites, recent and settings

| Method | Args | Result |
| --- | --- | --- |
| `favorites.list` | `{}` | `string[]` unified paths |
| `favorites.add` | `{path}` | `{changed, favorites}` |
| `favorites.remove` | `{path}` | `{changed, favorites}` |
| `recent.list` | `{}` | `RecentEntry[]` newest first |
| `recent.add` | `{path, accountId?, name?, action?}` (action default `opened`) | `{ok: true}` |
| `recent.clear` | `{}` | `{ok: true}` |
| `settings.get` | `{}` | `Settings` |
| `settings.save` | `{settings: Settings}` | Saved `Settings` |

`RecentEntry`: `{path, accountId, name, action, at}`. Recent entries are
deduplicated by account/path and stored locally. `favorites.add/remove`
normalize paths and return the full updated favorites array plus whether it
changed.

`Settings` JSON fields and defaults:

```json
{
  "cacheLimitBytes": 10737418240,
  "thumbnailLimitBytes": 1073741824,
  "hotRetentionDays": 14,
  "minFreeBytes": 2147483648,
  "mountBase": "/home/user/SkyFiles",
  "theme": "system",
  "autoStart": false,
  "thumbnailsEnabled": true,
  "reduceTransparency": false,
  "mountOnlyTray": true,
  "videoPlayerEngine": "auto"
}
```

`settings.save` validates: cache limit > 0; thumbnail limit >= 0 and <= total
cache limit; hot retention [0, 3650]; min free space >= 0; non-empty mount
base; theme `system|light|dark` (empty becomes `system`); video player engine
`auto|mpv|transcode` (empty becomes `auto`). On success it persists and reloads
the VFS/cache limits. Validation failures currently come from plain errors (not
sentinel errors), so they surface with code `internal` and a descriptive
message (another candidate for typed errors in
[improvements.md](improvements.md)).

### 3.7 Staging and mounts

| Method | Args | Result |
| --- | --- | --- |
| `staging.list` | `{}` | `RecoveryFile[]` (`{path, size, modifiedAt, stagingId}`) newest first |
| `staging.discard` | `{id}` | `{ok: true}` |
| `mounts.list` | `{}` | `MountRecord[]` |
| `mounts.mount` | `{scope? (default "all"), mode? (default "auto"), target?}` | `MountRecord` |
| `mounts.unmount` | `{id?, location?}` | `{ok: true}` |

`staging.list` maps dirty staging entries from the cache to unified VFS paths
(using current account aliases; unknown accounts use best-effort `/?/...`
synthetic paths). `staging.discard` deletes the staged part and metadata for the
given staging ID; unknown IDs are a no-op.

`mounts.mount` modes are `auto`, `fuse`, `webdav`. `auto` uses FUSE when
available else falls back to WebDAV; explicit `fuse` in a build without the
`skyfuse` tag returns an error from the FUSE stub. For FUSE, `target` is an
optional mountpoint override; otherwise a path under `settings.mountBase` is
derived. For WebDAV, `target` is ignored and the server binds `127.0.0.1:0`.
`MountRecord`:

```json
{
  "id": "mnt_0123456789abcdef",
  "scope": "all",
  "scopeName": "All clouds",
  "mode": "webdav",
  "location": "http://127.0.0.1:43000",
  "pid": 12345,
  "username": "skyfiles",
  "token": "random-per-mount-token",
  "startedAt": "...",
  "status": "mounted"
}
```

`mounts.unmount` matches by `id` or exact/canonical `location`; missing matches
return `not_found`. Mounts live only for the daemon lifetime and are unmounted
during shutdown. Mounting requires the engine's mount manager; if unavailable
returns `unavailable`.

### 3.8 Media methods

| Method | Args | Result |
| --- | --- | --- |
| `media.url` | `{path, sessionId?, surface?}` | `{url, expiresAt}` |
| `media.info` | `{path, sessionId?, surface?}` | `{path, mediaUrl, transcodeUrl, playback: PlaybackInfo, engine, expiresAt, hwEncoders}` |

`media.url` creates a token for the normalized path without checking file
existence or probing, and returns the direct `/media/<token>` URL and absolute
expiry timestamp. `media.info` validates the path is not `/`, stats it, creates
a token, probes with ffprobe using a 45 second timeout, applies extension
fallbacks if probing fails, and returns both URLs, playback metadata, the
configured engine string, expiry and the H.264 encoder list reported by ffmpeg
(possibly `null`). Both issue tokens with 3 minute idle TTL refreshed on access
and 4 hour absolute lifetime; tokens are memory-only and cleared on daemon
shutdown.

Raw media endpoints are described in [media-playback.md](media-playback.md):
`GET|HEAD /media/<token>` supports byte ranges and cache-backed streaming;
`GET|HEAD /transcode/<token>?start=<sec>&quality=<480|720|1080|original>&hw=
<auto|none|videotoolbox|nvenc|qsv|amf|vaapi>` streams fragmented MP4 from
ffmpeg. They check loopback `Host`, require the path token in the URL (no plain
error text leaks tokens), and use `Cache-Control: no-store`.

### 3.9 Data shapes quick reference

`RemoteFile`:

```json
{
  "name": "Sunrise.png",
  "path": "/Demo/Photos/Sunrise.png",
  "isDir": false,
  "size": 12345,
  "modifiedAt": "2026-12-18T12:00:00Z",
  "createdAt": "2026-12-18T12:00:00Z",
  "mimeType": "image/png",
  "etag": "...",
  "kind": "image",
  "accountId": "acc_...",
  "accountName": "Demo cloud",
  "provider": "demo",
  "extra": {}
}
```

Note: the unified path is stored in `RemoteFile.Path` by the VFS; the frontend
adapter also tracks account-relative paths for its own API.

`CacheStats`: `{root, cacheLimitBytes, thumbnailLimitBytes, contentBytes,
hotBytes, pinnedBytes, streamBytes, thumbnailBytes, stagingBytes, totalBytes,
freeBytes, thumbnailCount, contentEntryCount, pinnedCount}`.

`LeaseInfo`: `{id, accountId, path, mode, surface, sessionId, owner?, acquiredAt,
expiresAt}` where mode is `read` or `write`.

`TransferRecord`/`TransferSummary`/`UploadSession` and activity semantics are in
[transfers.md](transfers.md). `Account`: `{id, provider, name, alias, config,
createdAt}` with secrets excluded. `ProviderSpec` and `FieldSpec` are defined in
`internal/model/model.go`; field types are `text`, `secret`, `path`, `url`,
`choice`, `info` and secret fields carry both `type: "secret"` and
`secret: true` in provider definitions.

## 4. Client usage example

```bash
# Read daemon discovery and call a method with curl (development/debug only).
URL=$(python3 -c 'import json,os;f=os.path.expanduser("~/.local/share/skyfiles/runtime/daemon.json");print(json.load(open(f))["url"])')
TOKEN=$(python3 -c 'import json,os;f=os.path.expanduser("~/.local/share/skyfiles/runtime/daemon.json");print(json.load(open(f))["token"])')

curl -sS -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"method":"files.list","args":{"path":"/Demo"}}' "$URL/api/v1/call"
```

Do not hard-code paths or tokens across runs; the URL port and token change
whenever the daemon restarts. Prefer `skyfilesd status`, `skyfilesd ls`, etc.,
which handle discovery, auto-start and token framing.
