# SkyFiles Security

SkyFiles is a single-user, local-first desktop application and background
daemon. It does not run a remote service, does not provide cloud-hosted
storage, and communicates with storage providers directly from the user's
machine with the user's own credentials and OAuth client applications. This
document describes the trust model, implemented safeguards, and known gaps
honestly.

Related documents: [architecture.md](architecture.md),
[daemon-api.md](daemon-api.md), [transfers.md](transfers.md),
[media-playback.md](media-playback.md), [UNINSTALL.md](UNINSTALL.md),
[improvements.md](improvements.md).

## 1. Assets and trust boundaries

Protected assets:

- **Provider credentials**: S3 access/secret keys, WebDAV passwords/bearer
  tokens, OAuth client secrets and refresh tokens, stored encrypted in the
  local credential vault.
- **Daemon control**: the loopback HTTP API can read, write, move and delete
  files in connected accounts, change settings, mount drives and uninstall
  local data. Access requires the per-run bearer token.
- **Media access**: `/media/<token>` and `/transcode/<token>` can stream file
  contents and run ffmpeg within the daemon's restrictions; access requires a
  scoped memory-only token.
- **Local data**: configuration, favorites, recent paths, cache contents,
  thumbnails, staging (unsaved edits), transfer journals, downloaded files and
  temporary files under the data root.
- **Remote data integrity**: verified transfers, version/ETag conflict checks
  and lease enforcement protect user files from silent corruption, partial
  overwrites and cross-surface write conflicts.
- **Host integrity**: ffmpeg/ffprobe subprocesses, mount backend operations,
  uninstaller cleanup and the uninstall/OS-integration manifest.

Trust boundary: **the OS user account and its file permissions are the primary
security boundary.** SkyFiles does not claim to defend the data root against
other processes running as the same user, an administrator/root, malware with
user-level access, or a compromised OS. It does defend against:

- remote network attackers (no non-loopback listener; provider traffic is
  outbound HTTPS except when the user configures an http endpoint such as a
  local WebDAV/S3 test server);
- web pages in a browser attempting DNS rebinding or cross-origin access to the
  daemon (loopback-only binding, `Host` validation, bearer token not exposed to
  the browser, same-origin policy, no CORS headers, media-only capability URLs
  with no-store/no-referrer headers);
- accidental cross-application file conflicts (mandatory leases and conflict
  checks);
- silent transfer corruption (checksum verification and integrity failures);
- remote provider content (uninstall never deletes remote data; generated
  cache/thumbnail/transcode artifacts are never uploaded).

## 2. Loopback daemon and authentication

- **Loopback binding:** the daemon listens on `127.0.0.1:0` only, chosen at
  startup. WebDAV fallback mounts also bind `127.0.0.1:0`. There is no listener
  on a non-loopback interface.
- **Per-run bearer token:** `Server.Start` generates 32 random bytes via
  `crypto/rand` and hex-encodes them as the token. `POST /api/v1/call`
  requires `Authorization: Bearer <token>`; comparison uses
  `crypto/subtle.ConstantTimeCompare`. A missing/wrong token returns HTTP 401
  with code `auth`. The token is regenerated on every daemon start, never
  logged, and not written to provider configs.
- **Runtime discovery file:** `runtime/daemon.json` contains the URL, token,
  PID, start time and version. It is written atomically with mode `0600` inside
  a `0700` runtime directory under the data root. On shutdown it is removed
  only if it still matches this process PID and token.
- **Host header validation:** `/api/v1/call`, `/health`, `/media` and
  `/transcode` accept only `Host` values `127.0.0.1` or `localhost` (port
  optional). Non-loopback hosts receive 403/forbidden. This blocks DNS
  rebinding from browser contexts. Note the listener is IPv4-only and the
  check does not accept `[::1]`, while ffmpeg playback URL validation accepts
  `::1` in addition to `127.0.0.1`/`localhost`.
- **Request limits:** control calls are limited to 256 MiB request bodies via
  `http.MaxBytesReader`; read calls default to 4 MiB and cap at 64 MiB; the
  HTTP server sets a 10 second `ReadHeaderTimeout` and 90 second `IdleTimeout`;
  the WebDAV fallback sets a 10 second `ReadHeaderTimeout` and 2 second
  graceful shutdown before force-closing connections. Provider requests use
  per-client timeouts (for example 60 seconds for S3 HTTP clients).
- **Envelope behavior:** API errors return JSON envelopes with no stack
  traces. Request bodies are not logged. Media tokens are not logged; `/media`
  and `/transcode` errors return short plain-text messages.
- **Loopback transport caveat:** plain HTTP is used on loopback; no TLS. Any
  local process running as the same user can read the discovery file/token
  (same trust boundary as the data root) or read files from the vault if it has
  the key. A different local user without filesystem access cannot read mode
  `0600` files under the `0700` data root.

## 3. Credential vault

Implemented in `internal/config`:

- Secrets are grouped per account as a JSON map (for example S3
  `accessKey`/`secretKey`, WebDAV `password`/`token`, OAuth `refresh_token`,
  `client_secret`) and sealed with **AES-256-GCM**.
- A fresh random GCM nonce is generated for every seal; the account ID is used
  as additional authenticated data (AAD), binding ciphertext to its account
  entry. Nonce + sealed ciphertext are base64-encoded into `secrets/vault.enc`
  (mode `0600` inside a `0700` directory), written atomically.
- The 256-bit vault key is generated once with `crypto/rand` and stored
  base64-encoded in `secrets/vault.key` with mode `0600`. The key is not
  derived from a password and is not hardware-wrapped.
- Account `config` in `config.json` stores only non-secret fields (client IDs,
  endpoint URLs, buckets, prefixes, account type, non-secret metadata).
  Secrets are decrypted only when a provider instance is created or a provider
  operation needs them; provider credentials never cross the daemon API to the
  frontend or CLI.

Caveats and known gaps:

- **Local key caveat:** the encryption key lives inside the same data root next
  to the vault. The vault protects secrets at rest if `vault.enc` alone leaks
  (for example a partial backup or a copied cache directory) and protects
  against casual inspection, but anyone who can read the whole data root or
  run code as the same OS user can read both files and decrypt the vault. It
  is not a defense against account compromise.
- **No OS keychain/TPM wrapping yet:** macOS Keychain, Windows Credential
  Manager/DPAPI, and Linux Secret Service/libsecret wrapping are not
  implemented. The uninstall manifest already has a `credential` hook and
  Windows registry/credential removal stubs for a future keychain-backed build.
- **Crash/backup portability:** copying the data root copies the key, so a
  copied root keeps decrypting secrets; this is intentional for single-root
  backup/migration but should be treated as sensitive.

## 4. OAuth sign-in security

Implemented in `internal/oauth` and `internal/daemon/server.go`:

- **Authorization code + PKCE (S256):** the verifier is 48 random bytes
  URL-safe base64; the challenge is SHA-256 of the verifier base64url-encoded.
  The authorization URL includes `response_type=code`, `code_challenge`,
  `code_challenge_method=S256`, a 24-byte random `state`, requested scopes and
  provider-specific parameters (`access_type=offline&prompt=consent` for
  Google Drive with scope `https://www.googleapis.com/auth/drive`; Dropbox
  `token_access_type=offline`; OneDrive `Files.ReadWrite.All`, `offline_access`,
  `User.Read`).
- **Loopback callback:** the flow binds a temporary listener on
  `127.0.0.1:0`, handles only `/callback`, validates the `state` parameter
  before accepting a code, exchanges the code at the provider token endpoint
  with the verifier and redirect URI, and shuts the listener down when done or
  cancelled. A 5 minute flow timeout applies; callback HTML escapes provider
  error text with `html.EscapeString`.
- **Refresh token requirement:** SkyFiles requires a refresh token and refuses
  to store an account if the provider did not issue one, asking the user to
  revoke access and retry with consent. Refresh tokens (and client secrets)
  are stored in the encrypted vault; access tokens live in memory in the
  provider token source and are refreshed with a 60 second expiry margin,
  retaining the old refresh token when a provider does not rotate it.
- **BYO OAuth client:** SkyFiles ships no shared/provider-owned OAuth client
  ID or secret. The user configures their own desktop/public OAuth client in
  the provider console. The UI hides the internal `refresh_token` field in the
  Add cloud wizard and explains the BYO client model.
- **Browser launch:** the daemon starts `xdg-open` (Linux), `open` (macOS) or
  `rundll32 url.dll,FileProtocolHandler` (Windows) with the authorization URL
  as an argument, no shell. Launch failure is non-fatal; the URL is returned
  via `oauth.start`/the CLI so the user can open it manually.
- **Flow storage:** in-memory `oauthFlows` map keyed by random `oauth_<24 hex>`
  flow IDs; janitor expires entries after 15 minutes and closes unfinished
  listeners. Client secrets passed to `oauth.start` are held in memory for the
  duration of the flow and are not logged.
- **Live environment caveat:** OAuth providers are tested against local fake
  servers (authorization/refresh flow and resumable uploads), not live
  Google/Microsoft/Dropbox accounts in this environment. Users should verify
  scopes/consent screens and refresh behavior with their own OAuth clients.

## 5. Media tokens and ffmpeg/ffprobe restrictions

- Media URLs are capability URLs: 32 random bytes hex-encoded, bound in memory
  to one normalized path and optional session/surface, with a 3 minute idle
  TTL refreshed on access and a 4 hour absolute lifetime; expiry is enforced on
  request and by a 30 second janitor; tokens disappear on daemon shutdown and
  are not persisted or logged. Media responses send `Cache-Control: no-store`,
  `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`; transcode
  responses also send `X-SkyFiles-*` engine/quality headers.
- The daemon bearer token is **not** given to the webview/media element; only
  media URLs with scoped tokens are. `/media` and `/transcode` still reject
  non-loopback `Host` headers and open files through the engine's normal
  cache/lease path with surface `media`.
- **Input URL validation:** `ValidatePlaybackURL` requires `http`/`https`,
  rejects control characters, opaque URLs, userinfo, fragments, hosts
  containing `%`, and non-loopback hosts; allowed hosts are `127.0.0.1`,
  `localhost` and `::1`. `resolveLocalMediaPath` rejects URL schemes and any
  path that resolves (including symlinks via `filepath.EvalSymlinks`) outside
  the SkyFiles data root; `ProbeFile`/`TranscodeArgs` local paths must be inside
  the root. This prevents pointing ffprobe/ffmpeg at arbitrary network targets
  or local files outside the root.
- **No shell, fixed arguments:** ffprobe/ffmpeg are always executed with an
  argument slice; no shell interpolation is used. Transcode options validate
  numeric ranges (non-negative start, max height, bitrates; hardware allowlist
  `none/auto/videotoolbox/nvenc/qsv/amf/vaapi`; VAAPI device fixed to
  `/dev/dri/renderD128`). The daemon endpoint clamps `start` to
  `[0, 86400]`, maps `quality` to `480/720/1080/original`, and uses default
  bitrates and AAC 128 kbps stereo. Output is forced to H.264 + AAC fragmented
  MP4 or thumbnails; the daemon does not accept arbitrary ffmpeg arguments.
- **Process and temp restrictions:** media temp directories are created under
  `<data root>/tmp/media/`, cleaned after each call/process; `cmd.Dir` is that
  workdir (or `tmp` for probes/encoders); environments use `paths.ChildEnv`
  which drops inherited `TMPDIR`/`TMP`/`TEMP`/`SKYFILES_HOME` and sets temp
  variables to `<root>/tmp` and `SKYFILES_HOME=<root>` (so child temp files do
  not land in the OS temp directory). Thumbnails run with a 45 second timeout
  and concurrency semaphore of 2, fetch at most 64 MiB for images and 8 MiB
  probe for videos, truncate stderr handling, and never use `-y`-style
  unrestricted output paths (output is a fixed temp file or stdout).
  Transcode waits up to 5 seconds for process exit after cancellation; stderr
  is captured in an 8 KiB bounded buffer for error messages. Probes use 20
  second network/rw timeouts and a 45 second overall timeout.
- **Not an OS sandbox:** ffmpeg/ffprobe are restricted by arguments,
  validation, working directory, environment and timeouts, but they are not run
  inside seccomp, bubblewrap, AppContainer, a container, or with Landlock/
  AppArmor confinement. A malicious binary placed at the resolved tool path or
  a vulnerability in ffmpeg/ffprobe would run with the user's privileges.
- **Tool discovery caveat:** ffmpeg/ffprobe are resolved from
  `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`, next to the executable, then `PATH`.
  In development this requires trusting `PATH`. Release bundling and checksum
  verification of bundled media tools are not implemented yet; bundles should
  prefer app-owned binaries placed next to the executable over `PATH` and
  verify checksums before execution (see [roadmap.md](roadmap.md)).
- **Generated artifacts stay local:** thumbnails, transcodes, probe data and
  caches are never uploaded to providers. Provider thumbnail bytes are used
  only as transient local inputs and normalized into the local 720p tier.
- **Thumbnail/transcode limitation:** media token capability URLs have no
  explicit per-token revoke endpoint; they rely on expiry/janitor/restart.

## 6. Local files, paths and temp files

- All SkyFiles-owned files live under the OS data root: `config/`, `secrets/`,
  `state/`, `cache/{content,thumbs,media}/`, `staging/`, `runtime/`, `logs/`,
  `tmp/`, `updates/`, plus `demo/` for the demo provider. Directories are
  created `0700`; sensitive files use `0600` (`config.json`, vault files,
  `daemon.json`, staging parts, transfer journals/parts, logs are created via
  `0600` daemon log open; cache entries/thumbnails/parts are `0600` or
  atomic-write permissions as implemented; WebView cache lives under
  `cache/webview` on Windows and Linux WebKit cache env points at the root).
- **Atomic writes** (`paths.WriteFileAtomic`): temporary file inside
  `<root>/tmp` with random suffix, fsync, chmod, rename to target; on Windows
  rename fallback removes the existing target first (small non-atomic window).
- **Child process temp redirection:** `paths.ChildEnv` removes inherited temp
  variables and `SKYFILES_HOME`, strips secret-looking variables (names
  containing `SECRET`/`TOKEN`/`PASSWORD`/`CREDENTIAL`/`API_KEY`, `AWS_*` and
  non-allowlisted `SKYFILES_*`) so they never reach ffmpeg/helper children,
  then sets `TMPDIR`, `TMP`, `TEMP` to
  `<root>/tmp` and `SKYFILES_HOME` to `<root>`. `main.go` also sets
  `XDG_CACHE_HOME=<root>/cache` and `XDG_DATA_HOME=<root>` on Linux so WebKitGTK
  caches stay inside the root.
- **Path safety:** unified paths are normalized; child names reject `/`, `\`,
  NUL and `.`/`..`; local provider skips symlinks on listing and, for every
  operation, resolves the longest existing path ancestor with
  `filepath.EvalSymlinks` and checks containment inside the evaluated root,
  so a symlink inside a local/NAS root cannot be used to read, write, or
  delete files outside it (dangling symlinks are rejected); S3/WebDAV/cloud paths use
  segment escaping/encoding and reject path traversal segments. Local media
  paths are symlink-resolved and checked against the data root. Download
  destinations are intentionally user-chosen paths: the transfer manager
  expands `~`, creates the parent, and atomically publishes only verified
  content; journals and temporary parts remain inside the data root.
- **Staging IDs and upload session IDs:** validated to `[A-Za-z0-9_-]` max 128
  characters, and upload session journals verify their local path matches the
  deterministic session part path to prevent path confusion across restarts.
- **Download read-back and provider checksum trust:** remote size/checksum
  metadata comes from the provider API over HTTPS; SkyFiles compares every
  exposed checksum field and fails closed on mismatch, but cannot protect
  against a provider that lies about both data and checksum. For WebDAV/local
  downloads without provider checksums, verification is local SHA-256 + size
  and consistency with the recorded ETag; WebDAV uploads use read-back
  verification by default.

## 7. Lease safety and conflict handling

- Leases are mandatory at the engine layer; UI, FUSE, WebDAV, CLI, media and
  chunked upload paths all acquire/check through the same in-memory manager.
  They prevent two surfaces from overwriting or deleting a file that another
  surface has open, with subtree checks for directory delete/rename and
  destination checks for overwrite/copy.
- Read leases allow concurrent readers and block foreign writers; write leases
  allow foreign reads but block foreign writers; same-session mutations are
  allowed so temp+rename saves work.
- Lease conflicts return structured `LockedError` details; nothing destructive
  proceeds. UI disables destructive controls and explains the holder.
- Leases have a 15 minute TTL, are renewed on handle reads, and expire/reap
  stale entries; leases are in-memory and reset on daemon restart.
- Remote concurrent changes (from another device or the provider web UI) are
  detected by comparing the current remote ETag/version against the version
  recorded when a handle opened or a chunked session was created; mismatch
  returns `conflict` and keeps dirty staging intact. Providers without ETags
  fall back to a modified-time+size version token, which is weaker.
- Dirty staging is never evicted or auto-discarded; uninstall blocks
  destructive modes unless `--force` is explicit.

## 8. Uninstall manifest and cleanup safety

- The app records intended OS side effects in `config.json` `osIntegration`
  entries (`kind`: registry, shortcut, login-item, desktop-entry, credential;
  `location`; optional `detail`), deduplicated by `Store.RecordIntegration`.
  **Current build note:** the model, deduplication and replay are implemented
  and tested, but production code currently records no external integration
  entries (login-item/desktop-entry/registry creation is not wired yet), and
  `--force` is the only way to discard staging during uninstall.
- Cleanup per mode is described in [UNINSTALL.md](UNINSTALL.md):
  - `everything` removes the data root after stopping the daemon; it refuses
    if staging has unsaved edits unless `--force`.
  - `keep-settings` keeps `config/`, `secrets/`, `state/` and removes other
    root entries (also blocked by dirty staging unless `--force`).
  - `keep-data` only stops the daemon and removes recorded integration entries.
- Replay removes recorded registry values only under `HKCU\` and uses
  `registry.DeleteKey`/`DeleteValue` (no `HKLM`/elevation). File-based kinds
  (`shortcut`, `desktop-entry`, `login-item`, `startup`) call `os.Remove` on
  the recorded `location`; missing entries are ignored. Credential removal is
  a no-op hook because no credentials are stored in OS stores in this build.
- Safety validation (implemented): before any removal, the data root itself
  is validated — uninstall refuses filesystem roots, the home directory or
  any ancestor of it, very shallow paths, and system directories, so a
  misconfigured `SKYFILES_HOME` cannot aim `os.RemoveAll` at the whole home
  or OS. File-based integration entries are likewise validated before
  removal: only absolute paths to non-directory files with integration-like
  names/locations (`.desktop`, `.lnk`, `.plist`, autostart/applications
  directories, SkyFiles-named files) outside sensitive directories such as
  `~/.ssh` may be removed; anything else is refused and reported as a
  warning. Replay deletes nothing when validation fails.
- Never touched: remote provider data (no provider delete calls during
  uninstall), user files outside the data root, shared drivers/components
  (WinFsp, macFUSE/FUSE-T, FUSE, WebView2, system runtimes), and data kept by
  the chosen mode.

## 9. Release, supply chain and update security

- Distribution is direct GitHub Releases only. CI runs tests/builds; the
  release workflow produces packages, `SHA256SUMS`, an SPDX SBOM, and
  `latest.json` with optional detached signature `latest.json.sig` when
  `UPDATE_SIGNING_KEY` is configured. macOS signing/notarization and Windows
  Authenticode signing are conditional on maintainer-provided repository
  secrets; unsigned builds must not be published as production releases. See
  [RELEASING.md](RELEASING.md).
- **Known release gaps:** the release workflow has not yet been executed on
  GitHub runners in this repository; signing credentials are not present in the
  repo; there is **no in-app auto-updater yet**, so `latest.json` signing is
  not consumed/verified at runtime. Any future updater must verify the
  signature with an embedded public key, verify asset SHA-256 hashes, stage
  downloads under `<root>/updates/`, and never update silently without user
  consent.
- **Workflow/tool pinning (implemented):** all GitHub Actions are pinned to
  full commit SHAs, the Go `task` CLI is pinned by version, top-level
  workflow permissions are `contents: read` (write only on the publish
  job), `appimagetool` downloads are verified against pinned SHA-256 hashes,
  the johnvansickle ffmpeg tarball is verified against the publisher `.md5`,
  and the BtbN Windows ffmpeg zip against the publisher `checksums.sha256`.
  Caveats: `appimagetool` comes from a rolling "continuous" release, so its
  pinned hashes must be refreshed when upstream rebuilds it (packaging
  otherwise fails closed); the ffmpeg checks are publisher checksums from
  the same origin as the binaries (integrity, not an independent trust
  anchor), and bundled binaries are still not checksum-verified at runtime.
- **Dependencies and vendored code:** Go modules are pinned in `go.mod`/
  `go.sum`, npm dependencies in `frontend/package-lock.json`, and cgofuse is
  vendored with a documented Linux soname fallback patch in
  `third_party/cgofuse/SKYFILES_PATCH.md`. No automated vulnerability scanning
  or dependency-update workflow is configured yet.
- **Bundled media tools:** release installers and dev archives place
  ffmpeg/ffprobe beside the app best-effort, but the binaries are not yet
  checksum-verified at runtime and MPV is not bundled (see
  [media-playback.md](media-playback.md)); trust is still placed in the
  resolved binary on env/sibling/`PATH`. Planned hardening bundles verified
  binaries with checksums and attribution.

## 10. Known security gaps and hardening backlog

| Area | Current state | Recommended hardening |
| --- | --- | --- |
| Vault key protection | Local `0600` key file beside `secrets/vault.enc`; AES-256-GCM with nonce and account-ID AAD | Wrap key with OS keychain/DPAPI/Secret Service/TPM (macOS Keychain, Windows DPAPI/Credential Manager, libsecret) or require a user passphrase for export |
| Plaintext local data | Cache blocks, thumbnails, staging, download parts/temporary files, config/favorites/recent are plaintext on disk | Rely on OS full-disk encryption and account permissions; optional encrypted cache/staging if required |
| Update signing | `latest.json`/optional `.sig` produced, but no updater exists | Implement signed auto-updater with embedded public key, asset SHA-256 checks, staged `<root>/updates/` and user confirmation |
| Release execution | Workflow unproven on GitHub runners; no code signing secrets in repo | Run dry-run releases, verify signed/notarized artifacts, add dependency/vulnerability scanning and reproducible builds where practical |
| Media tool trust | Release/dev installers bundle ffmpeg best-effort (CI downloads now verified against publisher checksums / pinned tool hashes); no runtime checksum verification; tool resolution still honors env/adjacent/PATH; no OS sandbox | Bundle verified binaries adjacent to the app, ignore env/PATH overrides in release builds, verify checksums/signatures at runtime, consider OS sandboxing for ffmpeg |
| Media tokens | Capability URLs in memory, 3 min idle/4 h max; no per-token revoke API | Add explicit revoke on player close/navigation and bind tokens to surface where possible; keep short lifetimes |
| API error typing | `ErrIntegrity` maps to `internal`; settings validation errors map to `internal` | Add `integrity` and `invalid_request`/typed validation codes in `codeForError` and `APIError.Unwrap` |
| Uninstall manifest trust | Data root and integration locations are validated before removal (dangerous roots and non-integration/arbitrary paths refused); production does not record entries yet | Wire autostart/integration recording only through the validated helpers; consider per-OS allow-list directories |
| Loopback HTTP | Plain HTTP on 127.0.0.1 with bearer token in discovery file; same-user access assumed trusted | Keep loopback-only; consider OS peer credential checks if multi-user threat model changes; avoid ever binding non-loopback |
| Host validation | Accepts only `127.0.0.1`/`localhost`; IPv4 listener only | Document `localhost` DNS resolution behavior and keep strict Host/Origin checks; do not add CORS wildcard |
| Frontend/WebView hardening | Wails embedded frontend; no formal CSP/WebView security audit; no remote content rendering; file names rendered via React text nodes; OAuth callback HTML escaped | Audit CSP/WebView settings per OS, review URL/open-with handling, avoid injecting remote HTML, add security regression tests |
| Leases | In-memory, 15 min TTL, reset on restart; local only | Persist/renew critical leases if cross-restart guarantees are needed; rely on ETag/version conflict checks for remote concurrent edits |
| Testing | Unit/integration tests cover auth host/token behavior, path validation, media URL validation, locks, uninstall; no dedicated security test suite, fuzzing, or external audit | Add table-driven auth/host/enrollment tests, fuzz provider parsers (WebDAV XML/S3 XML/JSON) and URL validators, run a third-party security review before 1.0 |
| Dependency scanning | Lockfiles present, no automated CVE scan | Enable Dependabot/`govulncheck`/`npm audit` in CI |
| Auto-start/integration | Settings persisted; production recording not wired | Implement with explicit, validated OS registration entries so uninstaller can replay safely |
