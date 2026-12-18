# Uninstalling SkyFiles

SkyFiles keeps all of its own files inside one data root per OS and records any
external OS integration it creates in an on-disk manifest. Uninstalling is a
known, ordered cleanup instead of guesswork.

## Ways to uninstall

- **CLI** — `skyfilesd uninstall` shows a dry-run plan; add `--yes` to execute.
- **In the app** — Settings → Danger zone → **Remove local data / Uninstall
  SkyFiles…** runs the same full cleanup through the local app service. The
  shared daemon is stopped first (unmounting all drives) and the app refreshes
  into a clean first-run state.
- **OS package tools** — uninstalling the installed app/package removes
  binaries only (or the app bundle on macOS). Run `skyfilesd uninstall` first
  for data and integration cleanup.

## Modes

| Mode | What happens |
| --- | --- |
| `everything` (default) | Remove all recorded OS integration, stop the daemon, delete the entire data root. |
| `keep-settings` | Remove OS integration, caches, thumbnails, media, logs, temp files, updates, runtime files, demo data and staging; keep `config/`, `secrets/` and `state/` so a reinstall keeps accounts and settings. |
| `keep-data` | Only stop the daemon and remove recorded OS integration. All local data stays. |

```bash
skyfilesd uninstall                              # dry run, everything
skyfilesd uninstall --mode keep-settings --yes   # clear caches, keep accounts/settings
skyfilesd uninstall --mode keep-data --yes       # remove OS integration only
skyfilesd uninstall --mode everything --yes      # full cleanup
skyfilesd uninstall --mode everything --yes --force   # discard unsaved staging too
```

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
     value); handled by the build-tagged Windows registry helper.
   - `shortcut`, `desktop-entry`, `login-item`, `startup` — files recorded by
     the app/installer.
   - `credential` — hook for OS credential-store entries (none are created in
     the current local-vault build).
   - Missing entries are ignored; failures are reported as warnings and do not
     block data cleanup.
4. Delete data according to the chosen mode and report freed bytes, removed
   items and warnings.

## What is never removed

- **Remote cloud data.** Uninstall never sends delete requests to providers.
- **Shared system components:** WinFsp, macFUSE/FUSE-T, FUSE, WebView2/WebKitGTK
  and system runtimes. They may be used by other apps; remove them separately
  with the OS/package manager if desired.
- **User files outside the data root** (for example files you downloaded out of
  SkyFiles). Empty mount-point folders are cleaned by the mount manager during
  unmount; the uninstaller itself only deletes the data root and recorded
  integration entries.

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
