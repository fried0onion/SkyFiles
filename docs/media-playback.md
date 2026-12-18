# SkyFiles Media Playback

SkyFiles plays video **in-app** inside the SkyFiles window. The pipeline has
three pieces: daemon-side media endpoints (`/media/<token>` and
`/transcode/<token>`), ffprobe-based compatibility probing, and the React
`VideoPlayer` modal. The user-facing engine setting is `auto`, `mpv` or
`transcode`.

**Current MPV status:** MPV is **not physically bundled or integrated** in this
build. The `mpv` setting is forward-looking UI/configuration; selecting it
currently falls back to in-app WebView direct playback or local ffmpeg
transcode and displays a note that the embedded native host activates when
available. A native embedded MPV host (libmpv/native surface per OS) is planned
and must render inside the SkyFiles window, never open an external MPV window.
A default `mpv` executable fallback is not implemented. Details and acceptance
criteria are below and in [roadmap.md](roadmap.md).

Related documents: [architecture.md](architecture.md),
[design.md](design.md), [daemon-api.md](daemon-api.md),
[security.md](security.md), [improvements.md](improvements.md).

## 1. Engine setting

`config.Settings.VideoPlayerEngine` persists `auto | mpv | transcode`
(`auto` default). The Settings page → **Video playback** section exposes a
segmented selector:

| Setting | UI label and intent | Current implementation |
| --- | --- | --- |
| `auto` | Auto (OS/WebView + in-app fallback) — hardware decode for compatible files, local ffmpeg transcode otherwise | Chooses direct `/media` playback when the probe says `webViewCompatible`, otherwise `/transcode`; direct playback errors also fall back automatically to transcode at the current position |
| `transcode` | Local transcode — always play through the in-app ffmpeg transcoder | Uses `/transcode` whenever a transcode URL exists, otherwise direct `/media` |
| `mpv` | MPV (not yet available) — native embedded engine planned; stays inside the SkyFiles window | **Not shipped yet.** Player uses direct `/media` when present, otherwise `/transcode`, labels the path "MPV (not yet available)", and notes that MPV is not bundled yet and currently falls back in-app. Playback remains in-app; no external player is launched |

The Settings copy states that all playback happens inside SkyFiles, Auto uses
OS/WebView hardware decode for compatible files and falls back to local ffmpeg
transcode in-app, the future embedded MPV engine will use the native engine
*where available* (it is not bundled yet), and SkyFiles never opens an
external player. The UI also notes that
external player windows are never launched by default.

**External default-app opening status:** the context menu exposes **Open**
for files that are not images/videos, but in the current real Wails adapter
`openFile` only records a recent entry and returns a guidance toast; it does
not launch the OS default application yet. The browser mock simulates
"Opening ... in its default app (demo)". The video engine never invokes an
external player by default, and a future optional "Open with default app"
action (lease-aware, never used by the player engine automatically) is tracked
in [roadmap.md](roadmap.md) and [improvements.md](improvements.md).

## 2. Media token and proxy security

`media.info` and `media.url` issue a per-file random token:

- Token generation: 32 random bytes hex-encoded (64 hex characters), stored
  only in the daemon's in-memory `mediaTokens` map for the current daemon run.
  Tokens are never persisted, written to disk, or logged, and all tokens vanish
  when the daemon stops or restarts.
- Session expiry: idle TTL 3 minutes refreshed on each `/media` or `/transcode`
  access; maximum absolute lifetime 4 hours from creation. Expired tokens are
  deleted on access and by a janitor goroutine every 30 seconds. Expired or
  unknown tokens return `404 stream expired`.
- Scope: a token is bound to one normalized unified VFS path (plus optional
  caller-supplied `sessionId` and `surface` for audit context). `media.info`
  stats the path first and rejects the virtual root. Media requests open a read
  handle/lease with surface `media` and session `media:<token[:12]>`, so cache
  and lease rules still apply.
- Loopback binding only: the daemon listens on `127.0.0.1`, and `/media` and
  `/transcode` reject requests whose `Host` is not `127.0.0.1` or `localhost`.
  The daemon bearer token is **not** required for media URLs; possession of the
  unguessable token is the capability. Responses use `Cache-Control: no-store`,
  `Referrer-Policy: no-referrer`, and `X-Content-Type-Options: nosniff`.
- ffmpeg/ffprobe input validation: `ValidatePlaybackURL` accepts only
  `http`/`https` URLs whose host is `127.0.0.1`, `localhost` or `::1`, with no
  opaque part, userinfo, fragment, percent-encoded host or control characters.
  `validateTranscodeInput` also accepts local filesystem paths only if they
  resolve (including symlinks) inside the SkyFiles data root; other URL schemes
  and paths outside the root are rejected. Arguments are passed as an argument
  slice, never through a shell, and child processes use `paths.ChildEnv` and a
  working/temp directory under `<data root>/tmp/media/`.
- Token revocation: tokens expire by idle/max lifetime and disappear on daemon
  shutdown; there is no explicit API to revoke a single token yet.

## 3. Probing with ffprobe

`media.info` (`internal/daemon/server.go` → `media.Service.ProbeURL`):

1. Normalizes and stats the unified path. Root `"/"` returns an
   invalid-request error; provider/stat errors propagate.
2. Creates a media token and builds `mediaUrl = <daemon>/media/<tok>` and
   `transcodeUrl = <daemon>/transcode/<tok>`.
3. Calls `ProbeURL(mediaUrl)` with a 45 second timeout. `probePlayback` runs
   `ffprobe -v error -print_format json -show_format -show_streams -timeout
   20000000 -rw_timeout 20000000 <loopback-url>` with working directory
   `<root>/tmp`, child temp env, and 5 second wait delay. ffprobe reads a
   bounded amount through the media proxy/cache; no full download is required.
4. Parses format and stream JSON:
   - selects the first non-attached-picture video stream (falling back to the
     first video stream for dimensions/codecs only if no display stream
     exists);
   - records first audio codec, audio stream count and subtitle stream count;
   - derives duration from format, video, audio, then any stream;
   - derives bitrate from format, video, audio, or size/duration fallback;
   - normalizes container names (`mp4`, `webm`, `matroska`, `avi`, `flv`,
     `mpegts`, `asf`, `mpeg`, `ogg`, `mp3`, `wav`, `flac`, ...);
   - combines format names and the first audio/video codecs into
     `PlaybackInfo`.
5. Evaluates conservative WebView compatibility (`webViewCompatible`,
   `recommendedEngine`, `reason`). If probing fails (ffprobe unavailable or
   probe error), the daemon falls back to extension heuristics:
   - `.mp4`, `.m4v`, `.mov`, `.webm` → `webViewCompatible: true`,
     `recommendedEngine: "webview"`, reason "codec probe unavailable; trying
     direct webview playback";
   - everything else → `webViewCompatible: false`,
     `recommendedEngine: "transcode"`, reason "codec probe unavailable; using
     in-app local transcode";
   - non-`ErrNotSupported` probe errors are appended to the reason.
6. Returns `{path, mediaUrl, transcodeUrl, playback, engine, expiresAt,
   hwEncoders}`. `engine` echoes `Settings.VideoPlayerEngine`; `hwEncoders` is
   the cached ffmpeg `-encoders` list filtered to H.264 encoders
   (`libx264`, `libopenh264`, `h264_*`). Hardware encoder flags are validated
   syntactically only; no GPU is available in this environment to verify
   runtime encoder availability.

`PlaybackInfo` fields: `path`, `container`, `videoCodec`, `audioCodec`,
`width`, `height`, `durationSec`, `bitrate`, `subtitleStreams`, `audioStreams`,
`webViewCompatible`, `recommendedEngine` (`webview` | `transcode` | `mpv`),
`reason`, `containerFormats`.

## 4. Direct playback through `/media/<token>`

`GET|HEAD /media/<token>` streams the file through `ops.Engine.Open`/`Read`
(and therefore the cache, leases and provider ranged reads) with HTTP range
support:

- Sets `Content-Type` from provider MIME type or filename extension, falling
  back to `application/octet-stream`; always sends `Accept-Ranges: bytes`.
- `Range: bytes=start-end`, `bytes=start-` and suffix `bytes=-N` are supported;
  multiple ranges are not. Invalid or unsatisfiable ranges return `416` with
  `Content-Range: bytes */<size>`. Unsatisfiable cases include negative start
  or start beyond file size.
- Returns `206 Partial Content` with `Content-Range` for valid ranges, or `200`
  for full GET/HEAD. `Content-Length` is set. Zero-byte files return `200` with
  length 0.
- Streams in 512 KiB chunks (`Engine.Read` caps per-call reads), flushing each
  write; if a cache/provider read fails mid-stream after headers are sent, the
  response is truncated and the client sees a playback error (the player then
  falls back/retries).
- Opens/closes a media read handle per request; the underlying lease is
  released when the handle closes. Playback itself is not written to transfer
  activity history.

## 5. In-app ffmpeg transcode through `/transcode/<token>`

When direct playback is unsuitable or fails at runtime, the player uses the
same token on `/transcode/<token>`. The endpoint accepts `GET` or `HEAD` and
query parameters:

| Parameter | Values | Behavior |
| --- | --- | --- |
| `start` | seconds as float | Input seek (`-ss <seconds>` before `-i`). Values `< 0`, `> 86400` (24 hours), invalid or absent become 0. Frontend seeks by integer seconds. |
| `quality` | `480`, `480p`, `720`, `720p` (default), `1080`, `1080p`, `original` | Max output height; `original` means no scaling (`MaxHeight=0`). Bitrate defaults: ≤480 → 1200 kbps, 720 → 2800 kbps, ≥1080 → 5000 kbps, original → 0 (CRF/CQ/global-quality mode where supported). |
| `hw` | `auto` (default), `none`, `videotoolbox`, `nvenc`, `qsv`, `amf`, `vaapi` | Selects encoder: `h264_videotoolbox`, `h264_nvenc`, `h264_qsv`, `h264_amf`, `h264_vaapi`, or software `libx264`. **Note:** `auto` currently normalizes to `none` (software `libx264`); real hardware auto-selection is not implemented yet. Unknown values fail with a not-supported error only at argument-building level; the endpoint does not currently validate/return a distinct 400 for an unknown `hw` (it reports transcode unavailable from `StartTranscode`). |

The ffmpeg command is always an argument slice:

```text
ffmpeg -hide_banner -loglevel error -nostdin
  [-vaapi_device /dev/dri/renderD128]        # vaapi only
  [-ss <start>]                               # if start > 0
  -i <loopback /media URL or local path inside data root>
  -map 0:v:0 -map 0:a:0? -sn -dn
  -c:v <libx264 | h264_videotoolbox | h264_nvenc | h264_qsv | h264_amf | h264_vaapi>
  <encoder-specific pix_fmt/bitrate/quality/preset flags>
  [-vf scale=-2:'min(ih,<maxHeight>)'[,format=nv12,hwupload for vaapi]]
  -c:a aac -b:a 128k -ac 2
  -threads 0
  -movflags frag_keyframe+empty_moov+default_base_moof
  -f mp4 pipe:1
```

Details:

- Software `libx264` uses preset `veryfast`, profile `high`, pixel format
  `yuv420p`, target bitrate when set or CRF 23 for `original`.
- VideoToolbox sets `yuv420p` and bitrate; NVENC sets `yuv420p` and bitrate or
  `-cq 23`; QSV sets bitrate or `-global_quality 23`; AMF sets `yuv420p` and
  bitrate; VAAPI uses `/dev/dri/renderD128`, `format=nv12,hwupload` and
  bitrate. No deinterlacing, HDR tone mapping, multi-audio selection, subtitle
  burn-in or bitrate/quality override UI is implemented yet.
- Audio is always AAC stereo at 128 kbps; `-map 0:a:0?` makes audio optional,
  but the video map requires a video stream, so compatibility evaluation
  requires a video codec and treats audio-only media as needing/direct
  unsupported (no dedicated audio player).
- Output is fragmented MP4 written to stdout and copied to the HTTP response
  in 64 KiB flushed chunks with `Content-Type: video/mp4`. Response headers
  include `Cache-Control: no-store`, `Referrer-Policy: no-referrer`,
  `X-Content-Type-Options: nosniff`, `X-SkyFiles-Engine: ffmpeg-in-app` and
  `X-SkyFiles-Quality: <height>p`. `HEAD` runs validation/process setup, sends
  headers, and returns without copying stdout (the request context is then
  cancelled and the process cleaned up).
- ffmpeg runs with a working directory under `<data root>/tmp/media/`
  (`transcode-*`) that is removed after the process exits, waits up to 5
  seconds (`WaitDelay`) on cancellation, and writes bounded stderr (8 KiB)
  for error reporting. Request cancellation kills the process. No source file
  is downloaded in full; ffmpeg reads the loopback input on demand by ranges.
- No transcoded output is cached on disk or uploaded. Transcoding is CPU/GPU
  work local to the machine; no cloud transcoding is involved.

### Seeking semantics

- **Direct mode:** the player sets `video.currentTime`; the WebView issues
  range requests to `/media/<token>`.
- **Transcode mode:** seeking reloads the `transcodeUrl` with
  `?start=<floor(seconds)>` (via `withTranscodeStart`), resetting the
  `<video>` element and starting a new ffmpeg process with input seek. The
  displayed duration is `knownDuration` (from probe `durationSec` or mock
  preview duration) when available, or remaining duration plus the seek
  offset. Seek is accurate to input `-ss` keyframe behavior and stream
  restart; there is no byte-range seek within the fragmented MP4 stream.
- Direct playback errors automatically switch to transcode **at the current
  time**: the frontend sets the fallback strategy, reloads with `start`,
  shows the "Local transcode fallback" badge, and keeps a manual **Try local
  transcode** action in the error panel. **Retry** reloads the current
  strategy (preserving position in transcode mode). If no transcode URL
  exists, an error panel explains the failure with retry only.

## 6. OS/WebView compatibility matrix

The rules below are what `evaluatePlaybackCompatibility` implements. They are
conservative, capability-level checks based on container names and codec
names; actual decoding also depends on the OS media stack and WebView build.
Direct playback failure always has the automatic transcode fallback.

| Attribute | Direct WebView playback accepted by probe | Notes |
| --- | --- | --- |
| Container | MP4 family (`mp4`, `mov`, `m4v` format names); WebM only when format contains `webm` and the file extension is not `mkv` | MKV/Matroska is always rejected for direct playback ("container matroska (MKV) is not supported by the app webview"). AVI, FLV, MPEG-TS, ASF/WMV, MPEG, OGG, MP3, WAV, FLAC and other formats are rejected → transcode. |
| Video codec | H.264 (`h264`) | VP8/VP9 accepted with the note "VP8/VP9 playback depends on the system webview" (and WebM container rules). AV1 is rejected explicitly. HEVC/H.265, ProRes, MPEG-2/4, WMV, etc. are rejected → transcode. A file with no video stream is rejected ("no video stream found"). |
| Audio codec | none (silent), AAC, MP3, Opus, Vorbis | AC3, EAC3, DTS, FLAC, ALAC and other codecs are rejected → transcode. Only the first audio stream's codec is checked; alternate language tracks are not presented. |
| Subtitles | Not rendered in direct mode | Probe counts `subtitleStreams` and the reason notes "embedded subtitles are not shown in direct mode". Transcode strips subtitles (`-sn`); sidecar subtitles are not loaded yet. |
| Output fallback | Always H.264 + AAC in fragmented MP4 (when ffmpeg is available) | Handles MKV, HEVC, AC3, etc. by decoding locally and re-encoding. |

Operating-system expectations (conservative; verify on real hardware before
relying on direct playback):

| Platform | WebView media stack | Conservative expectation |
| --- | --- | --- |
| macOS | WKWebView + AVFoundation | H.264/AAC MP4 plays directly in typical builds; WebM/VP9/Opus depends on OS/WebKit version; other containers/codecs transcode |
| Windows | WebView2 + Media Foundation | H.264/AAC MP4 plays directly in typical builds; VP8/VP9/Opus in WebM depends on WebView2/runtime codecs; HEVC/AC3 etc. transcode |
| Linux | WebKitGTK + GStreamer plugins | H.264/AAC playback depends on installed GStreamer plugins (for example `gstreamer1.0-libav`/plugins-bad variants vary by distribution); VP8/VP9/Opus also depends on plugins; probe rules are necessary conditions, not a guarantee; runtime error falls back to ffmpeg transcode |

Automated tests cover probe classification of generated H.264/AAC MP4
(`webview`) and H.264/AC3 MKV (`transcode`), URL validation, transcode
arguments, real ffmpeg fragmented-MP4 output with temp cleanup, hardware
encoder listing syntax, and the daemon `media.info`/`/media`/`/transcode`
round trip on Linux. They do not validate every OS WebView codec combination;
manual QA on macOS and Windows is still required.

## 7. Frontend player architecture

`frontend/src/components/VideoPlayer.tsx` is rendered by the Lightbox for
video files. It chooses a strategy:

1. No `mediaUrl` and no `transcodeUrl` → **demo** simulated playback (mock
   backend; shows "Demo playback" and a 120 second or preview-duration
   timeline advanced by a local timer; clearly not real playback).
2. Engine `transcode` and `transcodeUrl` present → **transcode**; otherwise
   direct if available.
3. Engine `mpv` → direct if `mediaUrl` present, else transcode; labels the
   engine "MPV (not yet available)" with a not-bundled-yet fallback note
   (see Section 1).
4. Engine `auto` → direct when `playback.webViewCompatible && mediaUrl`;
   else transcode when `transcodeUrl`; else direct when `mediaUrl`; else demo.

The real adapter enriches video-typed files by calling `media.info` (per file,
with the UI session) and attaching `mediaUrl`, `transcodeUrl` and `playback` to
the `RemoteFile`. The mock backend supplies mock `PlaybackInfo` and empty media
URLs so the player uses demo mode.

Player behavior:

- `<video>` element with `playsInline`, `preload="auto"`, source keyed by
  strategy/URL/reload nonce so strategy switches and transcode seeks recreate
  the element; `crossOrigin` is not set.
- State machine covers loading/buffering, playing/paused, error, strategy
  switch and fallback badge; `onLoadedMetadata` reconciles duration for direct
  and transcode (`base + element duration` when probe duration is missing);
  `onTimeUpdate` adds the transcode offset; `onEnded` pins the timeline to the
  end.
- Controls: click/double-click stage to play/fullscreen, center play button,
  timeline scrubber (transcode mode shows a local scrub value while dragging
  and commits a seek on pointer/touch/key release/blur; direct mode seeks
  immediately), play/pause, mute, volume, video codec chip, fullscreen toggle;
  timeline step is 1 second in transcode mode and 0.1 seconds in direct/demo.
- On direct `onError` with a transcode URL available, it switches to transcode
  at the current offset and shows "Local transcode fallback". Error messages
  map media error codes (network, decode, unsupported source) and offer **Try
  local transcode** (when not already transcoding) and **Retry**.
- Modal chrome: Lightbox header shows provider glyph, file name, cloud,
  video codec and "in-app player" subtitle, plus Download, Copy path and Close.
  Escape closes the lightbox unless a fullscreen element is active; clicking
  the backdrop closes it.

## 8. ffmpeg/ffprobe availability and packaging

- Binary resolution (`media.New`): `SKYFILES_FFMPEG`/`SKYFILES_FFPROBE` env
  override; otherwise a binary next to the current executable; otherwise
  `PATH` lookup. A tool is "usable" if it exists, is not a directory, and is
  executable (on Windows existence suffices).
- If ffmpeg is unavailable, the media service is disabled: thumbnail requests
  return unavailable/not-supported errors and `/transcode` returns `503
  transcode unavailable`. Probe fails and `media.info` uses extension
  heuristics; direct playback may still work.
- **Development builds require ffmpeg and ffprobe on `PATH` (or env/sibling
  override).** Release installers (Linux `.deb`/AppImage, Windows NSIS, macOS
  DMG) and Dev Builds archives fetch and bundle ffmpeg/ffprobe best-effort
  beside the app/daemon where a portable or platform-matching build is
  available; if bundling fails the UI still works with probing/thumbnails
  disabled and macOS records the reason in `FFMPEG_NOT_BUNDLED.txt`. Bundled
  binaries are not yet checksum-verified at startup; verified per-platform
  binaries with checksums are planned (see [roadmap.md](roadmap.md) and
  [improvements.md](improvements.md)).
- ffmpeg licensing (GPL vs LGPL builds, codec patents) and MPV licensing
  (GPLv2+ or LGPL mode) are noted in [improvements.md](improvements.md) and must
  be resolved for distributable release bundles.

## 9. MPV design and current status

The long-term plan is an **embedded native MPV host** integrated into the
SkyFiles window per OS (for example libmpv with a native rendering surface in
the Wails/webview host: NSView/AVLayer on macOS, child HWND/Direct3D surface on
Windows, GTK/EGL/Wayland surface on Linux). It must:

- render inside the SkyFiles window's player region; never spawn or focus an
  external MPV window or terminal;
- work offline and stream from the same loopback media endpoints or cache,
  supporting formats WebView cannot decode directly without starting a full
  re-encode where MPV can decode them natively;
- expose play/pause/seek/volume/fullscreen and render subtitles/audio-track
  selection cleanly;
- degrade to the existing Auto/transcode in-app path when the native host or
  libmpv is unavailable;
- ship with clear licensing/attribution (MPV is GPLv2+ by default or LGPL mode
  when built with the appropriate configuration; libmpv linking mode must be
  chosen deliberately).

**Not implemented in this build:**

- MPV is not bundled, linked, or dynamically loaded; no libmpv integration or
  native surface host exists.
- There is no default `mpv` executable fallback (and none should be added that
  opens an external window).
- The `mpv` setting persists and appears in the UI, but the player uses the
  direct/transcode in-app path with a conditional note. The UI label "Bundled
  MPV" is accurate only as a future destination; [improvements.md](improvements.md)
  suggests clarifying or disabling the option until the host exists.

See [roadmap.md](roadmap.md) for the phased acceptance criteria for embedded
MPV, subtitle support, hardware encoder auto-selection, codec matrix work and
bundled media tools.
