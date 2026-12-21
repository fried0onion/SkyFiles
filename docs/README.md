# SkyFiles Documentation

SkyFiles is a cross-platform desktop application (Wails v3 + React/TypeScript)
and a headless background daemon/CLI (`skyfilesd`) that bring cloud drives,
S3-compatible buckets, WebDAV servers, local/NAS folders and demo content into
one unified, on-demand workspace with native mounts. It is authored and
maintained by **fried0onion**.

This directory is the canonical documentation set. Each topic lives in its own
file and cross-links where another document covers the details.

## How to read the docs

- **New to the project:** start with the root [README](../README.md) for the
  product overview, then read [architecture.md](architecture.md) and
  [features.md](features.md).
- **Reviewing security or data handling:** read [security.md](security.md),
  [transfers.md](transfers.md) and [UNINSTALL.md](UNINSTALL.md).
- **Building, testing or contributing:** read [development.md](development.md)
  and [testing.md](testing.md), then [daemon-api.md](daemon-api.md) if you are
  touching the engine or frontend bridge.
- **Downloading ready-to-run builds or collecting logs:** read
  [ci-builds.md](ci-builds.md) for the cross-platform Dev Builds workflow and
  [debugging.md](debugging.md) for debug builds and verbose logging.
- **Design or QA review:** read [design.md](design.md) and
  [screenshots.md](screenshots.md).
- **Understanding playback:** read [media-playback.md](media-playback.md),
  which documents both what exists today and the MPV/ffmpeg plans.
- **Planning work:** read [roadmap.md](roadmap.md) and
  [improvements.md](improvements.md); [changelog.md](changelog.md) records
  what shipped in each release.

## Document index

| Document | What it covers |
| --- | --- |
| [README.md](README.md) | This index, reading order and documentation ownership |
| [architecture.md](architecture.md) | Canonical system architecture: processes, packages, VFS, providers, leases, cache, transfers, media, mounts, daemon, data root, frontend bridge and status |
| [features.md](features.md) | Implemented features by area with user-facing behavior and current limits |
| [transfers.md](transfers.md) | Resumable download/upload protocol, journals, checksums, chunked upload sessions, activity tracker and transfer JSON shapes |
| [media-playback.md](media-playback.md) | In-app video player architecture, probing, compatibility rules, ffmpeg transcode stream, MPV design status and future work |
| [daemon-api.md](daemon-api.md) | Loopback HTTP API reference: auth, discovery, envelopes, methods, raw media endpoints and error codes |
| [security.md](security.md) | Threat model, loopback auth, vault, OAuth PKCE, media tokens, ffmpeg restrictions, uninstall manifest and known gaps |
| [design.md](design.md) | Visual design system and UX: three skins, tokens, materials, layout, components, file states, activity bar, transfers panel and accessibility |
| [screenshots.md](screenshots.md) | Screenshot gallery with captions and design-render versus live-build notes |
| [development.md](development.md) | Toolchain, setup, build tags, formatting, testing commands, coding standards and contribution checklists |
| [testing.md](testing.md) | Test inventory by package, what is covered, how to run it, CI jobs and manual platform matrix |
| [ci-builds.md](ci-builds.md) | Cross-platform Dev Builds workflow: ready-to-run macOS/Windows/Linux archives, normal and debug variants, download and first-run instructions |
| [debugging.md](debugging.md) | Debug builds (`skydebug`), verbose logging via `SKYFILES_DEBUG`, log location/rotation, redaction rules and frontend debug logging |
| [ui-motion/README.md](ui-motion/README.md) | High-craft UI motion applicability analysis: shell/navigation, files/menus, and feedback/overlays audits with prioritized adoption plan (generic catalog lives in `~/.opencode/docs/ui-design/`) |
| [roadmap.md](roadmap.md) | Planned features with phases, priorities and acceptance criteria |
| [improvements.md](improvements.md) | Honest technical debt and improvement candidates, prioritized by area |
| [changelog.md](changelog.md) | Keep a Changelog-style history for Unreleased and 0.1.0, including tested versus platform-unverified areas |
| [UNINSTALL.md](UNINSTALL.md) | Cleanup modes, dirty-staging protection, OS integration replay and manual cleanup |
| [RELEASING.md](RELEASING.md) | Versioning, signing, CI/release workflows, artifacts, checksums, SBOM and post-release verification |
| [ARCHITECTURE.md](ARCHITECTURE.md) | Short pointer kept for existing links; the canonical document is [architecture.md](architecture.md) |

## Document status and ownership

- **Canonical source:** this `docs/` directory. `docs/ARCHITECTURE.md` is
  intentionally a compatibility pointer only; do not add content there.
- **Owner:** fried0onion maintains the documents. Contributors should update
  the relevant document in the same pull request that changes behavior,
  endpoints, settings, transfer formats or build steps.
- **Screenshots:** images under `docs/screenshots/` illustrate either the
  standalone browser UI (mock demo dataset) or an actual Wails build against a
  live daemon, as stated in [screenshots.md](screenshots.md). Image files are
  binary assets; link to them rather than editing them from documentation
  changes.
- **Accuracy policy:** implemented behavior is written in the present tense.
  Planned work lives only in [roadmap.md](roadmap.md) and
  [improvements.md](improvements.md), and unverified platform behavior is
  called out explicitly. When documentation and code disagree, the code in
  `internal/`, `cmd/skyfilesd/`, `frontend/src/`, `build/` and
  `.github/workflows/` is authoritative; please file a documentation fix.
- **Style:** concise, professional prose with tables and fenced diagrams where
  useful. No emojis. Use relative links between files under `docs/`.
