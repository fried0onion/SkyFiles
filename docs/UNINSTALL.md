# Uninstalling SkyFiles

SkyFiles keeps all of its own files inside one data root per OS and records any
external OS integration it creates in an on-disk manifest. Uninstalling is a
known, ordered cleanup instead of guesswork.

Related documents: [documentation index](README.md),
[architecture](architecture.md), [features](features.md),
[security](security.md), [changelog](changelog.md),
[testing](testing.md).

## Ways to uninstall

- **CLI** — `skyfilesd uninstall` shows a dry-run plan; add `--yes` to execute.
- **In the app** — Settings → Danger zone → **Remove local data / Uninstall
  SkyFiles…** runs the crash-safe `everything` cleanup through the local app
  service (`uninstall.execute` with `mode: "everything"`, `force: false`). The
  shared daemon is stopped first (unmounting all drives) and the app refreshes
  into a clean first-run state. If dirty staging exists, the request is refused
  and nothing is deleted; resolve/upload/discard staging or use the CLI with
  explicit choices/modes. The UI does not currently expose `keep-settings` or
  `keep-data` modes.
- **OS package tools** — uninstalling the installed app/package removes
  binaries only (or the app bundle on macOS). Run `skyfilesd uninstall` first
  for data and integration cleanup.

## Modes

| Mode | What happens |
| --- | --- |
| `everything` (default) | Remove all recorded OS integration, stop the daemon, delete the entire data root. Refuses if dirty staging exists unless `--force` (which discards it). Refuses outright if the data root is a dangerous path (filesystem root, home directory or its parent, a very shallow path, or a system directory), and refuses to remove integration entries whose recorded locations do not look like SkyFiles integration files. |
| `keep-settings` | Remove OS integration, caches (including pinned offline files), thumbnails, media, logs, temp files, updates, runtime files, demo data and staging; keep `config/`, `secrets/` and `state/` so a reinstall keeps accounts and settings. Refuses if dirty staging exists unless `--force`. |
| `keep-data` | Only stop the daemon and remove recorded OS integration. All local data (including staging and caches) stays; no `--force` needed. |

> **File deletes are permanent.** Deleting files in SkyFiles (app, CLI, or a
> mount) permanently deletes them from the connected cloud/local provider;
> there is no SkyFiles recycle bin/trash. Provider-side trash (where the
> cloud itself offers one) depends on that provider's API behavior and is
> not relied on. FUSE `rmdir` only removes empty directories.

```bash
skyfilesd uninstall                              # dry run, everything
skyfilesd uninstall --mode keep-settings --yes   # clear caches, keep accounts/settings
skyfilesd uninstall --mode keep-data --yes       # remove OS integration only
skyfilesd uninstall --mode everything --yes      # full cleanup
skyfilesd uninstall --mode everything --yes --force   # discard unsaved staging too
```

Notes on what the modes keep:

- `keep-settings` keeps `config/`, `secrets/` and `state/` (so accounts,
  settings, favorites/recent and state remain), but removes `cache/` — pinned
  offline content lives under `cache/content/` and is therefore removed with
  other caches. Rebuildable runtime/cache indices that remain in `state/` are
  reconciled by the engine on next start.
- Dirty staging under `staging/` is never removed implicitly; `keep-settings`
  and `everything` require resolution or explicit `--force`.
- `keep-data` leaves all directories and files in the data root intact,
  including caches, staging, pinned files and logs.

## Dirty staging protection

Edits that have not been uploaded live under `staging/` and survive daemon
restarts. If any exist when a destructive mode (`everything` or
`keep-settings`) is requested, the uninstaller refuses to delete anything and
lists the files. Upload, export or explicitly discard them first, or pass
`--force` to discard them knowingly. `keep-data` never deletes staging and
therefore does not require `--force`.

## Cleanup order

1. Build the cleanup plan and check for dirty staging.
2. Stop `skyfilesd` through the authenticated loopback API. This unmounts every
   FUSE/WinFsp drive and stops every WebDAV fallback server.
3. Replay `osIntegration` entries recorded in `config.json`:
   - `registry` — Windows HKCU keys/values (uninstall entry, optional Run/startup
     value); handled by the build-tagged Windows registry helper (HKCU only,
     no elevation).
   - `shortcut`, `desktop-entry`, `login-item`, `startup` — files recorded by
     the app/installer.
   - `credential` — hook for OS credential-store entries (none are created in
     the current local-vault build).
   - Missing entries are ignored; failures are reported as warnings and do not
     block data cleanup. Note: the manifest model, deduplication, replay and
     removal are implemented and tested with synthetic entries, but production
     code does not currently record new integration entries because start-at-
     login/installer integration registration is not wired yet. Replay trusts
     recorded file locations as a local-config input; see
     [security.md](security.md) for the hardening note.
   For `keep-settings`/`keep-data`, the manifest list in `config.json` is
   cleared after replay because the root is kept.
4. Delete data according to the chosen mode (with retry on transient deletion
   failures) and report freed bytes, removed items and warnings. `everything`
   removes the entire root only if the removal succeeds; `keep-settings`
   removes every top-level root entry except `config/`, `secrets/`, `state/`
   (including `cache/`, `staging/`, `logs/`, `tmp/`, `runtime/`, `updates/`,
   `demo/` and unknown root items); `keep-data` leaves the root untouched.

## What is never removed

- **Remote cloud data.** Uninstall never sends delete requests to providers.
- **Shared system components:** WinFsp, macFUSE/FUSE-T, FUSE, WebView2/WebKitGTK
  and system runtimes. They may be used by other apps; remove them separately
  with the OS/package manager if desired. No OS keychain entries exist in the
  current local-vault build (the `credential` replay hook is a no-op).
- **User files outside the data root** (for example files you downloaded out of
  SkyFiles, including files published from transfer journals). Empty
  mount-point directories created by SkyFiles are cleaned by the mount manager
  during unmount only if still empty; the uninstaller itself only deletes the
  data root and recorded integration entries. Transfer journals/parts under
  the data root (`state/transfers/`, `tmp/downloads/`, `staging/uploads/`) are
  removed according to the chosen mode; a previously published download
  outside the root is never touched.

## Data root locations

| OS | Data root |
| --- | --- |
| Windows | `%LOCALAPPDATA%\SkyFiles\` |
| macOS | `~/Library/Application Support/SkyFiles/` |
| Linux | `${XDG_DATA_HOME:-~/.local/share}/skyfiles/` |

`SKYFILES_HOME` overrides the root for tests/development only.

## Manual cleanup

If the binary is already gone, delete the data root above. On Windows also
check `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\SkyFiles` and
`HKCU\Software\Microsoft\Windows\CurrentVersion\Run\SkyFiles`; on Linux remove
any `skyfiles.desktop` entries and the autostart entry if the installer created
them. If a background daemon is still running after a manual binary deletion,
stop it first (`skyfilesd stop`) so mounts are released.
