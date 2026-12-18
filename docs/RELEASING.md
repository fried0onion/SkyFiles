# Releasing SkyFiles

SkyFiles is distributed **directly through GitHub Releases only**. There are no
Mac App Store, Microsoft Store, Snap/Flathub, or other store builds. Every
official release is produced by GitHub Actions from a `v*` tag, attached to a
**draft** GitHub Release for maintainer review, and published manually only
after signing, notarization, checksums, and smoke tests pass.

Related documents: [documentation index](README.md),
[development](development.md), [testing](testing.md),
[architecture](architecture.md), [features](features.md),
[security](security.md), [changelog](changelog.md),
[UNINSTALL](UNINSTALL.md).

> **Current status:** the tag-driven release workflow is implemented and
> documented below, but it has **not yet been executed on GitHub runners** in
> this repository. Signing/notarization steps are conditional on
> maintainer-provided secrets and are unverified in CI. Normal release assets
> are native installers (Linux `.deb`/AppImage, Windows NSIS `setup.exe`, macOS
> universal `.dmg`); the `-debug` variants are portable archives for diagnostic
> use. Release installers bundle ffmpeg/ffprobe best-effort where a portable or
> platform-matching build is available (checksum verification at runtime is
> still planned; see [media-playback.md](media-playback.md) and
> [roadmap.md](roadmap.md)). MPV is not bundled. The workflow publishes
> `latest.json` metadata, but SkyFiles has no in-app auto-updater yet.

## Versioning and release checklist

- SkyFiles uses SemVer (`MAJOR.MINOR.PATCH`, optional pre-release suffix). The
  current version is `0.1.0`.
- Bump the version consistently before tagging:
  - `build/config.yml` (`info.version`)
  - `build/windows/info.json` (`file_version`, `product_version`, version fields)
  - `build/linux/nfpm/nfpm.yaml` (`version`)
  - `build/windows/nsis/project.nsi` (`INFO_PRODUCTVERSION`)
  - `build/darwin/Info.plist` and `Info.dev.plist` (`CFBundleVersion`,
    `CFBundleShortVersionString`)
  - `internal/model/model.go` (`AppVersion`, owned by the Go maintainers)
  - any in-app version strings owned by the UI agent
- Tag as `vX.Y.Z` (for example `v0.1.0`). The release workflow derives the
  version from the tag (stripping the leading `v`); `workflow_dispatch` accepts
  an optional version input and otherwise falls back to `build/config.yml`.
- The release workflow creates a **draft** release. Do not publish while signing
  or notarization steps were skipped or failed. See
  [Post-release verification](#post-release-verification).

## CI

`.github/workflows/ci.yml` runs on pushes to `main`, pull requests, and manual
dispatch:

- **Linux (`ubuntu-24.04`)**: installs `build-essential`, `pkg-config`,
  `libx11-dev`, GTK4 dev (`libgtk-4-dev`), WebKitGTK 6.0 dev
  (`libwebkitgtk-6.0-dev`), and FUSE 3 dev (`libfuse3-dev`, `fuse3`); installs
  Go 1.27.x, Node 26, and Wails v3.1.0; runs `go test` with the mount tags,
  builds the frontend, runs `wails3 build` with
  `EXTRA_TAGS="skyfuse,fuse3"`, and builds `./cmd/skyfilesd`.
- **Windows (`windows-latest`) and macOS (`macos-latest`) core checks**: run Go
  tests for the shared engine and build `./cmd/skyfilesd` without full Wails
  packaging, keeping the matrix realistic and fast.

Build tags: Wails' task files append `EXTRA_TAGS` to the production build tags.
Use `skyfuse,fuse3` on Linux, `skyfuse` on Windows, and `private_mac_apis` on macOS (add `skyfuse` on macOS only when macFUSE headers are installed on the runner; the default runner build uses the WebDAV fallback). See README.

## Release workflow

`.github/workflows/release.yml` triggers on `push` of tags matching `v*` and on
`workflow_dispatch` (useful for rehearsals; it also produces draft artifacts).

### Jobs and runners

| Job | Runner | Produces |
| --- | --- | --- |
| `linux` (matrix `amd64`, `arm64`) | `ubuntu-24.04` (amd64), `ubuntu-24.04-arm` (arm64); native builds | `.deb` installer, AppImage installer, portable `-debug.tar.gz`, headless daemon `.tar.gz` |
| `windows` | `windows-latest` | NSIS `setup.exe` installer, portable `-debug.zip`, headless daemon `.zip` |
| `macos` | `macos-latest` | Universal `.dmg` installer, portable `-debug.zip`, headless universal daemon `.tar.gz` |
| `publish` | `ubuntu-latest` | SBOM, `latest.json` (+ optional signature), `SHA256SUMS`, draft GitHub Release |

Each build job checks out the repo, sets up Go 1.27.x, Node 26, and Wails
v3.1.0, installs platform build dependencies, runs `npm ci` in `frontend/`,
fetches ffmpeg/ffprobe best-effort, builds the app with Wails (`wails3 build`,
or `wails3 task darwin:package:universal` on macOS), builds `skyfilesd`, and
uploads its distribution files as workflow artifacts. Normal builds are
packaged as native installers:

- **Linux:** the `.deb` (built from a release-specific nfpm config generated
  from `build/linux/nfpm/nfpm.yaml`) places `skyfiles`, `skyfilesd` and any
  bundled `ffmpeg`/`ffprobe` in `/usr/local/bin`; the AppImage extracts the
  Wails-generated AppDir, adds the same sidecar binaries under `usr/bin`, and
  repacks with `appimagetool`.
- **Windows:** the NSIS installer includes `skyfiles.exe`, `skyfilesd.exe` and
  any bundled `ffmpeg.exe`/`ffprobe.exe`; `skyfiles.exe` and `skyfilesd.exe`
  are Authenticode-signed when a certificate secret is configured.
- **macOS:** `skyfilesd` and any portable `ffmpeg`/`ffprobe` are copied into
  `skyfiles.app/Contents/MacOS` before signing, notarization and DMG creation.

Debug variants are built afterwards with the `skydebug` tag and zipped/tarred
as portable archives (`-debug`) so they do not overwrite an installed stable
app. The publish job downloads all artifacts, generates the SBOM and update
manifest, computes checksums, and creates the draft release with `GITHUB_TOKEN`.
All GitHub Actions are pinned to full commit SHAs and the `task` CLI by
version. External build-tool downloads are verified before use:
`appimagetool` against pinned SHA-256 hashes in the workflow env (refresh
`APPIMAGETOOL_*_SHA256` when upstream rebuilds the rolling "continuous"
asset — packaging then fails closed until updated), the johnvansickle
ffmpeg tarball against its publisher `.md5`, and the BtbN Windows ffmpeg
zip against its publisher `checksums.sha256`. Top-level workflow
permissions are `contents: read`; only the `publish` job gets
`contents: write`.
(`contents: write`).

### Artifact naming

`<version>` is the tag without the leading `v` (for example `0.1.0`). Release
assets are named:

Normal releases ship native installers; only the diagnostic `-debug` variants
and the optional headless-daemon archives are portable archives.

**Linux** (`<arch>` is `amd64` or `arm64`)

- `SkyFiles-<version>-linux-<arch>.deb` — Debian/Ubuntu installer package
  (`skyfiles`, `skyfilesd`, bundled `ffmpeg`/`ffprobe` when available)
- `SkyFiles-<version>-linux-<arch>.AppImage` — portable AppImage installer
  (single executable containing `skyfiles`, `skyfilesd` and bundled media tools)
- `SkyFiles-<version>-linux-<arch>-debug.tar.gz` — portable debug archive
  (skydebug build, verbose logging on by default)
- `SkyFiles-<version>-headless-linux-<arch>.tar.gz` — optional `skyfilesd`
  CLI/daemon archive, `LICENSE`, `README.md`

**Windows** (`amd64`)

- `SkyFiles-<version>-windows-amd64-setup.exe` — NSIS installer
  (`skyfiles.exe`, `skyfilesd.exe`, bundled `ffmpeg.exe`/`ffprobe.exe` when
  available)
- `SkyFiles-<version>-windows-amd64-debug.zip` — portable unsigned debug
  archive (skydebug build, verbose logging on by default)
- `SkyFiles-<version>-headless-windows-amd64.zip` — optional `skyfilesd.exe`,
  `LICENSE`, `README.md`

**macOS** (universal — arm64 + amd64)

- `SkyFiles-<version>-macOS-universal.dmg` — signed/notarized app disk image
  (bundle contains `skyfilesd` and portable `ffmpeg`/`ffprobe` when available)
- `SkyFiles-<version>-macOS-universal-debug.zip` — portable debug app archive
  (skydebug build, verbose logging on by default)
- `SkyFiles-<version>-headless-macOS-universal.tar.gz` — optional universal
  `skyfilesd`, `LICENSE`, `README.md`

**Release metadata**

- `SHA256SUMS` — SHA-256 checksums for all assets in the release
- `SkyFiles-<version>-sbom.spdx.json` — SPDX SBOM generated with Syft
- `latest.json` — update manifest listing version, tag, publish time, and each
  asset's size and SHA-256
- `latest.json.sig` — optional detached signature over `latest.json`, present
  only when `UPDATE_SIGNING_KEY` is configured

### Required and optional secrets

Configure secrets in the repository or organization settings. Workflows read
them via `secrets.*`; signing steps are conditional, so a fork or a repository
without credentials still produces artifacts and a draft, but those builds are
**unsigned** and must not be published as production releases.

| Secret | Required? | Purpose |
| --- | --- | --- |
| `GITHUB_TOKEN` | Automatic | Provided by GitHub Actions; needs `contents: write` permission (job permission in workflow) |
| `APPLE_CERTIFICATE` | For public macOS releases | Base64-encoded Developer ID Application `.p12` certificate |
| `APPLE_CERTIFICATE_PASSWORD` | For public macOS releases | Password for the `.p12` |
| `APPLE_SIGNING_IDENTITY` | For public macOS releases | Signing identity name, e.g. `Developer ID Application: fried0onion (TEAMID)` |
| `APPLE_ID` | For notarization | Apple ID email for `notarytool` |
| `APPLE_APP_SPECIFIC_PASSWORD` | For notarization | App-specific password for the Apple ID |
| `APPLE_TEAM_ID` | For notarization | Apple Developer Team ID |
| `WINDOWS_CERT_PFX_BASE64` | For public Windows releases | Base64-encoded Authenticode code-signing `.pfx` |
| `WINDOWS_CERT_PASSWORD` | For public Windows releases | Password for the `.pfx` |
| `UPDATE_SIGNING_KEY` | Optional (recommended) | PEM private key used to sign `latest.json` (RSA/ECDSA; openssl `dgst -sha256 -sign`) |

**Azure Trusted Signing** is supported as an alternative to a `.pfx`: provision
an Azure Trusted Signing account/certificate profile and add
`AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`,
`AZURE_CODE_SIGNING_ACCOUNT`, and `AZURE_CERT_PROFILE`, then extend the Windows
sign step to call `trusted-signing-cli` (or `signtool` with the Trusted Signing
dlib) on both `skyfiles.exe` and the NSIS installer. The current workflow
implements the certificate-file path; credentials are not stored in the
repository.

How optional steps run:

- **macOS signing:** when `APPLE_CERTIFICATE` is set, the workflow imports the
  `.p12` into a temporary keychain, signs `bin/skyfiles.app` with
  `codesign --force --deep --options runtime --timestamp`, and verifies the
  signature.
- **macOS notarization:** when `APPLE_ID`, `APPLE_APP_SPECIFIC_PASSWORD`, and
  `APPLE_TEAM_ID` are set along with a signing identity, the workflow submits a
  zip of the app to `xcrun notarytool ... --wait` and staples the ticket with
  `xcrun stapler staple` before creating the DMG. Apple Developer ID
  credentials are required for public macOS releases; unsigned builds are
  ad-hoc signed by the Wails task and trigger Gatekeeper warnings.
- **Windows signing:** when `WINDOWS_CERT_PFX_BASE64` is set, the workflow signs
  both `skyfiles.exe` and `skyfilesd.exe` with `signtool` (SHA-256, DigiCert
  timestamp) before packaging, then signs the generated NSIS installer. Signing
  the installer and both executables with a trusted Authenticode certificate
  (or Azure Trusted Signing) is required for public Windows releases.
- **Update manifest signing:** when `UPDATE_SIGNING_KEY` is set, the publish job
  writes a temporary key file, produces `latest.json.sig` with
  `openssl dgst -sha256 -sign`, and deletes the key. Generate a dedicated key
  with e.g. `openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out update-signing.pem`;
  keep the private key only in repository secrets and ship the public key with
  the future auto-updater.

No signing credentials belong in the repository, workflow files, or build
artifacts.

## Build tags

The Wails task files append `EXTRA_TAGS` to Go's production build tags. The
release workflow sets:

- **Linux:** `EXTRA_TAGS: "skyfuse,fuse3"` (FUSE 3 native mount support; build
  job installs `libfuse3-dev`/`fuse3`).
- **Windows:** `EXTRA_TAGS: "skyfuse"` (WinFsp native mount support; install
  WinFsp/developer files if local builds require them).
- **macOS:** `EXTRA_TAGS: "private_mac_apis"` (transparent WKWebView over Liquid Glass; FUSE mounts require macFUSE headers on the runner and adding `skyfuse`, otherwise macOS uses the WebDAV fallback).

If native mount support is omitted, the app still builds with the WebDAV
fallback; official releases should include the native tags for their platform.

## Checksums, SBOM, and update manifest

- **`SHA256SUMS`** is generated in the publish job over every release file
  (including `latest.json` if present and its signature), sorted for
  reproducibility. Verify with `sha256sum -c SHA256SUMS`.
- **SBOM:** Syft scans the repository/source tree (excluding `.git`,
  `frontend/node_modules`, `bin`, and build output) and writes an SPDX JSON
  document named `SkyFiles-<version>-sbom.spdx.json`.
- **`latest.json`** is a schema-versioned manifest with product name, version,
  tag, publish timestamp, and an array of assets (`name`, `size`, `sha256`).
  The future auto-updater will fetch it, verify its signature using the embedded
  public key (when signed), verify each asset's SHA-256, and stage downloads in
  `<data root>/updates/`. The MVP does not auto-update; `latest.json` is
  published now so tooling and verification can be established.
- **`latest.json.sig`** is a detached signature over the exact bytes of
  `latest.json` (only when `UPDATE_SIGNING_KEY` is configured).

## Post-release verification

The workflow leaves the GitHub Release as a **draft**. Before publishing:

1. Confirm the draft contains every expected asset for the tag and no missing
   platform job (Linux amd64 + arm64, Windows amd64, macOS universal).
2. Verify checksums locally:

   ```bash
   gh release download v0.1.0 --pattern '*' --dir skyfiles-release
   cd skyfiles-release
   sha256sum -c SHA256SUMS
   ```

3. Verify platform signatures:
   - macOS: mount the `.dmg`, copy `SkyFiles.app` out, then check
     `codesign --verify --deep --strict --verbose=2 SkyFiles.app`, and
     `spctl --assess --type execute --verbose SkyFiles.app`; confirm the
     notarization ticket is stapled (`xcrun stapler validate SkyFiles.app`).
   - Windows: `Get-AuthenticodeSignature .\SkyFiles-<version>-windows-amd64-setup.exe`
     should report `Valid`; install it and verify both `skyfiles.exe` and
     `skyfilesd.exe` in the install directory are validly signed.
   - Linux: install the `.deb` (confirm `skyfiles`, `skyfilesd` and any
     bundled `ffmpeg`/`ffprobe` in `/usr/local/bin`) or run the AppImage;
     confirm it launches and `skyfilesd --help`/`skyfilesd status` behave.
4. If `latest.json` is signed, verify the signature with the public key and
   check `latest.json` hashes match the downloaded assets.
5. Smoke test the installer and uninstaller on at least one machine per OS,
   including verifying the data root and shared drivers (WinFsp/macFUSE) behave
   as documented in [UNINSTALL.md](UNINSTALL.md).
6. Edit the draft release notes if needed and click **Publish release**.
   Mark pre-release versions (versions containing `-`) as pre-release.

## Rollback and yanking

- If a release is broken before publication, delete the draft or re-run the
  workflow on a corrected tag commit (tags are immutable best practice: bump the
  version and cut a new tag rather than force-moving a published tag).
- For a published release with a severe issue, mark it as a pre-release or
  remove the affected assets, update `latest.json` via a new patch release, and
  document the issue in release notes. Never overwrite published binaries under
  the same version; users and checksums may already reference them.
- The macOS/Windows signing credentials can be revoked/rotated independently of
  the repository; update GitHub secrets accordingly.

## Local pre-release build

To rehearse locally (requires platform toolchains and drivers):

```bash
npm ci --prefix frontend
# Linux:
EXTRA_TAGS="skyfuse,fuse3" wails3 build
go build -trimpath -o bin/skyfilesd ./cmd/skyfilesd

# Packaging via Wails tasks (local baseline only; the release workflow builds
# the complete installers with skyfilesd and bundled ffmpeg/ffprobe):
wails3 task linux:package
wails3 task darwin:package:dmg
wails3 task windows:package
```

Local builds are unsigned unless you configure Wails signing
(`wails3 setup signing`) or sign manually; never distribute locally built
binaries as official releases.
