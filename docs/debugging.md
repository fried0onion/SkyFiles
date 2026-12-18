# SkyFiles Debugging Guide

SkyFiles has an opt-in debug logging facility covering the Go daemon/engine
(`internal/debuglog`) and the frontend (console). Logging is off by default
in normal builds, never changes application behavior, and must never leak
credentials. Use it when reproducing a bug locally or collecting diagnostics
for a bug report.

## How it works

When enabled, every debug line is appended to both:

- `<data root>/logs/debug.log` — created with directory mode `0700` and file
  mode `0600`, written under a mutex, and rotated to `debug.log.1` when it
  would exceed 4 MiB (one backup is kept, so `debug.log` + `debug.log.1` are
  bounded at roughly 8 MiB total), and
- stderr — unless `SKYFILES_DEBUG_STDERR=0` (or `false`/`no`/`off`). When the
  desktop app auto-spawns `skyfilesd`, it sets `SKYFILES_DEBUG_STDERR=0` for
  that child so verbose lines are not duplicated into `daemon.log`; a manually
  started `skyfilesd serve` still mirrors to its terminal.

Individual log lines are capped at 4 KiB. The auto-spawned `logs/daemon.log`
is separately rotated at 1 MiB with one backup (2 MiB total), keeping the whole
logs directory near **10 MiB** as a hard design budget, even with verbose
`skydebug` logging enabled.

Line format (UTC, RFC 3339):

```text
2026-12-18T12:00:00Z DEBUG [daemon] call method=files.list durationMs=12 ok=true
2026-12-18T12:00:01Z WARN [transfer] download failed remote=/Docs/report.pdf err=...
```

`Logf` before `Init` (daemon `Server.Start` and the desktop `main` call it
early) writes only to stderr and never touches the filesystem; the same is
true after `Close`. If the log file cannot be opened, `Init` reports the
problem once to stderr and logging continues stderr-only — a logging failure
never fails application startup. When logging is disabled, no log file is
created at all.

## Enabling debug logging

### Normal binary

Set `SKYFILES_DEBUG` to a truthy value before starting the app or daemon:

```bash
SKYFILES_DEBUG=1 skyfilesd serve     # daemon in the foreground
SKYFILES_DEBUG=1 ./bin/skyfiles      # desktop app (daemon inherits it)
```

Truthy values are `1`, `true`, `yes`, `on` (case-insensitive). Explicitly
falsy values (`0`, `false`, `no`, `off`) disable logging.

### Debug build (`skydebug` build tag)

Binaries built with the `skydebug` build tag enable debug logging by
default, unless `SKYFILES_DEBUG` is explicitly falsy:

```bash
go build -tags skydebug -o bin/skyfilesd ./cmd/skyfilesd
SKYFILES_DEBUG=0 ./bin/skyfilesd serve   # silence a debug build
```

For the Wails desktop build, pass the tag through `EXTRA_TAGS` (for example
`EXTRA_TAGS="skydebug,skyfuse,fuse3" wails3 build` on Linux). CI debug
artifacts are produced by the release workflow with the `skydebug` tag;
they behave exactly like a local `skydebug` build.

### Log location

The log always lives under the data root's `logs` directory:

| OS | Path |
| --- | --- |
| Windows | `%LOCALAPPDATA%\SkyFiles\logs\debug.log` |
| macOS | `~/Library/Application Support/SkyFiles/logs/debug.log` |
| Linux | `~/.local/share/skyfiles/logs/debug.log` (or `$XDG_DATA_HOME/skyfiles/logs/debug.log`) |

With `SKYFILES_HOME` set (tests/development), it is
`$SKYFILES_HOME/logs/debug.log`.

### Frontend console

In the webview (or `npm run dev` preview), debug logging is enabled by any
of:

- URL parameters `?debug=1` or `?wailsDebug=1`,
- `localStorage["skyfiles.debug"] = "1"`, or
- `window.__SKYFILES_DEBUG__ = true` from the devtools console.

Frontend lines appear in the console as `[skyfiles:<scope>] ...` (for
example `[skyfiles:rpc]`, `[skyfiles:bootstrap]`, `[skyfiles:upload]`,
`[skyfiles:media]`). Wails RPC calls log the method name, an argument
summary (key names/sizes only), the result (`ok` or error code), and the
duration. Open the webview devtools console to read them.

## Privacy and redaction

Debug logging is defense-in-depth redacted, but callers are expected never
to pass secrets in the first place. The following are **never** written to
debug logs:

- daemon bearer tokens, mount/WebDAV tokens, and media/transcode tokens
  (tokenized media URLs appear as `/media/***` / `/transcode/***`),
- `Authorization` header values, OAuth codes/states, client secrets,
  access/refresh tokens, passwords, API/access/secret keys (JSON, form,
  query, and header values are replaced with `***`),
- request/response bodies, file contents, chunk data, and provider
  signatures (signed-URL query strings are stripped entirely), and
- vault contents or account credential values (config logging records only
  account ids, providers, aliases, and key counts).
- the user's home-directory path prefix (collapsed to `~` in every line).

Even so, treat a debug log as sensitive local data: it contains local paths,
file names, and provider hostnames. Scan it before attaching it to a bug
report, and prefer sharing only the lines around the failure.

## Categories

| Category | Covers |
| --- | --- |
| `app` | process startup (desktop shell and `skyfilesd serve`) |
| `daemon` | daemon start/stop (URL only, never the token), each API call's method/duration/result code, auth failures |
| `oauth` | sign-in flow state transitions, token refresh outcomes (no codes/tokens) |
| `upload` | chunked upload session lifecycle, staged-upload journal/checkpoint decisions, provider resumable-vs-fallback choice, integrity failures |
| `transfer` | download start/resume decisions (journal, done offset, prefix-hash validity, ETag/size changes), retries, verification, publish |
| `ops` | file handles (open/create/write throttled/flush/truncate/close/abort), upload/download/mkdir/delete/move/copy, pin/unpin |
| `locks` | lease acquire allowed/denied, release, expiry, mutation/rename blocks (holder surface/path/mode) |
| `config` | store open (data-root path only), account add/remove/update (ids/providers/aliases only), non-secret settings, vault updates (account id only), favorites/recent |
| `cache` | eviction decisions and summaries, cache clears |
| `thumbnail` | thumbnail cache hits, generation, provider-preview conversion |
| `media` | ffprobe summaries, ffmpeg thumbnail/transcode start and exit (sanitized input URLs, curated args) |
| `mount` | mount/unmount/shutdown, FUSE and WebDAV start/stop, WebDAV auth failures |
| `provider` | S3/Google/Dropbox/OneDrive resumable-upload start/resume/part/verified, local upload high level |
| `http` | one line per provider HTTP attempt: method, host, sanitized URL (no query), status, duration |
| `appservice` | Wails bridge `Call` method/duration/result code (never args or results) |
| `uninstall` | cleanup plan (mode/counts/sizes) and execution (removed counts, freed bytes, warnings) |

Per-byte and per-chunk spam is avoided: handle writes are throttled,
cache hits are not logged (evictions and clears are), OAuth pending polls
are silent (terminal transitions are logged), and media requests log one
summary line per request rather than per chunk.

## Example workflow

1. Reproduce the problem with debug logging enabled, for example:

   ```bash
   SKYFILES_DEBUG=1 skyfilesd serve
   # in another terminal:
   tail -f ~/.local/share/skyfiles/logs/debug.log
   ```

2. Perform the failing action (upload, mount, sign-in, playback) and watch
   for `WARN` lines and the relevant category. A typical failed download:

   ```text
   2026-12-18T12:00:00Z DEBUG [transfer] download start account=acc_1 remote=/Docs/report.pdf dest=/home/user/report.pdf chunkSize=8388608 expectedSize=0 etagPresent=true
   2026-12-18T12:00:01Z DEBUG [transfer] download resume discarded remote=/Docs/report.pdf journalValid=true sameVersion=false journalDone=8388608 journalSize=9000000 etagChanged=true
   2026-12-18T12:00:02Z DEBUG [daemon] call method=transfers.download durationMs=2100 ok=true
   ```

3. Correlate frontend `?debug=1` console lines (`[skyfiles:rpc]`) with
   daemon `[daemon] call` lines by method and duration to see whether a
   failure is in the UI adapter, the Wails bridge (`[appservice]`), or the
   daemon/engine.

## Collecting logs for a bug report

Attach, when relevant:

- `debug.log` and `debug.log.1` from the logs directory in the table above
  (plus the frontend console paste when the UI misbehaves),
- the SkyFiles version (`skyfilesd version`, or the app version shown in
  Settings/About) and your OS,
- the exact steps that reproduce the issue, and the approximate timestamp
  of the failure in the log.

Remove or redact anything you spot that identifies your accounts or local
paths before posting publicly. Logs stay on your machine until you share
them; SkyFiles sends no telemetry.
