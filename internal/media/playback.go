package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const (
	probePlaybackTimeout  = 45 * time.Second
	probeNetworkTimeoutUS = "20000000" // 20s, ffprobe/ffmpeg I/O timeout in microseconds
	transcodeStderrLimit  = 8 << 10
	defaultAudioKbps      = 128
	vaapiDefaultDevice    = "/dev/dri/renderD128"
)

// ValidatePlaybackURL checks that raw is an HTTP(S) URL pointing at a loopback
// host (127.0.0.1, localhost or ::1). Playback endpoints only ever talk to the
// local daemon; rejecting every other scheme/host, credentials, fragments and
// control characters keeps ffprobe/ffmpeg from being pointed at arbitrary
// network or local targets.
func ValidatePlaybackURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("%w: empty playback URL", model.ErrInvalidPath)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: playback URL contains control characters", model.ErrInvalidPath)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid playback URL: %v", model.ErrInvalidPath, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported playback URL scheme %q (only http/https are allowed)", model.ErrInvalidPath, u.Scheme)
	}
	if u.Opaque != "" || u.Host == "" {
		return fmt.Errorf("%w: playback URL must include a host", model.ErrInvalidPath)
	}
	if u.User != nil {
		return fmt.Errorf("%w: credentials in playback URLs are not allowed", model.ErrInvalidPath)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%w: fragments in playback URLs are not allowed", model.ErrInvalidPath)
	}
	if strings.Contains(u.Host, "%") {
		return fmt.Errorf("%w: unsupported playback URL host", model.ErrInvalidPath)
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("%w: playback URL host %q is not loopback", model.ErrInvalidPath, host)
	}
	return nil
}

func pathWithinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// canonicalizePath evaluates symlinks in the longest existing ancestor of p
// (or p itself) and appends any nonexistent trailing segments, so paths can
// be compared across symlink differences such as macOS /var -> /private/var
// or Windows short (RUNNER~1) vs long (runneradmin) temp names.
func canonicalizePath(p string) string {
	cur := p
	var suffix []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
	}
	eval, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return p
	}
	resolved := eval
	for _, seg := range suffix {
		resolved = filepath.Join(resolved, seg)
	}
	return resolved
}

// resolveLocalMediaPath validates that localPath lives inside layout.Root. It
// resolves symlinks when the path exists so a link cannot escape the data root.
func (s *Service) resolveLocalMediaPath(localPath string, requireFile bool) (string, error) {
	if s == nil {
		return "", fmt.Errorf("%w: media service unavailable", model.ErrUnavailable)
	}
	p := strings.TrimSpace(localPath)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: model.ErrInvalidPath}
	}
	if strings.Contains(p, "://") {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: fmt.Errorf("%w: unsupported input URL scheme", model.ErrInvalidPath)}
	}
	absPath, err := filepath.Abs(p)
	if err != nil {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: err}
	}
	if s.layout.Root == "" {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: model.ErrInvalidPath}
	}
	rootAbs, err := filepath.Abs(s.layout.Root)
	if err != nil {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: err}
	}
	canonicalRoot := canonicalizePath(rootAbs)
	// Compare canonical (symlink-evaluated) forms on both sides: the root
	// may itself sit under a symlinked temp dir (/var -> /private/var on
	// macOS, short names on Windows), and a lexical absPath would then
	// spuriously fail the containment check — or escape it via a link.
	canonicalPath := canonicalizePath(absPath)
	if !pathWithinRoot(canonicalRoot, canonicalPath) {
		return "", &model.PathError{Op: "playback", Path: localPath, Err: fmt.Errorf("%w: path is outside the SkyFiles data root", model.ErrInvalidPath)}
	}
	if requireFile {
		st, serr := os.Stat(canonicalPath)
		if serr != nil {
			return "", &model.PathError{Op: "playback source", Path: localPath, Err: serr}
		}
		if st.IsDir() {
			return "", &model.PathError{Op: "playback source", Path: localPath, Err: model.ErrNotFile}
		}
	}
	return absPath, nil
}

func (s *Service) validateTranscodeInput(input string, requireFile bool) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty media input", model.ErrInvalidPath)
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if err := ValidatePlaybackURL(trimmed); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	if strings.Contains(trimmed, "://") {
		return "", fmt.Errorf("%w: unsupported media input scheme", model.ErrInvalidPath)
	}
	return s.resolveLocalMediaPath(trimmed, requireFile)
}

func extensionFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(filepath.Ext(u.Path))
}

type probeStream struct {
	CodecType   string            `json:"codec_type"`
	CodecName   string            `json:"codec_name"`
	Profile     string            `json:"profile"`
	Width       int               `json:"width"`
	Height      int               `json:"height"`
	BitRate     string            `json:"bit_rate"`
	Duration    string            `json:"duration"`
	Tags        map[string]string `json:"tags"`
	Disposition struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
}

type probeFormat struct {
	FormatName string            `json:"format_name"`
	Duration   string            `json:"duration"`
	BitRate    string            `json:"bit_rate"`
	Size       string            `json:"size"`
	Tags       map[string]string `json:"tags"`
}

type probeOutput struct {
	Format  probeFormat   `json:"format"`
	Streams []probeStream `json:"streams"`
}

// ProbeURL probes a loopback HTTP(S) media endpoint with the bundled ffprobe
// and reports codecs, container and the recommended in-app playback engine.
// The URL is validated with ValidatePlaybackURL before ffprobe runs.
func (s *Service) ProbeURL(ctx context.Context, inputURL string) (*model.PlaybackInfo, error) {
	if err := ValidatePlaybackURL(inputURL); err != nil {
		return nil, err
	}
	info, err := s.probePlayback(ctx, inputURL, extensionFromURL(inputURL))
	if err != nil {
		return nil, err
	}
	info.Path = inputURL
	return info, nil
}

// ProbeFile probes a local media file located inside the SkyFiles data root.
// Paths and symlinks that resolve outside the data root are rejected before
// ffprobe is started.
func (s *Service) ProbeFile(ctx context.Context, localPath string) (*model.PlaybackInfo, error) {
	resolved, err := s.resolveLocalMediaPath(localPath, true)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	info, err := s.probePlayback(ctx, resolved, ext)
	if err != nil {
		return nil, err
	}
	info.Path = localPath
	return info, nil
}

func (s *Service) probePlayback(ctx context.Context, input, extHint string) (*model.PlaybackInfo, error) {
	if s == nil || s.ffprobePath == "" || !toolUsable(s.ffprobePath) {
		return nil, fmt.Errorf("%w: ffprobe is not available", model.ErrUnavailable)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.layout.Tmp, 0o700); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, probePlaybackTimeout)
	defer cancel()
	args := []string{
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-timeout", probeNetworkTimeoutUS,
		"-rw_timeout", probeNetworkTimeoutUS,
		input,
	}
	debuglog.Logf("media", "probe start input=%s", debuglog.Redact(input))
	probeStarted := time.Now()
	cmd := exec.CommandContext(runCtx, s.ffprobePath, args...)
	cmd.Dir = s.layout.Tmp
	cmd.Env = paths.ChildEnv(s.layout)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		debuglog.Warnf("media", "probe failed input=%s durationMs=%d err=%v", debuglog.Redact(input), time.Since(probeStarted).Milliseconds(), err)
		if runCtx.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, runCtx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[:600]
		}
		if msg != "" {
			return nil, fmt.Errorf("ffprobe: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("ffprobe: %w", err)
	}

	var parsed probeOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	if len(parsed.Streams) == 0 && strings.TrimSpace(parsed.Format.FormatName) == "" {
		return nil, fmt.Errorf("ffprobe: no media streams")
	}

	info := &model.PlaybackInfo{}
	info.ContainerFormats = splitFormatNames(parsed.Format.FormatName)

	audioStreams, subtitleStreams := 0, 0
	var selectedVideo, firstAudio *probeStream
	var fallbackVideo *probeStream
	for i := range parsed.Streams {
		st := &parsed.Streams[i]
		switch st.CodecType {
		case "video":
			if fallbackVideo == nil {
				fallbackVideo = st
			}
			if st.Disposition.AttachedPic == 0 && selectedVideo == nil {
				selectedVideo = st
			}
		case "audio":
			audioStreams++
			if firstAudio == nil {
				firstAudio = st
			}
		case "subtitle":
			subtitleStreams++
		}
	}
	if selectedVideo == nil {
		selectedVideo = fallbackVideo
	}
	if selectedVideo != nil && selectedVideo.Disposition.AttachedPic == 0 {
		info.VideoCodec = strings.ToLower(strings.TrimSpace(selectedVideo.CodecName))
		info.Width = selectedVideo.Width
		info.Height = selectedVideo.Height
	}
	if firstAudio != nil {
		info.AudioCodec = strings.ToLower(strings.TrimSpace(firstAudio.CodecName))
	}
	info.AudioStreams = audioStreams
	info.SubtitleStreams = subtitleStreams
	info.DurationSec = parseDuration(parsed.Format.Duration, selectedVideo, firstAudio, parsed.Streams)
	info.Bitrate = parseBitrate(parsed.Format, selectedVideo, firstAudio, info.DurationSec)
	info.Container = simplifyContainer(info.ContainerFormats, parsed.Format.FormatName, extHint, info.VideoCodec)

	info.WebViewCompatible, info.RecommendedEngine, info.Reason = evaluatePlaybackCompatibility(info, parsed.Format.FormatName, extHint)
	debuglog.Logf("media", "probe done input=%s container=%s videoCodec=%s audioCodec=%s webViewCompatible=%t engine=%s durationSec=%.2f width=%d height=%d durationMs=%d", debuglog.Redact(input), info.Container, info.VideoCodec, info.AudioCodec, info.WebViewCompatible, info.RecommendedEngine, info.DurationSec, info.Width, info.Height, time.Since(probeStarted).Milliseconds())
	return info, nil
}

func splitFormatNames(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseFloatPositive(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}

func parseDuration(formatDuration string, video, audio *probeStream, streams []probeStream) float64 {
	if d := parseFloatPositive(formatDuration); d > 0 {
		return d
	}
	if video != nil {
		if d := parseFloatPositive(video.Duration); d > 0 {
			return d
		}
	}
	if audio != nil {
		if d := parseFloatPositive(audio.Duration); d > 0 {
			return d
		}
	}
	for i := range streams {
		if d := parseFloatPositive(streams[i].Duration); d > 0 {
			return d
		}
	}
	return 0
}

func parseBitrate(format probeFormat, video, audio *probeStream, durationSec float64) int64 {
	parseInt := func(raw string) int64 {
		v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || v <= 0 {
			return 0
		}
		return v
	}
	if v := parseInt(format.BitRate); v > 0 {
		return v
	}
	if video != nil {
		if v := parseInt(video.BitRate); v > 0 {
			return v
		}
	}
	if audio != nil {
		if v := parseInt(audio.BitRate); v > 0 {
			return v
		}
	}
	if size := parseInt(format.Size); size > 0 && durationSec > 0 {
		return int64(float64(size) * 8 / durationSec)
	}
	return 0
}

func simplifyContainer(formats []string, rawFormat, extHint, videoCodec string) string {
	has := func(name string) bool {
		for _, f := range formats {
			if f == name {
				return true
			}
		}
		return false
	}
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(extHint)), ".")
	raw := strings.ToLower(rawFormat)
	switch {
	case has("mp4") || has("m4v"):
		return "mp4"
	case has("mov"):
		return "mp4"
	case has("webm") || has("matroska") || strings.Contains(raw, "matroska") || strings.Contains(raw, "webm"):
		if ext == "webm" {
			return "webm"
		}
		if ext == "mkv" {
			return "matroska"
		}
		if strings.Contains(raw, "webm") && (videoCodec == "vp8" || videoCodec == "vp9" || videoCodec == "av1") {
			return "webm"
		}
		return "matroska"
	case has("avi"):
		return "avi"
	case has("flv"):
		return "flv"
	case has("mpegts"):
		return "mpegts"
	case has("asf") || has("wmv"):
		return "asf"
	case has("mpeg"):
		return "mpeg"
	case has("ogg"):
		return "ogg"
	case has("mp3"):
		return "mp3"
	case has("wav"):
		return "wav"
	case has("flac"):
		return "flac"
	}
	if len(formats) > 0 {
		return formats[0]
	}
	return strings.TrimSpace(raw)
}

func displayCodec(name string) string {
	switch strings.ToLower(name) {
	case "h264":
		return "H.264"
	case "h265", "hevc":
		return "H.265/HEVC"
	case "vp8":
		return "VP8"
	case "vp9":
		return "VP9"
	case "av1":
		return "AV1"
	case "aac":
		return "AAC"
	case "mp3":
		return "MP3"
	case "opus":
		return "Opus"
	case "vorbis":
		return "Vorbis"
	case "ac3":
		return "AC3"
	case "eac3":
		return "EAC3"
	case "dts":
		return "DTS"
	case "flac":
		return "FLAC"
	case "alac":
		return "ALAC"
	case "":
		return ""
	default:
		return strings.ToUpper(name)
	}
}

func evaluatePlaybackCompatibility(info *model.PlaybackInfo, rawFormat, extHint string) (bool, string, string) {
	formats := info.ContainerFormats
	has := func(name string) bool {
		for _, f := range formats {
			if f == name {
				return true
			}
		}
		return false
	}
	raw := strings.ToLower(rawFormat)
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(extHint)), ".")
	video := strings.ToLower(strings.TrimSpace(info.VideoCodec))
	audio := strings.ToLower(strings.TrimSpace(info.AudioCodec))

	isMP4 := has("mp4") || has("mov") || has("m4v")
	isWebMFormat := strings.Contains(raw, "webm")
	isMatroska := strings.Contains(raw, "matroska")
	containerCandidateWebM := isWebMFormat && ext != "mkv"

	var issues []string
	containerLabel := ""
	containerOK := false
	switch {
	case isMP4:
		containerOK = true
		containerLabel = "MP4"
	case containerCandidateWebM:
		if (video == "vp8" || video == "vp9") && (audio == "" || audio == "opus" || audio == "vorbis") {
			containerOK = true
			containerLabel = "WebM"
		} else if ext == "webm" || video == "vp8" || video == "vp9" || audio == "opus" || audio == "vorbis" {
			issues = append(issues, "container WebM requires VP8/VP9 video and Opus/Vorbis audio")
		} else {
			issues = append(issues, `container "matroska" (MKV) is not supported by the app webview`)
		}
	case isMatroska || isWebMFormat:
		issues = append(issues, `container "matroska" (MKV) is not supported by the app webview`)
	default:
		label := info.Container
		if label == "" {
			label = strings.TrimSpace(rawFormat)
		}
		issues = append(issues, fmt.Sprintf("container %q is not supported by the app webview", label))
	}

	videoOK := false
	videoNote := ""
	switch video {
	case "h264":
		videoOK = true
	case "vp8", "vp9":
		videoOK = true
		videoNote = "VP8/VP9 playback depends on the system webview"
	case "":
		issues = append(issues, "no video stream found")
	case "av1":
		issues = append(issues, `video codec "av1" is not supported by the app webview`)
	default:
		issues = append(issues, fmt.Sprintf("video codec %q is not supported by the app webview", video))
	}

	audioOK := false
	switch audio {
	case "":
		audioOK = true
	case "aac", "mp3", "opus", "vorbis":
		audioOK = true
	default:
		issues = append(issues, fmt.Sprintf("audio codec %q is not supported by the app webview", audio))
	}

	if containerOK && videoOK && audioOK && len(issues) == 0 {
		videoName := displayCodec(video)
		audioName := displayCodec(audio)
		var reason string
		if audio == "" {
			reason = fmt.Sprintf("%s video in %s plays natively in the app webview (no audio stream)", videoName, containerLabel)
		} else {
			reason = fmt.Sprintf("%s/%s in %s plays natively in the app webview", videoName, audioName, containerLabel)
		}
		notes := []string{}
		if videoNote != "" {
			notes = append(notes, videoNote)
		}
		if info.SubtitleStreams > 0 {
			notes = append(notes, "embedded subtitles are not shown in direct mode")
		}
		if len(notes) > 0 {
			reason += "; " + strings.Join(notes, "; ")
		}
		return true, "webview", reason
	}
	return false, "transcode", "Requires transcoding: " + strings.Join(issues, "; ")
}

// TranscodeOptions controls the in-app ffmpeg fallback stream. Hardware may be
// "auto", "none", "videotoolbox", "nvenc", "qsv", "amf" or "vaapi".
type TranscodeOptions struct {
	// InputURL is the loopback HTTP(S) playback URL or a local media path
	// inside the SkyFiles data root.
	InputURL string
	// StartSec is the optional seek offset in seconds; zero starts at the
	// beginning and negative or non-finite values are rejected.
	StartSec float64
	// MaxHeight limits the output height in pixels; zero keeps the source
	// height and negative values are rejected.
	MaxHeight int
	// VideoBitrateKbps is the target video bitrate; zero selects the encoder's
	// default quality mode and negative values are rejected.
	VideoBitrateKbps int
	// AudioBitrateKbps is the AAC target bitrate; zero uses the default 128
	// kbps and negative values are rejected.
	AudioBitrateKbps int
	// Hardware selects the H.264 encoder backend, defaulting to software when
	// empty or "auto".
	Hardware string
}

// TranscodeArgs validates opts and builds the ffmpeg argument vector for a
// fragmented MP4 stream written to stdout (pipe:1). Arguments are always a
// slice and never passed through a shell.
func (s *Service) TranscodeArgs(opts TranscodeOptions) ([]string, error) {
	input, err := s.validateTranscodeInput(opts.InputURL, false)
	if err != nil {
		return nil, err
	}
	return buildTranscodeArgs(input, opts)
}

func normalizeHardware(hardware string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(hardware))
	switch h {
	case "", "auto", "none":
		return "none", nil
	case "videotoolbox", "nvenc", "qsv", "amf", "vaapi":
		return h, nil
	default:
		return "", fmt.Errorf("%w: unsupported hardware encoder %q", model.ErrNotSupported, hardware)
	}
}

func hardwareVideoEncoder(hw string) string {
	switch hw {
	case "videotoolbox":
		return "h264_videotoolbox"
	case "nvenc":
		return "h264_nvenc"
	case "qsv":
		return "h264_qsv"
	case "amf":
		return "h264_amf"
	case "vaapi":
		return "h264_vaapi"
	default:
		return "libx264"
	}
}

func formatSeconds(sec float64) string {
	s := strconv.FormatFloat(sec, 'f', 3, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func transcodeVideoFilter(hw string, maxHeight int) string {
	parts := make([]string, 0, 3)
	if maxHeight > 0 {
		parts = append(parts, fmt.Sprintf("scale=-2:'min(ih,%d)'", maxHeight))
	}
	if hw == "vaapi" {
		parts = append(parts, "format=nv12", "hwupload")
	}
	return strings.Join(parts, ",")
}

func buildTranscodeArgs(input string, opts TranscodeOptions) ([]string, error) {
	if math.IsNaN(opts.StartSec) || math.IsInf(opts.StartSec, 0) || opts.StartSec < 0 {
		return nil, fmt.Errorf("%w: invalid start time", model.ErrInvalidPath)
	}
	if opts.MaxHeight < 0 {
		return nil, fmt.Errorf("%w: invalid max height", model.ErrInvalidPath)
	}
	if opts.VideoBitrateKbps < 0 {
		return nil, fmt.Errorf("%w: invalid video bitrate", model.ErrInvalidPath)
	}
	if opts.AudioBitrateKbps < 0 {
		return nil, fmt.Errorf("%w: invalid audio bitrate", model.ErrInvalidPath)
	}
	hw, err := normalizeHardware(opts.Hardware)
	if err != nil {
		return nil, err
	}
	encoder := hardwareVideoEncoder(hw)

	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
	}
	if hw == "vaapi" {
		args = append(args, "-vaapi_device", vaapiDefaultDevice)
	}
	if opts.StartSec > 0 {
		args = append(args, "-ss", formatSeconds(opts.StartSec))
	}
	args = append(args,
		"-i", input,
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-sn", "-dn",
	)

	// Video encoder and codec-specific flags.
	args = append(args, "-c:v", encoder)
	switch hw {
	case "none":
		args = append(args, "-preset", "veryfast", "-profile:v", "high", "-pix_fmt", "yuv420p")
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		} else {
			args = append(args, "-crf", "23")
		}
	case "videotoolbox":
		args = append(args, "-pix_fmt", "yuv420p")
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		}
	case "nvenc":
		args = append(args, "-pix_fmt", "yuv420p")
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		} else {
			args = append(args, "-cq", "23")
		}
	case "qsv":
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		} else {
			args = append(args, "-global_quality", "23")
		}
	case "amf":
		args = append(args, "-pix_fmt", "yuv420p")
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		}
	case "vaapi":
		if opts.VideoBitrateKbps > 0 {
			args = append(args, "-b:v", fmt.Sprintf("%dk", opts.VideoBitrateKbps))
		}
	}
	if vf := transcodeVideoFilter(hw, opts.MaxHeight); vf != "" {
		args = append(args, "-vf", vf)
	}

	audioKbps := opts.AudioBitrateKbps
	if audioKbps == 0 {
		audioKbps = defaultAudioKbps
	}
	args = append(args,
		"-c:a", "aac",
		"-b:a", fmt.Sprintf("%dk", audioKbps),
		"-ac", "2",
		"-threads", "0",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4",
		"pipe:1",
	)
	return args, nil
}

type boundedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

// Write appends p to the buffer up to the configured byte limit, discarding
// excess input while reporting a full write to the caller.
func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	limit := b.limit
	if limit <= 0 {
		limit = transcodeStderrLimit
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.buf.Len() < limit {
		remain := limit - b.buf.Len()
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

// String returns the captured text, marking the result when output was
// truncated at the buffer limit.
func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if b.truncated {
		s += "...[truncated]"
	}
	return s
}

// StartTranscode starts ffmpeg with a validated loopback/local input and
// returns the running command and its fragmented-MP4 stdout pipe. A goroutine
// waits for the process and removes its temporary work directory afterwards.
func (s *Service) StartTranscode(ctx context.Context, opts TranscodeOptions) (*exec.Cmd, io.ReadCloser, error) {
	if s == nil || !s.Available() {
		return nil, nil, fmt.Errorf("%w: ffmpeg is not available", model.ErrUnavailable)
	}
	input, err := s.validateTranscodeInput(opts.InputURL, true)
	if err != nil {
		return nil, nil, err
	}
	opts.InputURL = input
	debuglog.Logf("media", "transcode start input=%s startSec=%.2f maxHeight=%d videoKbps=%d audioKbps=%d hw=%s", debuglog.Redact(input), opts.StartSec, opts.MaxHeight, opts.VideoBitrateKbps, opts.AudioBitrateKbps, opts.Hardware)
	args, err := buildTranscodeArgs(input, opts)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	workDir, err := s.makeTempDir("transcode")
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, s.ffmpegPath, args...)
	cmd.Dir = workDir
	cmd.Env = paths.ChildEnv(s.layout)
	cmd.WaitDelay = 5 * time.Second
	stderr := &boundedBuffer{limit: transcodeStderrLimit}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanupTempDir(workDir)
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		cleanupTempDir(workDir)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, nil, fmt.Errorf("ffmpeg transcode: %w: %s", err, msg)
		}
		return nil, nil, fmt.Errorf("ffmpeg transcode: %w", err)
	}
	transcodeStarted := time.Now()
	go func() {
		waitErr := cmd.Wait()
		if waitErr != nil {
			debuglog.Warnf("media", "transcode process exit input=%s durationMs=%d err=%v", debuglog.Redact(input), time.Since(transcodeStarted).Milliseconds(), waitErr)
		} else {
			debuglog.Logf("media", "transcode process exit input=%s durationMs=%d ok=true", debuglog.Redact(input), time.Since(transcodeStarted).Milliseconds())
		}
		cleanupTempDir(workDir)
	}()
	return cmd, stdout, nil
}

var hardwareEncoderCache = struct {
	sync.Mutex
	byPath map[string][]string
}{byPath: map[string][]string{}}

// HardwareEncoders lists the H.264 encoder names advertised by the bundled
// ffmpeg, including software and hardware encoders. Results are cached per
// ffmpeg binary path; failures return nil and are not cached.
func (s *Service) HardwareEncoders(ctx context.Context) []string {
	if s == nil || !s.Available() {
		return nil
	}
	path := s.ffmpegPath
	hardwareEncoderCache.Lock()
	if cached, ok := hardwareEncoderCache.byPath[path]; ok {
		out := append([]string(nil), cached...)
		hardwareEncoderCache.Unlock()
		return out
	}
	hardwareEncoderCache.Unlock()
	if err := ctx.Err(); err != nil {
		return nil
	}
	if err := os.MkdirAll(s.layout.Tmp, 0o700); err != nil {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, s.ffmpegPath, "-hide_banner", "-encoders")
	cmd.Dir = s.layout.Tmp
	cmd.Env = paths.ChildEnv(s.layout)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil
	}
	encoders := parseH264Encoders(stdout.String())
	hardwareEncoderCache.Lock()
	hardwareEncoderCache.byPath[path] = append([]string(nil), encoders...)
	hardwareEncoderCache.Unlock()
	return encoders
}

func parseH264Encoders(out string) []string {
	seen := map[string]bool{}
	var list []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[1]
		if !isH264EncoderName(name) || seen[name] {
			continue
		}
		seen[name] = true
		list = append(list, name)
	}
	return list
}

func isH264EncoderName(name string) bool {
	return name == "libx264" || name == "libopenh264" || strings.HasPrefix(name, "h264_")
}
