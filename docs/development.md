# SkyFiles Development Guide

SkyFiles is a Go engine (`internal/`, `cmd/skyfilesd`) with a Wails v3 desktop
shell (`main.go`) hosting a React 18 + TypeScript + Vite frontend
(`frontend/`). This guide covers setup, toolchain versions, build tags,
formatting, testing commands, coding standards, contribution conventions and
checklists for providers, API methods and documentation.

Tests and CI details live in [testing.md](testing.md); release/packaging steps
in [RELEASING.md](RELEASING.md); architecture in
[architecture.md](architecture.md). Author and maintainer: fried0onion.

## 1. Repository layout

```text
main.go                    Wails v3 shell, tray, window materials, app lifecycle
cmd/skyfilesd/             Headless daemon + CLI (serve, start, stop, ls, get, put, mounts, transfers, uninstall...)
internal/
  model/                   Wire models, sentinel errors, path helpers, kind classification
  paths/                   OS data root, private dirs/files, atomic writes, child temp env
  config/                  Settings, accounts, favorites, recent, AES-256-GCM vault, integration manifest
  providers/               Provider contract + optional transfer/checksum/thumbnail contracts; local, demo, WebDAV, S3
  providers/cloud/         Google Drive, Dropbox, OneDrive (OAuth, resumable uploads, checksum verification)
  vfs/                     Unified /<alias>/... virtual filesystem, search fallback
  locks/                   Cross-surface mandatory lease manager
  cache/                   4 MiB range chunks, hot/pinned/stream classes, thumbnails, staging, budgets
  media/                   ffmpeg thumbnails, ffprobe probing, transcode args/stream, hardware encoder discovery
  ops/                     Engine combining VFS/locks/cache/media/activity/transfer; handles, pin, scopes
  transfer/                Resumable downloads, UploadStaged, chunked sessions, hashing helpers
  activity/                Active transfer progress/speed + persistent history
  mount/                   cgofuse FUSE backend (skyfuse), loopback WebDAV fallback, mount manager
  daemon/                  Loopback HTTP API, client, discovery/auto-start, media endpoints, OAuth flows
  debuglog/                Opt-in debug logging (env/build-tag enablement, redaction, rotation)
  appservice/              Wails-bound Service.Call bridge, platform info, app lifecycle, uninstall
  oauth/                   OAuth 2.0 PKCE loopback flow and refresh
  uninstall/               Plan/execute cleanup modes, dirty-staging protection, integration replay
frontend/
  src/api.ts               Shared TS types + SkyApi interface + adapter selection
  src/wails.ts             Real adapter using generated Wails binding + AppService.Call
  src/mock/                In-memory demo backend and seeded data
  src/components/          UI components (Sidebar, Toolbar, FilesView, Inspector, ActivityBar, TransfersPanel, VideoPlayer, ...)
  src/styles/              Design tokens and per-area CSS
  src/state/store.tsx      App context/actions/polling/settings/overlays
  index.html, vite.config.ts, package.json, tsconfig.json
third_party/cgofuse/       Patched cgofuse v1.6.0 (Linux libfuse3 soname fallback; see SKYFILES_PATCH.md)
build/                     Wails packaging config, platform task files, icons, installers
scripts/generate_icon.py   Brand icon generator
docs/                      This documentation set and screenshots
.github/workflows/         CI and tag-driven release workflows
Taskfile.yml, build/       Wails/Task build orchestration
```

## 2. Toolchain and prerequisites

| Tool / component | Version used / required | Notes |
| --- | --- | --- |
| Go | `go.mod` declares `go 1.26.0`; tested with Go 1.27.5; CI uses `1.27.x` | Go 1.26+ required by module and Wails v3 |
| Node.js / npm | Node 26 (CI `NODE_VERSION: "26"`, tested v26.15.1); frontend README notes Node 20+ | Node 26 recommended for parity with CI |
| Wails CLI | `v3.1.0` (`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`) | Wails v3 module pinned in `go.mod` |
| Task | `github.com/go-task/task/v3/cmd/task` | Used by Wails platform task files and `Taskfile.yml` |
| Frontend stack | React 18.3, TypeScript 5.7, Vite 6, lucide-react, `@wailsio/runtime` 3.1 | See `frontend/package.json` |
| Linux build deps | GTK4 dev (`libgtk-4-dev`), WebKitGTK 6.0 dev (`libwebkitgtk-6.0-dev`), `libfuse3-dev`, `fuse3`, `build-essential`, `pkg-config`, `libx11-dev` (CI), `libayatana-appindicator3-dev` (Wails tray on Linux per root README) | CI installs `build-essential pkg-config libx11-dev libgtk-4-dev libwebkitgtk-6.0-dev libfuse3-dev fuse3` |
| Linux runtime mount | FUSE3 + `fusermount3` (kernel FUSE) | WebDAV fallback works without FUSE |
| Windows mount | WinFsp (runtime + SDK/headers for `skyfuse` cgo builds) | Not verified in this Linux environment |
| macOS mount/material | macFUSE/FUSE-T for `skyfuse`; `private_mac_apis` tag for Liquid Glass transparency | Not verified in this Linux environment |
| ffmpeg / ffprobe | On `PATH` for development, or `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`, or next to the binary | Required for thumbnails, probing and in-app transcode; tests skip when absent; release installers and dev archives bundle them best-effort when a portable/platform build is available |
| Python 3 | For `scripts/generate_icon.py` and optional link checks | Icon generation uses Pillow/standard libs as scripted |

## 3. Setup and running

### Frontend standalone preview (mock backend)

```bash
cd frontend
npm install
npm run dev          # http://127.0.0.1:9245 (strict port)
# preview designed states with URL params, for example:
# http://127.0.0.1:9245/?platform=windows&theme=dark&view=mounts
npm run typecheck    # tsc --noEmit
npm run build        # tsc --noEmit && vite build -> frontend/dist
npm run preview      # http://127.0.0.1:4173
```

Useful frontend URL parameters (URL params win over stored prefs):

| Param | Values / effect |
| --- | --- |
| `platform` | `macos`, `windows`, `linux` |
| `theme` | `light`, `dark`, `system` |
| `transparency` | `on`, `off` (glass vs solid surfaces) |
| `dev` | `1`/`0` show/hide the dev Preview panel |
| `view` | `mounts`, `favorites`, `recent`, `settings` |
| `account` + `path` | Open a folder in a specific account |
| `file` | Select a file and open the inspector |
| `modal` | `addCloud`, `mount`, `uninstall` |
| `palette` | `1` opens the command palette |
| `inspector` | `0`/`1` closes/opens inspector |
| `mock` / `wails` | `1` forces mock or real adapter selection |

The dev Preview panel in the sidebar switches skin, theme and Glass/Solid
transparency; changes are stored in `localStorage` (`skyfiles.ui.v1`) and the
platform/theme are reflected in the URL via `history.replaceState`. In the
browser mock no credentials or file bytes leave the tab; procedural SVG art
simulates thumbnails and video playback is simulated and labeled "Demo
playback".

### Daemon and CLI

```bash
# Build skyfilesd with FUSE support (Linux):
go build -tags "skyfuse,fuse3" -o bin/skyfilesd ./cmd/skyfilesd

# Or without FUSE tags to exercise the WebDAV fallback:
go build -o bin/skyfilesd ./cmd/skyfilesd

./bin/skyfilesd help
./bin/skyfilesd status
./bin/skyfilesd accounts add demo --name "Demo cloud" --alias Demo
./bin/skyfilesd ls /Demo/Documents
./bin/skyfilesd put ./report.pdf /Demo/Documents/report.pdf
./bin/skyfilesd get /Demo/Photos/Sunrise.png ./Sunrise.png
./bin/skyfilesd transfers summary
./bin/skyfilesd mount --scope all --mode auto
./bin/skyfilesd stop
```

`skyfilesd` commands auto-start the daemon when needed via
`daemon.EnsureRunning`; the desktop shell does the same. Use an isolated data
root when testing manually:

```bash
export SKYFILES_HOME=/tmp/skyfiles-dev   # tests/development only
```

### Full desktop app (Wails v3)

```bash
# Prerequisites: Wails CLI, Task, platform build deps, frontend/bindings generated by Wails
EXTRA_TAGS="skyfuse,fuse3" wails3 build              # Linux (Wails output goes to bin/skyfiles)
EXTRA_TAGS="skyfuse" wails3 build                     # Windows (needs WinFsp headers for cgo)
EXTRA_TAGS="skyfuse,private_mac_apis" wails3 build    # macOS (Liquid Glass transparency; macFUSE headers for FUSE)
# Omit skyfuse/fuse3 to build with the WebDAV fallback only:
wails3 build
./bin/skyfiles
```

The Linux Taskfile/Wails build runs `go mod tidy`, builds the frontend, runs
`wails3 generate bindings`, generates icons/desktop files, and compiles with
`production` tags plus `EXTRA_TAGS` (and `CGO_ENABLED=1` unless using the
experimental `purego` Wails tag; SkyFiles cgo FUSE builds require CGO). The
generated Wails bindings directory (`frontend/bindings/github.com/...`) is
produced by that step; `frontend/src/wails.ts` imports the generated
`service.js` binding, so run a Wails build/binding generation before trying to
typecheck a fresh checkout that has no generated bindings.

Task shortcuts: `task build:daemon` builds `bin/skyfilesd` without tags;
`task dev` runs Wails dev mode with `./build/config.yml` on port 9245; platform
package tasks (`wails3 task linux:package`, `darwin:package:dmg`,
`windows:package`) provide local baselines, while the release workflow builds
complete native installers with `skyfilesd` and bundled ffmpeg/ffprobe (and the
portable `-debug` archives).

### Environment variables

| Variable | Purpose |
| --- | --- |
| `SKYFILES_HOME` | Override the data root for tests/development only. The desktop shell on Linux sets this for its WebKit/daemon children. |
| `SKYFILES_DAEMON_BIN` | Explicit path to the `skyfilesd` executable used by daemon auto-start. Default search: sibling of current executable, then `PATH`. |
| `SKYFILES_FFMPEG`, `SKYFILES_FFPROBE` | Override media tool paths. Precedence: env → executable directory → `PATH`. |
| `SKYFILES_START_PATH` | Optional initial Wails window path/query for diagnostics, for example `/?account=acc_x&path=/Photos`. |
| `SKYFILES_DEBUG` | Enables debug logging when truthy (`1`/`true`/`yes`/`on`); explicitly falsy (`0`/`false`/`no`/`off`) also silences `skydebug` builds. See [debugging.md](debugging.md). |
| `SKYFILES_DEBUG_STDERR` | Set to `0`/`false`/`no`/`off` to stop mirroring debug lines to stderr (file logging unaffected). |
| `TMPDIR`, `TMP`, `TEMP` | Replaced for child processes by `paths.ChildEnv` to `<data root>/tmp`; do not rely on OS temp for SkyFiles artifacts. |

## 4. Build tags

| Tag set | Platform | Effect |
| --- | --- | --- |
| `skyfuse,fuse3` | Linux | Compiles `internal/mount/fuse_cgofuse.go` against cgofuse with Linux FUSE3 headers; `fuse3` is passed in Wails/CI build tags (the required build tag in the source is `skyfuse`; `fuse3` is the build convention selecting FUSE3 headers/backend via cgofuse) |
| `skyfuse` | Windows | Compiles cgofuse/WinFsp backend; requires WinFsp SDK headers for cgo |
| `skyfuse,private_mac_apis` | macOS | FUSE via macFUSE/FUSE-T plus Wails `private_mac_apis` for transparent WKWebView over Liquid Glass |
| `private_mac_apis` | macOS | Wails transparent WKWebView path; official release workflow uses this without `skyfuse` so macOS falls back to WebDAV unless macFUSE headers are added on the runner |
| no `skyfuse` | Any | Compiles `fuse_stub.go`: explicit FUSE mounts return a clear "built without FUSE support; rebuild with -tags skyfuse (Linux also fuse3)" error; `auto` mode and WebDAV continue to work |
| `skydebug` | All | Debug builds: `internal/debuglog` defaults to enabled (unless `SKYFILES_DEBUG` is explicitly falsy); normal builds require `SKYFILES_DEBUG=1`. See [debugging.md](debugging.md) |
| `production` | All (added by Wails) | Wails/Task production build tag; do not pass it manually for plain Go builds |
| `server` | All (Wails optional) | Wails server-mode tag used by generic template tasks; not part of SkyFiles normal release flow |

`third_party/cgofuse` is a vendored fork wired through `replace
github.com/winfsp/cgofuse => ./third_party/cgofuse` in `go.mod`. Its documented
patch tries `libfuse3.so.3`, then `libfuse3.so.4`, then `libfuse3.so` so
Debian 13, which ships `libfuse3.so.4`, works without patching tarballs. Keep
patch notes in `third_party/cgofuse/SKYFILES_PATCH.md` if updating it.

## 5. Formatting and tooling

- Go: `gofmt -s -w` (standard formatting), `go vet ./...` where practical;
  `go test` with tags as needed. No repository-wide golangci-lint config is
  checked in; keep code idiomatic and follow the standards below.
- Frontend: `npm run typecheck` (`tsc --noEmit` with `strict`,
  `noUnusedLocals`, `noUnusedParameters`, `noFallthroughCasesInSwitch`),
  `npm run build` (typecheck + Vite build). Use TypeScript strictly; no
  ESLint/Prettier config is currently checked in, so match surrounding style
  (single quotes, 2-space indentation, semicolons, trailing commas in
  multiline calls).
- Tests: `go test ./...`; tagged tests `go test -tags "skyfuse,fuse3" ./...`;
  FUSE mount test optional/skipped when `/dev/fuse`/`fusermount3` is
  unavailable. See [testing.md](testing.md) for package inventory and manual
  matrix.
- Documentation lint: run a relative-link checker across `docs/**/*.md`
  (ignoring anchors and external URLs) before opening a docs PR. `go vet
  ./...`, `go test ./...`, `npm run build` are the expected local gates.

## 6. Coding standards

### Go

- **Package and API docs:** every package has a package doc comment; every
  exported type, constant, variable, function and method has a doc comment
  starting with its name. Document behavior, units, sentinel errors, ownership
  and concurrency where relevant. Refactor comments that merely restate code.
- **Errors:** return sentinel/model errors wrapped with `%w`
  (`fmt.Errorf("...: %w", model.ErrNotFound)`) so `errors.Is`/`errors.As` work
  across providers, engine, daemon and UI. Use `model.PathError` for path
  context and `LockedError` for lease conflicts; new error categories should
  be added to `internal/model/errors.go` and mapped in
  `internal/daemon/types.go` (`codeForError`/`APIError.Unwrap`) and the
  frontend adapter if they cross the API. Never swallow integrity failures:
  return a wrapped `model.ErrIntegrity`.
- **Comments explain why, not what.** Use comments to document invariants,
  crash-safety ordering, security reasoning (for example why temp files are
  inside the root, why journal writes follow fsync), contract requirements in
  interfaces, and non-obvious platform workarounds. Avoid redundant
  narration and commented-out code.
- **No emojis** in source, comments, docs, CLI output or commit messages.
  Keep prose plain and professional. **No TODOs** without a linked issue or
  concrete tracking context; prefer describing the limitation in
  [improvements.md](improvements.md)/comment if no issue exists.
- **Filesystem and security:** all SkyFiles-owned files go under
  `paths.Layout` via existing helpers or `WriteFileAtomic`; temp files never go
  to the OS temp dir; child processes use `paths.ChildEnv` and layouts. Never
  pass user data through a shell; validate inputs and stay within provider
  roots; never log credentials, tokens, query strings or secret-bearing URLs.
  Keep secrets in the config vault, never in plain config or logs.
- **Concurrency and contexts:** honor `context.Context` cancellation in loops
  and provider calls; return context errors unwrapped or wrapped consistently
  so retries can classify them; guard shared maps with mutexes; avoid holding
  locks across blocking provider/network I/O where possible; document locking
  expectations on exported types. Add tests for concurrency-sensitive paths.
- **Wire types:** JSON tags are part of the daemon/frontend contract. Update
  `docs/daemon-api.md`, `frontend/src/api.ts`, `frontend/src/wails.ts` and the
  mock backend together when shapes change. Keep time fields UTC.
- **Style:** standard Go formatting, early returns, small focused helpers,
  explicit error handling, table-driven tests with `t.TempDir()` and
  `SKYFILES_HOME`/layout isolation. `go vet` clean.

### TypeScript / React

- **Strict types:** keep `strict` and unused checks on. Avoid `any` and
  `new any`; prefer explicit interfaces, discriminated unions, `unknown` with
  narrowing, and `satisfies` where useful. Existing unavoidable
  window/runtime escapes are typed through narrow interfaces/casts (for
  example `selectApi()`); do not spread new `any`s.
- **API boundary:** components import types/helpers from `src/api.ts` and
  state from `src/state/store.tsx`; never import from `src/mock/` outside the
  mock/selector layer. `SkyApi` methods take one plain object payload and
  return plain JSON so they map 1:1 to `AppService.Call(method, JSON)`.
- **State and UI:** keep derived state memoized where appropriate; do not
  store secrets in frontend state/localStorage (the mock drops secrets; the
  real adapter sends them once and the daemon vault stores them). Use existing
  CSS tokens/variables and component patterns rather than hard-coded colors or
  new ad-hoc styles; preserve the three-skin layout and accessibility
  attributes (`aria-*`, roles, labels, focus-visible, reduced-motion, solid
  transparency fallback).
- **Comments for non-obvious logic:** explain intent and edge cases (timing,
  transcode seek offsets, polling/no-op comparison, Wails adapter caching,
  URL query syncing), not line-by-line mechanics. Keep components typed with
  explicit prop interfaces where non-trivial.
- **No emojis** in UI copy, comments, tests or documentation.
- **Accessibility:** new controls need labels, keyboard interaction, visible
  focus and disabled/blocked explanations consistent with existing components.
- **Honesty in UI copy:** do not present planned features as active. Demo/mock
  behavior is labeled; MPV stays explicitly conditional until the native host
  ships.

### General

- Do not introduce new external services, telemetry or network calls without
  an explicit product/security decision documented in `docs/security.md`.
- Do not commit generated binaries, data roots, secrets, screenshots not owned
  by the documentation process, or build artifacts.
- Keep dependencies minimal and pinned (`go.mod`/`go.sum`,
  `frontend/package-lock.json`). Document third-party patches.
- Brand/author attribution is **fried0onion** only. Do not add other authors
  or co-branding.

## 7. Commit and pull request conventions

- **Commits:** write concise imperative subject lines (for example "Add WebDAV
  bearer token auth", "Fix zero-byte download verification"), optionally with
  a scope prefix (`daemon:`, `frontend:`, `docs:`). The body should explain
  what changed and why, note behavior/format changes, platform limitations or
  follow-ups, and list tests run. Separate refactors from behavior changes.
  Do not add co-author or generated-by trailers unless the project explicitly
  adopts them; no emojis.
- **Pull requests:** describe the user-visible change, list the verification
  performed (commands and manual OS checks), call out platform-unverified
  behavior (for example Windows WinFsp or live OAuth), include screenshots or
  clips for visual changes, and update the relevant docs in `docs/` in the
  same PR. Link issues for deferred work instead of adding bare TODOs.
- **Review focus:** leases and destructive operations, integrity/error
  wrapping, path/temp/security boundaries, data-root cleanliness, API/JSON
  compatibility with frontend and mock, accessibility for UI changes, and
  whether docs/roadmap/improvements accurately reflect what is implemented.

## 8. Checklists

### Adding a provider

1. Implement `providers.Provider` in `internal/providers` (or
   `internal/providers/cloud` for OAuth clouds): `Test`, `List`, `Stat`,
   `ReadRange`, `Upload`, `Mkdir`, `Delete`, `Move`, `Copy`, `Quota`, `Search`,
   `Close`. Return wrapped model sentinels (`ErrNotFound`, `ErrAlreadyExists`,
   `ErrAuth`, `ErrUnavailable`, `ErrIntegrity`, ...). Validate paths and never
   read/write outside the provider root or leak credentials in errors/logs.
2. Implement optional capability interfaces when the upstream API supports
   them: `ChecksumProvider` (expose every checksum field the provider returns),
   `ResumableUploader` (follow the checkpoint/verification contract in
   `internal/providers/transfer.go`), `ThumbnailProvider` (transient preview
   bytes). For fallback-only providers, document that uploads are whole-file
   retried with read-back verification and downloads are sequential.
3. Register a `model.ProviderSpec`: stable ID, name, description, color,
   glyph, `OAuth` flag + `DocsURL` if applicable, and `FieldSpec`s with
   `Secret: true` for credentials and helpful placeholders/help/choices. The
   UI wizard, CLI `accounts` help and validation are driven from these specs.
4. Add OAuth endpoints/definitions if needed (`providers/cloud/oauthdefs.go`,
   daemon `finishOAuthFlow` provider switch, `oauth.start` expectations) and
   ensure refresh tokens are required and encrypted in the vault.
5. Add tests using local `httptest` fake servers covering auth, CRUD, ranged
   reads (including servers ignoring ranges), search fallback/errors, and
   resumable/checksum success/resume/expiry/integrity mismatch paths. Do not
   require live accounts.
6. Update the frontend `ProviderGlyph`/provider metadata if a new glyph is
   needed; document provider fields, limits, and test status in
   [features.md](features.md), [architecture.md](architecture.md) and (for
   unimplemented caveats) [roadmap.md](roadmap.md)/[improvements.md](improvements.md).
7. Verify no credentials are stored outside the vault, no generated artifacts
   are uploaded, and all temp files stay inside the data root.

### Adding or changing a daemon/API method

1. Implement the behavior in the engine (`internal/ops`, `internal/transfer`,
   etc.) with context handling, sentinel-wrapped errors and leases where file
   access is involved. Keep provider credentials inside the daemon.
2. Add a `dispatch` case in `internal/daemon/server.go` using `decodeArgs` and
   `surfaceOr`/`sessionOr` defaults. Use `APIErrorf` for input/validation
   failures and wrap sentinels for standard error codes; if adding a new error
   category, update `model/errors.go`, `daemon/types.go` (`codeForError` +
   `Unwrap`) and the frontend error-code map. `ErrIntegrity` already maps to
   the `integrity` code.
3. If the method is local to the desktop host, add it to
   `internal/appservice.Service.Call` instead, preserving the JSON envelope
   and `dirty_staging`/lock conventions.
4. Update the frontend contract: types and `SkyApi` in `frontend/src/api.ts`,
   implementation in `frontend/src/wails.ts`, mock parity where the UI preview
   depends on it, and store/component wiring. Update `frontend/src/wails.ts`
   error-code mapping if a new code is introduced.
5. Add/update CLI support in `cmd/skyfilesd/commands.go` (or
   `transfers.go`/`oauth.go`/`uninstall.go`) for user-facing operations.
6. Document request/response JSON and error codes in
   [daemon-api.md](daemon-api.md) (and [transfers.md](transfers.md) or
   [media-playback.md](media-playback.md) when relevant), update
   [features.md](features.md), and add tests in `internal/daemon/daemon_test.go`
   or package tests plus `internal/appservice/appservice_test.go` for local
   methods. Consider security implications (new file/exec/token surface) and
   update [security.md](security.md).

### Documentation changes

1. Keep each topic in its own file under `docs/` and add/link it from
   [docs/README.md](README.md). `docs/ARCHITECTURE.md` stays a pointer to
   [architecture.md](architecture.md); do not duplicate canonical content.
2. Write implemented behavior in the present tense; put planned work only in
   [roadmap.md](roadmap.md) and debt/improvements in
   [improvements.md](improvements.md). Mark tested versus platform-unverified
   behavior and do not present MPV as bundled, ffmpeg as bundled, or
   auto-start/tray options as fully wired when they are not.
3. Use relative links between docs and to repository files; verify every
   relative link resolves (anchors and external URLs ignored). No emojis.
   Keep author/brand fried0onion only.
4. Add user-visible behavior/API/settings/transfer/build changes to the
   `Unreleased` section of [changelog.md](changelog.md).
5. For screenshot changes, list actual files in
   [screenshots.md](screenshots.md) with descriptions and design-render versus
   live-build notes; do not edit binary images from documentation changes.
6. Update [UNINSTALL.md](UNINSTALL.md)/[RELEASING.md](RELEASING.md) if cleanup
   modes, flags, packaging, versioning or signing steps change, and run a
   link-check script over `docs/**/*.md` before finishing.

## 9. Debugging

Debug logging is opt-in: set `SKYFILES_DEBUG=1` for a normal binary, or build
with the `skydebug` tag to default to verbose logging (silence with
`SKYFILES_DEBUG=0`). Lines go to `<data root>/logs/debug.log` (rotated at
4 MiB with one backup; ~8 MiB total, bounded with `daemon.log` near 10 MiB)
and stderr (disable with `SKYFILES_DEBUG_STDERR=0`); the frontend
logs to the webview console with `?debug=1`. See [debugging.md](debugging.md)
for enablement, log locations, categories, redaction rules, and how to
collect logs for bug reports. Logging must never panic, leak secrets, or
prevent startup — see the `internal/debuglog` package documentation.
