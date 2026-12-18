# SkyFiles Design System and UX

SkyFiles uses **one layout and one information architecture on every
platform**, with platform-native material and typography tokens producing three
visual skins: macOS Liquid Glass, Windows Fluent/Mica and Linux Fluent-style
over a sky-aurora backdrop. Light and dark themes are supported for all skins.
The visual language is **glass chrome, calm content**: navigation, toolbars and
overlays may carry translucent material, while file grids, lists, metadata and
previews sit on quiet, readable surfaces.

Design renders and live-build screenshots are indexed in
[screenshots.md](screenshots.md). Product behavior is described in
[features.md](features.md); engineering setup is in
[development.md](development.md).

## 1. Design principles

1. **Calm content, expressive chrome.** Translucent glass, soft borders and
   restrained shadows frame the window edges, sidebar, toolbar and menus; the
   content surface remains high-contrast and low-noise so thumbnails and names
   lead.
2. **One product, three native-feeling skins.** Layout, labels, component
   inventory and interaction rules do not fork per OS. Only material, radius,
   typography stack, accent color, blur/saturation and window-control
   presentation change.
3. **Local-first certainty.** Integrity and lease state are visible: transfer
   history shows verification labels and SHA-256 prefixes; lock badges and
   banners explain why an action is blocked; dirty staging is protected.
4. **Everything important stays in-app.** Video playback happens in an in-app
   modal with explicit engine/fallback labels; the engine never opens an
   external player by default.
5. **Progressive disclosure.** The main workspace stays simple; details,
   activity, transfer history and metadata live in the right inspector, the
   Transfers panel or expanded rows. Destructive actions use dedicated
   confirmation dialogs.
6. **Accessible defaults.** Semantic roles/ARIA labels, visible focus rings,
   modal focus trapping/restoration, keyboard shortcuts, reduced-motion
   support and a solid-surface transparency-off mode are built into the
   component layer.
7. **Honest previews.** The standalone browser build shows a "Preview" badge;
   mock playback is labeled "Demo playback"; the MPV setting explains that the
   embedded host is not active yet rather than pretending to launch it.

## 2. Appearance model and tokens

Appearance is driven by three attributes on the root element set from platform
info, user settings or dev preview controls:

| Attribute | Values | Source |
| --- | --- | --- |
| `data-platform` | `macos`, `windows`, `linux` | `PlatformInfo.skin` from Go (`appservice.PlatformInfo`) or dev switcher |
| `data-theme` | `light`, `dark` (resolved from `system`/`light`/`dark`) | User setting, `/` system preference, dev switcher |
| `data-transparency` | `on` (default), `off` | `reduceTransparency` setting / preview toggle |

`PlatformInfo` also reports `os`, `material` (`liquid-glass`, `mica`,
`fluent`), optional `osVersion`, `reducedMotion`, `reduceTransparency` and
`accentColor`, though the CSS currently keys off the three root attributes.

Token layers (`frontend/src/styles/tokens.css`):

- **Typography per platform**:
  - macOS: `-apple-system`, `BlinkMacSystemFont`, SF Pro Display/Text, Inter
    Variable, Nunito Sans, Segoe UI fallback.
  - Windows: Segoe UI Variable Text/Variable/Segoe UI, Inter Variable,
    system-ui fallback.
  - Linux: Inter Variable, Inter, system-ui, Cantarell, Noto Sans.
  - Mono: SF Mono, Cascadia Code, JetBrains Mono, ui-monospace, Menlo,
    Consolas.
  - Inter Variable is bundled locally (`frontend/src/assets/fonts`) with its
    license.
- **Geometry**:
  - macOS: window 18 px, panel 16 px, card 14 px, control/input 10 px,
    modal 18 px, menu 12 px, pill segmented/chip radii; sidebar 240 px,
    toolbar 56 px, inspector 324 px, window inset 14 px, glass blur 42 px,
    panel blur 34 px, saturation 185%.
  - Windows: window 10 px, panel/card 8 px, control/input 6 px, modal 10 px,
    menu 8 px, 6 px segmented, 4 px chips; sidebar 236 px, toolbar 58 px,
    inspector 316 px, inset 10 px, blur 30/26 px, saturation 130%.
  - Linux: window 12 px, panel/card 8 px, control/input 6 px, modal 10 px,
    menu 8 px; same widths as Windows; blur 26/22 px, saturation 120%.
- **Color and elevation**:
  - Shared light/dark text tiers (`--text`, `--text-2`, `--text-3`), border
    tiers, hover/active overlays, field surfaces, shadows 1–4, sheen insets,
    semantic `ok`/`warn`/`danger` colors, overlay dim.
  - Platform+theme accents: macOS light `#0a84e8` / dark `#4fb0ff`; Windows
    light `#2563eb` / dark `#6aa6ff`; Linux light `#0284c7` / dark `#4cc4f7`.
  - Cache class colors (consistent across skins): pinned blue, hot sky blue,
    stream teal, thumbnails amber, staging slate.
  - Each platform has translucent `--glass-*` tokens plus matching solid
    `--solid-*` tokens. `:root[data-transparency="off"]` swaps
    `--chrome-bg`, `--toolbar-bg`, `--panel-bg`, `--popover-bg`, `--main-bg`
    to solid values and sets blur to `0px` and saturation to `100%`.
  - Desktop/sky backdrop gradients (`--wall`, `--desk-wall`) provide the
    sky-aurora motif behind glass; an in-app `.window-bg` with three blurred
    color blobs sits inside the app window. With transparency off, panels
    become solid and the backdrop no longer shows through chrome.
- **Shared controls**: `.btn` variants (primary gradient, secondary, ghost,
  danger, danger-outline), icon buttons, segmented controls, menus,
  toggles, inputs/selects, fields with validation/help, tonal icon tiles,
  keyboard caps, `.sr-only` and focus-visible outline
  (`2px solid var(--focus)`).
- **Motion**: modal/palette/toast/view/inspector entrance animations, spinner,
  skeleton shimmer, boot progress. A `prefers-reduced-motion: reduce` rule
  collapses animation/transition durations and disables smooth scrolling.
  Reduced-motion is also represented in `PlatformInfo`; the CSS media query is
  the primary runtime mechanism today.

CSS is split by concern: `tokens.css` (variables, reset, shared controls),
`shell.css` (backdrop, window, sidebar, toolbar, layout, dev panel),
`files.css` (files views, cards/rows, inspector, locks, thumbnails),
`pages.css` (settings, mounts, recent, empty states), `overlays.css`
(modals, palette, menus, toasts, lightbox, drag/drop), `activity.css`
(ActivityBar, TransfersPanel, VideoPlayer).

## 3. Material hierarchy and layout

```text
+-----------------------------------------------------------------------+
| desktop backdrop (sky gradient + noise)                               |
|  +-----------------------------------------------------------------+  |
|  | .app-window (rounded, translucent or solid shell, shadow)       |  |
|  |  +-----------+ +---------------------------------------------+  |  |
|  |  | Sidebar   | | Toolbar (titlebar drag area, crumbs, search) |  |  |
|  |  | brand     | +---------------------------------------------+  |  |
|  |  | nav       | +---------------------------+ +---------------+ |  |  |
|  |  | clouds    | | Main panel                | | Inspector     | |  |  |
|  |  | cache     | | Files / Mounts / Recent / | | Details /     | |  |  |
|  |  | dev panel | | Settings                  | | Activity /    | |  |  |
|  |  | settings  | |                           | | Transfers     | |  |  |
|  |  +-----------+ +---------------------------+ +---------------+ |  |  |
|  |  +-------------------------------------------------------------+ |  |  |
|  |  | ActivityBar (status, active lines, bandwidth, badge, chevron)| |  |  |
|  |  +-------------------------------------------------------------+ |  |  |
|  +-----------------------------------------------------------------+  |
| overlays: Toasts, CommandPalette, ContextMenu, modals/lightbox         |
+-----------------------------------------------------------------------+
```

- **Window shell:** the Wails window uses translucent background; macOS
  requests `MacBackdropLiquidGlass` (with hidden inset titlebar, 54 px
  invisible titlebar height), Windows requests Mica backdrop, Linux uses the
  standard Wails window with app icon. The frontend draws macOS traffic-light
  dots or Windows/Linux caption buttons inside the toolbar as part of the
  design preview; in the desktop build the native frame owns window controls
  (the preview elements carry titles stating this).
- **Sidebar:** brand lockup with cloud-sunrise logo and tagline "Every cloud,
  one sky."; primary nav (All files, Favorites, Recent, Mounts, Transfers);
  Clouds section with account rows, provider glyphs, mounted indicator and
  **Add cloud**; **Mount all** action; Settings entry; cache usage meter
  segmented by pinned/hot/stream/thumbnail/staging colors; optional dev
  preview panel. Sidebar navigation uses pill/pill-like active states on
  macOS and left-accent indicators on Windows/Linux.
- **Toolbar:** draggable title area; back/forward, breadcrumbs (or "Search"
  title while searching), search input with spinner/clear, favorite current
  folder star, grid/list segmented control, inspector toggle, upload and new
  folder actions (visually blocked with lock tooltips when the folder is not
  writable), and a mounts shortcut.
- **Workspace:** main panel (files, favorites, recent, mounts or settings) and
  optional right inspector. The inspector is visible on Files/Favorites or
  when its Transfers tab is active from any view.
- **ActivityBar:** fixed bottom row inside the app window; clicking toggles
  the Transfers inspector tab.
- **Overlays:** all dialogs/menus/palette render in portals above content;
  menus and popovers use glass blur in glass mode and solid popover tokens
  with transparency off.

## 4. Component inventory

| Component (`frontend/src/components/`) | Role and key behavior |
| --- | --- |
| `Sidebar.tsx` | Primary navigation, cloud list/add, Mount all, cache meter, Settings, dev preview panel (skin/theme/transparency) |
| `Toolbar.tsx` | Window chrome preview, history navigation, breadcrumbs, search field, folder favorite star, view mode, inspector toggle, upload/new folder, mounts shortcut |
| `FilesView.tsx` | Files/favorites/search views, sort menu (name/size/modified/kind with ascending/descending), grid/list switch, skeleton loading, empty/search-empty states, selection bar, drag-drop upload overlay, upload strip, folder lock banner |
| `FileItems.tsx` | `FileCard` grid card and `FileRow` list row with role/ARIA, keyboard Enter/Space handling, quick actions (open/download/pin/more), indicators for favorite, offline pin, lock (`In use`, `Mounted drive`, `Editing`), thumbnail, duration badge, provider glyph; `FileGlyph`, `LockBadge`, `PinBadge`, `FilesSkeleton`, `RowsSkeleton` |
| `Thumbnail.tsx` | Real 720p thumbnail rendering or procedural inline-SVG artwork for the browser demo (scenes, document covers, code, folders, media) |
| `Inspector.tsx` | Right sidebar with tabs Details/Activity/Transfers; single-item preview and metadata, quick actions (Open/Edit, Pin, Favorite, Download, Copy path, Reveal), lock banner, activity timeline; multi-selection summary; Transfers tab renders `TransfersPanel` |
| `TransfersPanel.tsx` | Full transfers sidebar: summary line, active section, history filters, progress/verification/error chips, expandable details, click-through to file, Clear history |
| `ActivityBar.tsx` | Bottom status bar: active count/state, up to two live progress lines, upload/download bandwidth, badge, expand/collapse Transfers panel |
| `VideoPlayer.tsx` | In-app video player modal content (direct WebView, local ffmpeg transcode, demo simulation), seek/scrub, volume/mute, fullscreen, engine chips/notes, error recovery actions |
| `MountsPage.tsx` | Mount cards (scope, FUSE/WebDAV mode chip, location copy/reveal, elapsed time/PID, WebDAV username/token with copy, Unmount, go to files), empty state, "How mounts run" info |
| `MountDialog.tsx` | New mount wizard: scope (All clouds or account), mode (Auto/FUSE/WebDAV), resolved suggestion path/URL and hints, submit/cancel with busy/error states |
| `RecentView.tsx` | Day-grouped recent activity with action labels, missing-file state, reveal/open, Clear recent |
| `SettingsPage.tsx` | Section cards for Appearance, Video playback, Storage & cache, Mounting, Danger zone; theme/transparency/skin controls, engine selector, cache/thumbnail numeric inputs, data folder copy, toggles, uninstall entry |
| `AddCloudModal.tsx` | Two-step wizard: provider grid (descriptions, connected counts, OAuth/demo tags) then dynamic fields from the provider spec, name field, secret show/hide, OAuth BYO note, advanced OAuth client fields, inline validation/errors, busy state |
| `CommandPalette.tsx` | Cmd/Ctrl+K overlay with quick actions, clouds, favorites and live file search grouped by section; keyboard up/down/Enter/Escape |
| `ContextMenu.tsx` | Right-click action menu with context-aware labels and disabled/hinted blocked actions |
| `Dialogs.tsx` | New folder, Rename, Delete, Uninstall confirmation and Lightbox; lock-aware validation and alerts; Lightbox hosts image preview or `VideoPlayer` |
| `Toasts.tsx` | Polite live-region toast stack with success/info/error/lock tones, dismiss buttons |
| `EmptyState.tsx` | Illustrated empty/search/folder/star/clock/mounts states with title, body and actions |
| `Modal.tsx` | Portal dialog base: overlay click/Escape close, focus move-in, Tab trap, focus restore, `role="dialog" aria-modal` |
| `Logo.tsx` | Inline SVG brand mark (sky-blue rounded square, white cloud, sunrise) and lockup |
| `ProviderGlyph.tsx` | Provider identity glyphs/color tiles for Drive, Dropbox, OneDrive, S3, WebDAV, local, demo |

Supporting frontend modules:

- `src/api.ts` — shared TypeScript types mirroring Go wire models and the
  `SkyApi` interface; `selectApi()` chooses mock or real adapter; `ApiError`
  carries stable codes.
- `src/wails.ts` — real Wails adapter using `AppService.Call`, snapshot
  caching, RPC error-code mapping, thumbnail/media enrichment, chunked upload
  sessions, transfers polling support.
- `src/mock/mockApi.ts` and `src/mock/data.ts` — in-memory demo backend with
  seeded accounts/files/favorites/recent/mounts/transfers, animated demo
  transfers, simulated downloads/playback, and local UI preferences.
- `src/state/store.tsx` — application context and reducers/actions, selection,
  navigation, dialogs, toasts, settings, skin/theme/transparency preview,
  transfer polling every second.
- `src/lib/` — class name helper, file-kind visuals, format/clock/speed/date
  helpers, platform preference/query helpers.

## 5. Views and interaction flows

### Files, favorites and search

- Grid cards show a 16:9 thumbnail area, selection check mark, duration badge
  for videos, lock/offline badges, and hover/focus quick actions. List rows
  show columns for name, size, modified time, cloud and actions.
- Double-click opens folders, opens images in the lightbox, plays videos in
  the in-app player, and calls the adapter's file-open action for other files
  (in the current real adapter this records recent activity and shows a
  guidance toast; the mock simulates opening in a default app). Right-click
  opens the context menu. Enter opens the focused card,
  Space toggles selection, and Cmd/Ctrl-click adds to selection.
- Sort is available from a toolbar dropdown with four keys and direction.
- Search runs when a query is active and shows results across clouds with an
  explicit "Global search across all clouds" hint and an empty state when no
  matches exist.
- Drag-and-drop shows a full-panel overlay; when the current location cannot
  be written (root, locked folder, upload in progress) the overlay/card says
  uploads are paused and why. Native file input is used for the picker.
- Thumbnails in the real app load as local 720p previews; the mock paints
  deterministic procedural SVG art per file so screenshots and previews are
  meaningful without real bytes.

### File states and lease affordances

| State | Visual treatment | Behavior/limits |
| --- | --- | --- |
| Selected | Row/card highlight and check mark; selection toolbar appears | Multi-select with Cmd/Ctrl-click; bulk delete/download/pin/favorite where available |
| Favorite | Star mark on card/row; Favorites view; folder star in toolbar | Stored locally; does not affect provider data |
| Pinned offline | **Offline** badge and pinned toggle in inspector | Full blob stays in cache; never auto-evicted; removed on unpin |
| Read lock (other surface holds read or write) | Lock badge **Mounted drive**/`In use`; inspector lock banner | Rename/delete/edit/destructive actions blocked with explanation; download/read stays possible |
| Write lock (SkyFiles editing) | Lock badge **Editing** | Other sessions may still read; foreign writes blocked; banner explains in UI |
| Locked folder | Folder banner counting locked descendants | New folder/upload/drop paused in the folder until locks close |
| Uploading | Upload strip with progress and spinner; upload button busy | Drop/pick disabled while an upload is in progress; transfer appears in ActivityBar/panel |
| Dirty staging recovery | Reported in bootstrap `recovery` / `staging.list` | Uninstall blocks destructive modes; explicit discard or force required |
| Missing recent item | Muted row with history icon | Clicking shows a "no longer available" error toast |
| Thumbnails disabled | Procedural/Fallback glyph instead of thumbnail | Turning thumbnails off clears cached thumbnail bytes |

Lease and lock messaging is actionable: dialogs state who holds the file (for
example opened in a mounted drive, or being edited in SkyFiles) and what to
close/eject before retrying. When delete is partially blocked, locked items
are excluded and the dialog disables confirmation until only unlocked items
are targeted.

### ActivityBar and Transfers panel

- The ActivityBar is a single disclosure button with an accessible label
  summarizing status and `aria-expanded` reflecting whether the Transfers tab
  is open. While busy it shows a live glyph, text such as "12 transfers · 2
  active", up to two per-file progress lines (direction icon, name, progress
  bar with paused/verifying styling), and upload/download speed readouts.
  Idle state reassures "Transfers stay in-app · verified end to end". Failures
  switch the badge to a warning exclamation and summary.
- The Transfers panel opens in the right inspector (also reachable from the
  sidebar Transfers nav item). It groups Active and History, shows pending
  bytes for active items, offers history filters (All, Uploads, Downloads,
  Completed, Failed), and renders progress bars with ARIA progressbar values.
  Active rows show percentage, transferred/total bytes, speed or Paused, ETA
  label (Done/Failed/Canceled/Paused/Queued/Verifying or time), protocol chip
  (such as `resumable-range`, `chunked-resumable`, `multipart/resumable`,
  `single+verified`), status chips (Paused, Verifying, Resumed), and error
  text for failures. Completed rows show verification method with a shield and
  an 8-character SHA-256 preview. Expanding a row shows local/remote paths,
  started/finished timestamps, full SHA-256, and error details. Clicking an
  active row whose file exists in the loaded pool selects the file.
- Clear history is a secondary small button with disabled/no-history tooltip;
  it calls `transfers.clearHistory` and never cancels active transfers.

### In-app player modal

- The Lightbox is a full-screen portal dialog with the provider glyph, file
  name, subtitle (cloud, codec, "in-app player" or "local 720p thumbnail"),
  Download, Copy path and Close actions.
- Images show the local preview art with a caption explaining on-demand
  original loading in desktop builds. Videos render `VideoPlayer` inside the
  stage; Escape closes unless a video fullscreen element is active, and
  clicking the stage background closes.
- `VideoPlayer` presents an aspect-ratio stage, `<video>` element or mock art,
  top badges (Demo playback, Local transcode fallback, engine chip), loading
  overlay, play button, error panel with Try local transcode/Retry, and a
  bottom control bar with timeline, play/pause, mute, volume, codec chip and
  fullscreen. The engine chip title includes the probe reason. In mock mode
  the timeline advances with a simulated timer and clearly labels itself as
  demo playback; real mode switches between direct WebView playback and the
  local transcode stream, seeking direct mode within the element and transcode
  mode by reloading with `?start=<seconds>`.

### Settings page

Section cards use icon tiles, descriptions, rows with controls and inline
notes:

1. **Appearance** — System/Light/Dark segmented control, Glass/Solid
   transparency toggle, platform skin preview (dev only), reduced-motion note.
2. **Video playback** — Auto (recommended) / Bundled MPV / Local transcode
   segmented control with tooltip hints, per-OS detection summary, and copy
   stating playback stays inside SkyFiles and external player windows are
   never launched by default. The MPV copy is explicitly conditional ("where
   available" / "activates when the native host is available") because the
   embedded host is not shipped yet.
3. **Storage & cache** — data folder path card with Copy, cache limit,
   thumbnail limit, hot retention days, minimum free space, thumbnails toggle,
   and cache usage breakdown notes.
4. **Mounting** — mount base path, start at login toggle, keep mounts running
   in tray toggle, with explanatory copy.
5. **Danger zone** — danger-tinted card listing what removal deletes and
   keeps, with a button that opens the confirmation dialog requiring an
   explicit checkbox before "Remove local data" executes.

### Add cloud, modals, menus and palette

- **Add cloud wizard:** step 1 presents provider cards in a responsive grid
  with color glyphs, descriptions, connected counts and OAuth/demo tags; step
  2 shows the provider summary, OAuth/sign-in or demo note, account name field
  and the provider's non-internal fields (the `refresh_token` field is always
  hidden; secret fields have show/hide and "secret" tags). Required fields
  (such as OAuth client ID and required client secret) are always shown.
  Optional OAuth fields collapse under an inline "Advanced · use your own
  OAuth client" disclosure in the mock preview; in real-host mode optional
  fields are shown directly alongside the **Bring your own OAuth client** note
  because the open-source build has no shared OAuth app. Optional fields for
  non-OAuth providers are also shown directly. Errors are inline per field and
  as an alert at the form level.
- **Modal base:** focus moves into the dialog on mount, Tab cycles within
  focusable elements, focus restores on close, Escape/overlay click close
  unless disabled while busy.
- **Command palette (Cmd/Ctrl+K):** searches quick actions (navigate to views,
  new mount, add a cloud, toggle theme, toggle transparency), configured
  clouds, favorites and live file search results across clouds. Arrow keys move
  the active option, Enter runs it, Escape closes. Cmd/Ctrl+F focuses the
  toolbar search when no modal/palette is open.
- **Context menu:** repositioned within the viewport; action sets vary by
  item type/selection and include open/preview/play, reveal, download, pin,
  favorite, rename, copy path, mount and delete; locked actions are disabled
  with explanatory titles. Escape closes it.
- **Dialogs:** New folder, Rename and Delete validate names and show lock
  alerts; Delete requires an explicit confirmation and warns that remote
  deletion is permanent. Uninstall lists removed and preserved categories with
  a checkbox confirmation. Lightbox handles image/video preview.
- **Toasts:** stacked bottom-right notifications with tone icons, titles,
  optional details, dismiss button and a polite live region.

### Mounts and Recent

- **Mounts page:** active mount cards show a scope icon stack or single glyph,
  FUSE/WebDAV mode chip, copyable/revealable mount path or WebDAV URL, elapsed
  time/PID, usage notes, and WebDAV credentials (username plus masked token
  with copy and reveal). **New mount** opens the dialog; **Mount all** mounts
  all clouds if not already mounted. The "How mounts run" section explains
  daemon lifetime, fallback behavior and shared drivers.
- **Mount dialog:** Auto/FUSE/WebDAV mode cards with tags and descriptions,
  scope select, resolved target suggestion and hint, inline warning when the
  scope is already mounted, and busy/error handling.
- **Recent view:** day-grouped rows with action metadata (Opened, Previewed,
  Edited, Downloaded, Uploaded, Created), click-to-reveal, missing-file state
  and Clear recent action.

## 6. Mock backend versus real adapter

| Aspect | Standalone browser preview (`mockApi`) | Wails desktop build (`wails.ts`) |
| --- | --- | --- |
| Selection | Plain HTTP dev server (`npm run dev`, 127.0.0.1:9245) with no Wails host, or `?mock=1` | Wails custom scheme/host or `?wails=1`; generated `AppService.Call` binding |
| Data | Seeded accounts, files, favorites, recent, mounts, transfers in memory | Real daemon: bootstrap snapshot, VFS, cache, providers, leases, transfers |
| Persistence | Tab-local only; UI prefs stored in `localStorage` | Data root config/vault/state/cache/staging |
| Thumbnails/previews | Procedural inline SVG artwork | Local 720p thumbnails via `files.thumbnail`; video metadata via `media.info` |
| Uploads/downloads | Simulated progress/records; browser blob download not written | Chunked upload sessions with resume; `transfers.download` or verified download path |
| Playback | Simulated timer with "Demo playback" badge and mock `PlaybackInfo` | Real `/media` or `/transcode` stream in `<video>` with probe-driven choices |
| Transfers | Seeded + animated demo transfers; summary computed in memory | Polled `transfers.list`/`transfers.summary` from persistent tracker |
| Platform skin | User-agent/localStorage/query override; dev switcher shown | Go `PlatformInfo` plus bootQuery overrides in dev; dev panel shown by `showDevTools()` |
| OAuth | Mock sign-in guidance; fields mostly hidden behind advanced disclosure | Real browser PKCE flow via daemon; BYO OAuth client note |
| Uninstall | Resets in-memory mock state/toasts | `uninstall.execute` through AppService, daemon stopped, data root removed |

Dev preview controls and URL overrides:

- Query parameters: `?platform=macos|windows|linux`, `?theme=light|dark|system`,
  `?transparency=on|off`, `?dev=0|1`, plus `?mock=1`/`?wails=1` for adapter
  forcing. `syncQueryParams` keeps the URL shareable/follows changes.
- The sidebar dev panel (`Preview · Dev only`) switches skin, theme and
  Glass/Solid transparency and is shown in standalone/dev runs (forced on with
  `?dev=1`, hidden with `?dev=0`, hidden automatically in production Wails
  builds).
- Query overrides can seed theme/skin for design review; settings changes via
  the real settings UI persist through `settings.save`.

## 7. Accessibility and motion

Implemented accessibility features:

- Semantic landmarks and roles: sidebar `aside`/nav groups, toolbar `header`,
  main content, inspector `aside` with tablist/tabs, file grids with ARIA
  labels/selection, table roles in list view, `role="progressbar"` on active
  transfers, `role="alert"` on form errors/errors, `role="status"` on lock
  banners/upload strip/loading/toasts with polite live region, dialog/palette/
  menu roles with `aria-modal`, `aria-pressed`, `aria-expanded`,
  `aria-selected`, `aria-current`, `aria-invalid`/`aria-describedby`.
- Keyboard support: visible `:focus-visible` outline, modal focus trap and
  restore, palette arrow/Enter/Escape navigation, Escape closes palette/context
  menu/modals, Cmd/Ctrl+K palette, Cmd/Ctrl+F search, Enter/Space on file
  cards.
- Reduced motion: `prefers-reduced-motion: reduce` removes animations and
  transitions; `PlatformInfo.reducedMotion` exists for future per-platform
  hints.
- Transparency accessibility: Settings → Appearance and the command palette
  can turn off transparency, switching every glass surface to opaque
  higher-contrast tokens with no blur; this preference persists through
  settings.
- Hit targets: primary controls use 30–36 px heights and icon buttons 24–32
  px; cards and rows are fully clickable and keyboard focusable.
- Color contrast: text tiers and solid fallbacks are designed for readable
  contrast in both themes; formal WCAG contrast auditing is still pending (see
  [improvements.md](improvements.md)).

Known accessibility work is tracked in [improvements.md](improvements.md):
a full screen-reader audit, reduced-motion parity with platform settings,
subtitle/caption rendering, focus management for drag/drop and lightbox
fullscreen transitions, and contrast verification of glass surfaces in all
skins.
