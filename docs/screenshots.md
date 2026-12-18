# SkyFiles Screenshots

All images live in `docs/screenshots/` and are 1440 x 960 PNG files. Use this
gallery to relate each image to the UI area it documents. Design system details
are in [design.md](design.md); feature behavior is in
[features.md](features.md).

Two kinds of images are included:

- **Design renders:** standalone React UI running against the mock demo backend
  (`frontend/src/mock`), showing seeded accounts/files/transfers. These
  screenshots include the dev preview controls and demonstrate the visual
  system and interaction states; they are not proof of live provider or daemon
  behavior.
- **Live builds:** `ui-linux-live.png` and `ui-linux-live-transfers.png` are
  captured from the Wails desktop application built with the embedded frontend
  and attached to a real `skyfilesd` daemon on Linux, showing a real account
  listing, on-demand files, locally generated 720p thumbnails and the live
  Transfers inspector idle state (without the standalone dev preview panel).

## Design renders: shell and primary views

### macOS light — primary window

![SkyFiles on macOS light theme](screenshots/ui-macos-light.png)

The main three-pane layout on the macOS light skin: translucent sidebar with
brand, nav, cloud list, cache meter and dev preview controls; toolbar with
traffic-light preview, breadcrumbs and search; content surface; inspector on the
right; and the bottom ActivityBar.

### Windows dark — primary window

![SkyFiles on Windows dark theme](screenshots/ui-windows-dark.png)

The Windows Fluent/Mica skin in dark theme, showing the same information
architecture with Windows geometry (smaller radii, Fluent blue accent, darker
translucent chrome).

### Linux light — primary window

![SkyFiles on Linux light theme](screenshots/ui-linux-light.png)

The Linux skin in light theme: Fluent-style CSS surfaces over the in-app
sky-aurora backdrop, with Linux-native typography and crisp solid-friendly
panels.

### All files on macOS

![All files grid on macOS](screenshots/ui-all-files-macos.png)

The All files view with account folders and files displayed as thumbnails,
including selection/quick actions and the inspector context.

### Favorites dark mode

![Favorites view in dark theme](screenshots/ui-favorites-dark.png)

The Favorites view in dark theme with starred files and folders across
connected clouds.

### Recent light

![Recent view in light theme](screenshots/ui-recent-light.png)

The Recent view grouped by day with file glyphs, action labels and the ability
to jump back to the containing cloud folder.

## Design renders: transfers, activity and playback

### Activity bar

![Bottom activity bar with live progress and bandwidth](screenshots/ui-activity-bar.png)

macOS light render of the bottom ActivityBar while transfers are active. It
shows the active transfer count, two live progress lines with upload/download
direction icons, upload and download bandwidth, a badge, and the chevron that
opens the Transfers tab. The folder lock banner and read-only inspector for
`product-demo.mp4` are also visible, illustrating lease feedback.

### Transfers panel

![Transfers inspector panel with active and history sections](screenshots/ui-transfers-panel.png)

The Transfers tab in the right inspector. Active rows show per-file progress,
transferred/total bytes, speed, ETA, protocol and status chips (multipart,
range, resumable, paused, resumed). History rows show verification labels,
short SHA-256 values, transfer type and error details, with filters for
All/Uploads/Downloads/Completed/Failed and a Clear history action.

### In-app video player

![In-app video player modal with demo playback](screenshots/ui-video-player.png)

The in-app player inside the Lightbox modal. This render uses the mock demo
dataset, so it carries a "Demo playback" badge and simulated playback status;
the engine chip shows "Auto · WebView". The header shows Download, Copy path and
Close actions; the bottom bar shows timeline, play/pause, mute, volume, codec
chip and fullscreen. Real desktop playback streams from `/media` or
`/transcode` in-app as described in [media-playback.md](media-playback.md).

## Design renders: onboarding, mounts, settings and command palette

### Add cloud wizard

![Add cloud provider picker and configuration wizard](screenshots/ui-add-cloud.png)

The two-step Add cloud modal: provider cards with descriptions and tags,
followed by dynamically rendered configuration fields, secret visibility
controls and BYO OAuth guidance.

### Mounts page

![Mounts page listing active FUSE and WebDAV mounts](screenshots/ui-mounts.png)

The Mounts page with active mount cards, mode chips, mount paths or WebDAV
URLs, copy/reveal actions and Unmount controls, plus the "How mounts run"
explanatory section.

### Mount dialog

![New mount dialog with scope and mode selection](screenshots/ui-mount-dialog.png)

The New mount dialog for choosing All clouds or a single account and Auto,
FUSE or WebDAV mode, with the resolved path/URL suggestion and hints.

### Settings — dark

![Settings page in dark theme](screenshots/ui-settings-dark.png)

The Settings page in dark theme with Appearance, Video playback, Storage &
cache, Mounting and Danger zone sections, including the video player engine
selector and cache usage breakdown.

### Command palette

![Command palette overlay with quick actions and search](screenshots/ui-command-palette.png)

The Cmd/Ctrl+K command palette with quick navigation/action commands, cloud
shortcuts, favorites and cross-cloud file search results.

## Live Wails builds

### Linux live build with real daemon

![SkyFiles Wails build on Linux with live skyfilesd daemon](screenshots/ui-linux-live.png)

An actual Wails desktop build running on Linux against a live `skyfilesd`
daemon: real account listing, on-demand file listing and locally generated 720p
thumbnails served by the local engine. Compare with the design renders above,
which use the standalone mock dataset.

### Linux live build — Transfers inspector idle state

![SkyFiles Wails build on Linux showing the Transfers inspector](screenshots/ui-linux-live-transfers.png)

Another live Wails capture on Linux with the real daemon: the Demo cloud's
Videos folder contains a locally stored test-pattern video with a real local
thumbnail, the right inspector shows the Transfers tab with the "No transfers
yet" empty state and disabled Clear history action, and the bottom
ActivityBar reports idle verified transfers with zero bandwidth. The standalone
dev Preview panel is absent in this real desktop build.
