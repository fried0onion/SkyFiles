# Dev Builds: ready-to-run artifacts without a toolchain

SkyFiles has a GitHub Actions workflow, **Dev Builds**
(`.github/workflows/dev-build.yml`), that builds ready-to-run archives for
macOS, Windows and Linux in two variants:

| Variant | Build tags (app / daemon) | Logging |
| --- | --- | --- |
| Normal | platform tags only | quiet unless `SKYFILES_DEBUG=1` |
| Debug | platform tags plus `skydebug` | verbose debug logging on by default |

These are unsigned development builds so that a machine with no Go, Node or
Wails toolchain can simply download, extract and run SkyFiles.

Every run uploads workflow artifacts per platform. When all three platform jobs
succeed, the final `publish` job also refreshes a rolling **`dev-latest` GitHub
prerelease** with the same archives, so they can be downloaded directly from
the repository's **Releases** page without opening a workflow run. That
prerelease is unsigned and rebuilt on each successful push; if repository
workflow permissions are read-only, the publish job is skipped/fails while the
per-run workflow artifacts remain available. Signed, notarized release
assemblies remain the job of `.github/workflows/release.yml` (tag-triggered).

## Running the workflow

The workflow runs automatically only on pushes to `main` (the stable branch).
It does **not** run on pushes to `dev-01` or on pull requests (three platform
GUI builds are heavy); development branches can still be built on demand via
**Run workflow**.

To run it on demand:

1. Open the repository on GitHub (you must be logged in: the repository is
   private).
2. Go to the **Actions** tab and select **Dev Builds** in the left list.
3. Click **Run workflow**, choose the `dev-01` branch (or another branch that
   contains `.github/workflows/dev-build.yml`), and confirm.

Each run builds Linux, Windows and macOS independently; one platform failing
does not cancel the others. A newer run on the same branch cancels an older
still-running one.

## Downloading artifacts

Fastest route: open the repository's **Releases** page and download the assets
attached to the **SkyFiles Dev Builds** prerelease (tag `dev-latest`). If that
prerelease is not present, use the workflow artifacts from the run:

1. Open the finished run (the workflow run page for that commit/branch).
2. Scroll to the **Artifacts** section at the bottom of the run summary.
3. Download the artifact for your OS (see the table below). GitHub serves
   workflow artifacts only to authenticated users of this private repo.
4. **Artifacts expire after 14 days.** After that, re-run the workflow (or ask
   for a re-run) and download again. An artifact from an expired run cannot be
   recovered.

Artifact names:

| Artifact (GitHub name) | Contents (`dist/` files inside the artifact) |
| --- | --- |
| `skyfiles-linux-amd64` | `SkyFiles-<version>-linux-amd64.tar.gz`, `SkyFiles-<version>-linux-amd64-debug.tar.gz` |
| `skyfiles-windows-amd64` | `SkyFiles-<version>-windows-amd64.zip`, `SkyFiles-<version>-windows-amd64-debug.zip` |
| `skyfiles-macos-<arch>` | `SkyFiles-<version>-macos-<arch>.zip`, `SkyFiles-<version>-macos-<arch>-debug.zip` |

`<version>` comes from `build/config.yml` (currently `0.1.0`). `<arch>` on
macOS is detected on the runner with `uname -m`: Apple Silicon runners produce
`arm64`, Intel runners produce `x64`. Current `macos-latest` runners are
arm64, so expect `skyfiles-macos-arm64` unless the runner image changes.

Which macOS artifact do you need? Match your own Mac: run `uname -m` in
Terminal. `arm64` means an Apple Silicon Mac; `x86_64` means an Intel Mac and
needs the `x64` artifact (only present if an Intel runner produced it). Do not
download the Linux or Windows artifact for a Mac.

## How to run each artifact

General rule for every OS: **extract everything together and keep the files
together.** The desktop app auto-starts its `skyfilesd` daemon from beside the
app executable. Moving only the app binary away from the daemon breaks startup
(or set `SKYFILES_DAEMON_BIN` to the daemon path). Details are also in the
`RUN.txt` inside each archive.

### Windows (amd64)

1. Download `skyfiles-windows-amd64`, unzip the `.zip` you need into one
   folder. You get `skyfiles.exe`, `skyfilesd.exe`, optionally
   `ffmpeg.exe`/`ffprobe.exe`, `LICENSE`, `README.md` and `RUN.txt`.
2. Run `skyfiles.exe`.
3. First launch of an unsigned build triggers SmartScreen ("Windows protected
   your PC"). This is expected for dev builds: click **More info**, then
   **Run anyway**.
4. Microsoft WebView2 (Evergreen runtime) must be present. It ships with
   current Windows 11 and updated Windows 10; the dev zip has no installer or
   bootstrapper.

### macOS

1. Download `skyfiles-macos-arm64` (or `-x64`, see above) and unzip the `.zip`.
   You get a folder `SkyFiles-<version>-macos-<arch>/` containing
   `skyfiles.app`, `RUN.txt`, `LICENSE`, `README.md` (inside the bundle's
   `Contents/Resources/`), and notes. The daemon is inside the bundle at
   `skyfiles.app/Contents/MacOS/skyfilesd` - do not move it out.
2. The app is only adhoc-signed, **not notarized**, so Gatekeeper may refuse a
   first launch. Either right-click (Control-click) `skyfiles.app` and choose
   **Open**, then confirm, or in Terminal, from the folder containing
   `skyfiles.app`:

   ```sh
   xattr -dr com.apple.quarantine skyfiles.app
   ```

   Then open `skyfiles.app` normally.
3. If `xattr` reports the app is damaged after a browser download, re-extract
   with `ditto`/`unzip` from the zip instead of dragging it through other
   tools, and repeat the quarantine removal.

### Linux (amd64)

1. Download `skyfiles-linux-amd64`, extract with
   `tar -xzf SkyFiles-<version>-linux-amd64.tar.gz` into a folder. You get
   `skyfiles`, `skyfilesd`, optionally `ffmpeg`/`ffprobe`, `LICENSE`,
   `README.md` and `RUN.txt`.
2. Run `./skyfiles` (both binaries must stay in the same folder). If your
   extractor/archiver dropped execute bits, fix them once:

   ```sh
   chmod +x skyfiles skyfilesd ffmpeg ffprobe
   ```

3. Runtime libraries are **not** bundled: you need GTK 4 and WebKitGTK 6.0
   (Ubuntu 24.04 / Debian 13 or newer) for the window, and `fuse3` +
   `fusermount3` for native FUSE mounts.

## Debug artifacts

The `-debug` archives are built with the `skydebug` build tag. Verbose debug
logging defaults to **on** in those builds. A `DEBUG_BUILD.txt` in the archive
states this, including how to turn it off. Logs live under the data root in
`logs/debug.log`:

| OS | Debug log (debug artifacts) |
| --- | --- |
| Linux | `${XDG_DATA_HOME:-~/.local/share}/skyfiles/logs/debug.log` |
| macOS | `~/Library/Application Support/SkyFiles/logs/debug.log` |
| Windows | `%LOCALAPPDATA%\SkyFiles\logs\debug.log` |

- Debug build, logging too much: launch with `SKYFILES_DEBUG=0`.
- Normal build, need debug logs: launch with `SKYFILES_DEBUG=1`.
- Logs are capped by rotation: `logs/debug.log` rotates at 4 MiB to
  `logs/debug.log.1` (one backup, ~8 MiB total), and the auto-spawned
  `logs/daemon.log` rotates at 1 MiB with one backup (2 MiB total), keeping
  the whole logs directory around a 10 MiB budget. Individual lines are capped
  at 4 KiB. Auto-spawned daemons write verbose logs to `debug.log` only and do
  not mirror them into `daemon.log`.

When reporting a bug from a personal machine, prefer the debug artifact and
attach `logs/debug.log` (plus `logs/daemon.log`) from the data root above.

## Included and not included

| Topic | Dev Builds artifacts |
| --- | --- |
| Signing | None. Windows: no Authenticode (SmartScreen expected). macOS: adhoc `codesign` only, no Developer ID, no notarization (Gatekeeper expected). Linux tarballs are unsigned by nature. |
| Installers | No NSIS installer, no `.deb`/`.AppImage`, no DMG, no MSIX. Archives only; extract and run. |
| Linux `.deb` note | There is deliberately no dev installer: Dev Builds artifacts are portable archives only. The release workflow builds `.deb` and AppImage installers using a release-specific nfpm config that includes `skyfilesd` and bundled `ffmpeg`/`ffprobe` beside `skyfiles`; the base `build/linux/nfpm/nfpm.yaml` remains minimal for local task builds. |
| Native mounts - Linux | Included: Linux builds use `skyfuse,fuse3`. Native FUSE mounts need a working `fusermount3` on your machine; otherwise the WebDAV fallback is used. |
| Native mounts - Windows | **Not included.** Windows dev builds omit the `skyfuse` tag (no WinFsp SDK needed on the CI runner), so mounts use the loopback WebDAV fallback. A native WinFsp build is roadmap/manual work. |
| Native mounts - macOS | **Not included.** macOS dev builds omit `skyfuse` (no macFUSE headers on the CI runner), so mounts use the loopback WebDAV fallback. A native macFUSE build is roadmap/manual work. macOS builds do use `private_mac_apis` (Liquid Glass transparency). |
| ffmpeg/ffprobe | Best-effort bundled alongside the app (the daemon resolves them next to its own executable, then on `PATH`; see `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE`). Windows: static BtbN build download. Linux: static download first, runner system copy as fallback (then flagged in `FFMPEG_DYNAMIC.txt` as Ubuntu-24.04-linked). macOS: Homebrew ffmpeg is bundled **only** if `otool` shows it does not link Homebrew dylibs - usually it does, so it is usually not bundled on macOS. If bundling failed you will find `FFMPEG_NOT_BUNDLED.txt` in the archive. Without ffmpeg the UI works normally; only thumbnail generation and media probing are disabled. Install your own ffmpeg (or `brew install ffmpeg` on macOS) and put it next to the app / on `PATH` to enable them. |
| Auto-update | None. Dev artifacts never self-update; download a newer run instead. |
| Architectures | Linux amd64 (`ubuntu-24.04`) and Windows amd64 (`windows-latest`) only. macOS is whatever `macos-latest` provides (currently arm64), named dynamically in the artifact. No arm64 Linux/Windows dev artifacts. |
| WebView2 (Windows) | Assumed present (see above). No bootstrapper in the zip. |

## Known limitations of dev artifacts

- Unsigned and unnotarized: expect SmartScreen on Windows and Gatekeeper on
  macOS on first launch. These warnings are the mechanism working as designed
  for software that is not distributed through a signed release.
- macOS artifact arch follows the CI runner, not every Mac. Check
  `uname -m` before downloading.
- Windows/macOS mounts are WebDAV-fallback only in dev artifacts (see table).
  Do not conclude "mounts are broken" from a dev build on those platforms;
  conclude "native mount driver not compiled in".
- Linux needs matching GTK4/WebKitGTK 6.0 system libraries. The binary will
  not start on much older distributions; use Ubuntu 24.04 / Debian 13 class
  systems.
- ffmpeg may be absent (macOS usually) or distro-linked (Linux fallback).
  Thumbnails/media probe degrade gracefully in both cases.
- Artifacts expire after 14 days and are tied to the exact commit of the run.
  For a reproducible, signed build use a tagged release instead.
- The debug variants intentionally log verbosely and write larger logs. Do
  not leave a debug build running long-term on a machine you care about disk
  space on; switch to the normal artifact once you have the logs you need.

## Troubleshooting

- **"skyfilesd executable not found"**: you separated the app from its daemon.
  Windows/Linux: keep `skyfilesd`/`skyfilesd.exe` in the same folder as the
  app. macOS: the daemon must remain at
  `skyfiles.app/Contents/MacOS/skyfilesd`. Alternatively set
  `SKYFILES_DAEMON_BIN` to the daemon's full path.
- **No thumbnails / no media metadata, UI otherwise fine**: ffmpeg is missing
  or not runnable. Look for `FFMPEG_NOT_BUNDLED.txt` (or
  `FFMPEG_DYNAMIC.txt` on Linux) in the archive, install ffmpeg, and/or set
  `SKYFILES_FFMPEG` and `SKYFILES_FFPROBE`.
- **macOS says the app is damaged or cannot be opened**: remove the quarantine
  attribute as shown above (`xattr -dr com.apple.quarantine skyfiles.app`),
  and re-extract the zip if you moved the app through a tool that stripped
  signatures/attributes.
- **Windows window never appears**: confirm WebView2 Evergreen is installed,
  then run the debug zip and check `%LOCALAPPDATA%\SkyFiles\logs\debug.log`.
- **Mount looks like a URL/token instead of a drive folder (Windows/macOS)**:
  expected in dev artifacts - that is the WebDAV fallback. Use Linux (FUSE3)
  for native mount testing until WinFsp/macFUSE dev builds exist.

## Relation to CI and Releases

- `.github/workflows/ci.yml` runs tests and compile checks. It does not
  produce downloadable app artifacts.
- `.github/workflows/dev-build.yml` (this document) produces the unsigned
  14-day artifacts described above on push to `main` or manually via
  **Run workflow** (select `dev-01` there to test in-development changes).
- `.github/workflows/release.yml` is the signed release pipeline
  (tag/manual with version), publishing native installers/packages (Linux
  `.deb`/AppImage, Windows NSIS `setup.exe`, macOS universal `.dmg`) plus
  portable `-debug` archives and update metadata to a GitHub Release. Dev
  artifacts are never published as releases and carry no signing credentials.
