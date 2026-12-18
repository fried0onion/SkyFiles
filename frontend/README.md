# SkyFiles — frontend

**Every cloud, one sky.** React 18 + TypeScript + Vite UI for SkyFiles: one layout with three native-feeling skins (macOS Liquid Glass, Windows 11 Fluent/Mica, Linux aurora Fluent), light + dark themes, and a rich in-memory mock backend so the app runs standalone in any browser.

## Run & build

```bash
cd frontend
npm install
npm run dev        # http://127.0.0.1:9245 (standalone browser demo with mock backend)
npm run build      # tsc --noEmit && vite build  → dist/
npm run preview    # serve the production build on http://127.0.0.1:4173
npm run typecheck  # tsc --noEmit
```

Requires Node 20+ (tested on Node 26). No CDN assets; the Inter variable font (latin subset, OFL) is bundled from `src/assets/fonts/`.

## Frontend tests

Headless Vitest unit tests (Node environment, no jsdom/browser) cover the
pure TypeScript helpers and the in-memory mock backend:

```bash
cd frontend
npm install
npm test             # vitest run
npm run test:watch   # vitest in watch mode
npx tsc --noEmit     # strict typecheck also covers the test files
npm run build        # tsc --noEmit && vite build (tests are not bundled)
```

What is covered:

- `src/lib/format.test.ts` — byte/speed/ETA/clock formatting and parsing,
  relative-date and elapsed-time helpers, and small string helpers,
  including zero, negative and invalid inputs.
- `src/api.test.ts` — the `fileKey`/`unifiedPath`/`parentPath`/`baseName`/
  `joinPath` path helpers (root and nested paths) and `ApiError`.
- `src/lib/platform.test.ts` — UI prefs storage, URL query overrides,
  Wails-host detection and user-agent platform mapping (with stubbed
  `localStorage`/`window`/`navigator`).
- `src/mock/mockApi.test.ts` — `MockSkyApi` behavior on a fresh instance per
  test (seeded accounts/listings, folder/rename/delete, metadata uploads,
  pin/favorite, transfer list/summary/history clearing, settings clamping,
  mount suggestions and lifecycle, account secrets handling, search/recent),
  driven deterministically with fake timers.

The Wails adapter module is mocked in suites that import `src/api.ts`, so no
desktop host or generated bindings are needed. See
[`docs/testing.md`](../docs/testing.md) for the full frontend and Go test
inventory.

## Previewing the platform skins

The root element carries `data-platform="macos|windows|linux"`, `data-theme="light|dark"` and `data-transparency="on|off"`. By default the skin follows the OS reported by Wails (or `navigator.userAgent` in the browser) and the theme follows the system preference (`prefers-color-scheme`).

In standalone browser runs and dev builds a small **Preview** panel appears at the bottom of the sidebar. It switches the skin, theme (Auto / Light / Dark) and transparency (Glass / Solid). It is hidden automatically when a Wails host is detected; force it with `?dev=1`, hide it with `?dev=0`.

Everything can also be forced through URL query parameters (great for design reviews and screenshots) — URL params win over stored preferences:

| Param | Values | Effect |
| --- | --- | --- |
| `platform` | `macos`, `windows`, `linux` | Forces the visual skin. |
| `theme` | `light`, `dark`, `system` | Forces the theme. |
| `transparency` | `on`, `off` | Glass chrome vs. solid high-contrast surfaces. |
| `dev` | `1`, `0` | Show/hide the dev-only Preview panel. |
| `view` | `mounts`, `favorites`, `recent`, `settings` | Opens a full page directly. |
| `account` + `path` | e.g. `account=acc-gdrive&path=/Photos` | Opens a folder in a specific cloud. |
| `file` | e.g. `file=/Photos/hero-banner.png` | Selects a file (opens the inspector with its preview). |
| `modal` | `addCloud`, `mount`, `uninstall` | Opens a dialog on load. |
| `palette` | `1` | Opens the command palette. |
| `inspector` | `0`, `1` | Forces the inspector closed/open. |

Examples:

```
/?platform=macos&theme=light&account=acc-gdrive&path=/Photos&file=/Photos/hero-banner.png
/?platform=windows&theme=dark&account=acc-s3&path=/Videos&file=/Videos/product-demo.mp4
/?platform=linux&theme=light&account=acc-dropbox&path=/Design%20Assets
/?platform=macos&theme=light&view=mounts
/?platform=windows&theme=light&modal=addCloud
```

Flipping the dev controls also updates `?platform=…&theme=…` via `history.replaceState`, so a reviewed URL can be copied and shared.

### Skin notes

- **macOS** — full-width glass titlebar with traffic-light spacing, glass sidebar under it, a floating mostly-opaque content card and a floating glass inspector over a soft sky/sunrise wallpaper inside the window. Pill selections, sheen highlights, 14–18px radii, SF-style font stack.
- **Windows** — Fluent/Mica: tinted, more solid title area and sidebar, 8px radii, Fluent blue accent, accent-bar navigation, and a 140px right inset in the toolbar with mock caption buttons (minimize / maximize / close to tray).
- **Linux** — same Fluent layout and geometry on an in-app sky/aurora gradient backdrop, slightly more opaque surfaces (no native blur assumed), Inter/system font stack.
- All skins support light + dark, `prefers-reduced-motion`, and transparency off (solid fallbacks via `--chrome-bg` / `--panel-bg` indirection in `src/styles/tokens.css`).

## What's in the demo

- **Sidebar**: All files, Favorites, Recent, Mounts, Transfers; connected clouds with provider glyphs and mount badges; Add cloud; Mount all; Settings; cache mini-meter; dev Preview panel.
- **Activity bar**: bottom-of-window live transfer summary with stacked active progress lines, aggregate upload/download bandwidth and a shortcut to the inspector Transfers tab.
- **Transfers inspector tab**: per-file active uploads/downloads (progress, speed, ETA, protocol, resumed/paused badges) plus persistent history with verification method, SHA-256 prefix, failure details, filters and clear history.
- **Files**: unified root with cloud cards, folder browsing (grid + list), breadcrumbs, sort (Name / Size / Modified / Kind), multi-select with ⌘/Ctrl-click and a selection bar, right-click context menu, drag-and-drop upload, simulated uploads, rename, delete, new folder, pin offline, favorites, copy path.
- **Lock leases**: `product-demo.mp4` is *Opened in mounted drive — read only*; `Brand Guidelines.pdf` is *Editing in SkyFiles*. Locked items (and their folder) pause editing, renaming, deleting, uploads and new folders, with a banner explaining why.
- **Inspector**: local 720p preview, Details / Activity / Transfers tabs, metadata, lock banner, Play / Open / Edit / Download / Pin / Copy path, multi-select summary, full-screen lightbox for images and an in-app video player modal.
- **Mounts**: active FUSE / WebDAV cards with live status, copy/open location, credentials for WebDAV, unmount, empty state, and the tray/`skyfilesd` explainer. New mount dialog picks a sensible scope, auto/FUSE/WebDAV mode and computed target, and blocks duplicate scopes.
- **Video playback**: in-app player with custom controls; Auto uses OS/WebView direct playback for compatible files and falls back to bundled ffmpeg in-app streaming transcode for unsupported codecs/containers. Settings exposes the video player engine selector; external players are never opened automatically (Open with default app remains an optional context-menu convenience).
- **Settings**: Appearance (theme, transparency, dev platform preview, video player engine), Storage & Cache (usage breakdown, limits, retention, thumbnails toggle, clear thumbnails / cached files / all), Mounting (base path, start at login, tray mode), About (version, data folder, author) and Danger zone with a destructive confirmation (removes cache, accounts, credentials, mounts, settings; leaves WinFsp/macFUSE and cloud files untouched).
- **Add Cloud**: two-step wizard for Google Drive, Dropbox, OneDrive, Amazon S3 & compatible, WebDAV / Nextcloud, Local or NAS folder, and Demo cloud, with fields rendered from `ProviderSpec.fields`. The mock keeps secrets only in tab memory.
- **Command palette** (`⌘K` / `Ctrl K`): quick actions, clouds, favorites and live file search; arrow keys, Enter, Esc. `⌘F` / `Ctrl F` focuses the toolbar search.

Deep links used for automation/screenshots are parsed once on boot in `src/state/store.tsx`.

## Architecture

```
src/
  api.ts                 Model + RPC types, SkyApi interface, selectApi()/api, path helpers
  wails.ts               Real desktop adapter (SkyApi → Wails AppService.Call JSON envelopes, chunked resumable uploads, media.info enrichment, transfer polling)
  mock/
    data.ts              Seed accounts, files, mounts, recents, cache stats, provider specs
    mockApi.ts           Stateful in-memory SkyApi implementation (MockSkyApi)
  lib/                   format, fileKind, platform (dev/URL prefs), cx
  state/store.tsx        React context: navigation history, selection, overlays, actions, toasts
  components/            Sidebar, Toolbar, FilesView, FileItems, Thumbnail, Inspector,
                         MountsPage, RecentView, SettingsPage, AddCloudModal, MountDialog,
                         Dialogs, CommandPalette, ContextMenu, Toasts, EmptyState, Modal, …
  styles/                tokens.css (themes/skins/controls), shell.css, files.css,
                         overlays.css, pages.css
  assets/fonts/          Bundled Inter variable (latin) + license
```

- **All mock data and logic live in `src/mock/`.** Everything else imports only from `src/api.ts` (`api`, `ApiError`, types, path helpers) and never from the mock module.
- `SkyApi` is a request/response facade: one payload object per call, plain JSON in and out, mirroring the Go `internal/model` naming (`accountId`, `isDir`, `modifiedAt`, `cacheLimitBytes`, `thumbnailLimitBytes`, …). Every call maps to a single `Call(method, payloadJson)` on the Wails side.
- **Swapping the backend** is one function: `selectApi()` at the bottom of `src/api.ts` currently returns `mockApi`. When the Wails bindings exist, return the Wails adapter there instead (keeping `mockApi` as the fallback when no host is present). `src/wails.ts` documents the bridge; if it has been replaced by the generated Wails adapter, only the selector needs to point at it.
- **Thumbnails**: the mock paints procedural inline-SVG artwork (photos, video posters, document covers, spreadsheets, code listings, folder art) keyed by `RemoteFile.preview`. When a real backend supplies `RemoteFile.thumbnailUrl` (a local 720p thumbnail from the daemon), `Thumbnail` renders that image instead.
- **Files needing real-backend enrichment**: the mock attaches `pinned`, `favorite`, `lock`, `preview`, and the folder record on `listDir` inline. A real adapter merges leases, pins, favorites and stat results into the same `RemoteFile` shape (the comments in `src/api.ts` mark these fields).
- **Provider IDs** used by the seed data and wizard: `gdrive`, `dropbox`, `onedrive`, `s3`, `webdav`, `local`, `demo` (align with the registry in `internal/providers` if the IDs differ).
- **No credentials are persisted**: `addAccount` drops secret fields before storing the non-secret `Config` in memory; nothing is written to `localStorage` except UI preview preferences (`skyfiles.ui.v1`: platform, theme, transparency).

## Screenshots

Final captures (1440×960) live in [`docs/screenshots/`](../docs/screenshots):

- `ui-macos-light.png` — macOS skin, light, Photos folder + inspector preview
- `ui-windows-dark.png` — Windows skin, dark, locked `product-demo.mp4` with read-only lease banner
- `ui-linux-light.png` — Linux skin, light, Design Assets folder with editing lock
- `ui-mounts.png`, `ui-add-cloud.png`, `ui-mount-dialog.png`
- `ui-all-files-macos.png`, `ui-settings-dark.png`, `ui-command-palette.png`, `ui-favorites-dark.png`, `ui-recent-light.png`

---

© 2026 fried0onion · SkyFiles 0.1.0 · Every cloud, one sky.
