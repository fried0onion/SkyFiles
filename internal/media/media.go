// Package media generates local-only thumbnails with ffmpeg and probes basic
// media metadata with ffprobe. Every temporary artifact lives inside the
// SkyFiles layout.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const (
	// ThumbnailMaxWidth is the maximum width in pixels of the single 720p
	// thumbnail tier.
	ThumbnailMaxWidth = 1280
	// ThumbnailMaxHeight is the maximum height in pixels of the single 720p
	// thumbnail tier.
	ThumbnailMaxHeight = 720

	maxImageFetch = 64 << 20 // 64 MiB
	maxVideoFetch = 8 << 20  // 8 MiB
	ffmpegTimeout = 45 * time.Second
)

// Service wraps ffmpeg/ffprobe for thumbnail generation, media probing and
// in-app transcoding. All temporary files and work directories stay under
// layout.Tmp, and ffmpeg work is bounded by a small semaphore to avoid
// spawning unbounded concurrent processes.
type Service struct {
	layout      paths.Layout
	ffmpegPath  string
	ffprobePath string
	disabled    bool
	sem         chan struct{}
	mu          sync.Mutex
	inflight    map[string]*call
}

type call struct {
	done chan struct{}
	data []byte
	err  error
}

// New resolves ffmpeg/ffprobe via SKYFILES_FFMPEG, the executable directory
// and finally PATH. The service is disabled when ffmpeg cannot be found.
func New(layout paths.Layout) *Service {
	if layout.Root == "" {
		layout = paths.New("")
	}
	ffmpeg := resolveTool("SKYFILES_FFMPEG", "ffmpeg")
	ffprobe := resolveTool("SKYFILES_FFPROBE", "ffprobe")
	return newWithPaths(layout, ffmpeg, ffprobe)
}

// newWithPaths builds a service with explicit tool paths (used by tests to
// simulate a missing ffmpeg installation).
func newWithPaths(layout paths.Layout, ffmpegPath, ffprobePath string) *Service {
	if layout.Root == "" {
		layout = paths.New("")
	}
	disabled := ffmpegPath == "" || !toolUsable(ffmpegPath)
	if ffprobePath != "" && !toolUsable(ffprobePath) {
		ffprobePath = ""
	}
	return &Service{
		layout:      layout,
		ffmpegPath:  ffmpegPath,
		ffprobePath: ffprobePath,
		disabled:    disabled,
		sem:         make(chan struct{}, 2),
		inflight:    map[string]*call{},
	}
}

func resolveTool(envKey, name string) string {
	if env := strings.TrimSpace(os.Getenv(envKey)); env != "" {
		return env
	}
	exeName := name
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), exeName)
		if toolUsable(cand) {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func toolUsable(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

// Available reports whether ffmpeg is usable. It is nil-safe and returns false
// for a nil receiver.
func (s *Service) Available() bool {
	return s != nil && !s.disabled && s.ffmpegPath != ""
}

// FFmpegPath returns the resolved ffmpeg binary path, or an empty string for a
// nil receiver.
func (s *Service) FFmpegPath() string {
	if s == nil {
		return ""
	}
	return s.ffmpegPath
}

func (s *Service) acquire(ctx context.Context) error {
	if s.sem == nil {
		return nil
	}
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) release() {
	if s.sem != nil {
		<-s.sem
	}
}

func scaleFilter() string {
	return fmt.Sprintf("scale='if(gt(iw,ih),min(%d,iw),min(%d,iw))':'if(gt(iw,ih),min(%d,ih),min(%d,ih))':force_original_aspect_ratio=decrease",
		ThumbnailMaxWidth, ThumbnailMaxHeight, ThumbnailMaxHeight, ThumbnailMaxWidth)
}

func (s *Service) makeTempDir(prefix string) (string, error) {
	base := filepath.Join(s.layout.Tmp, "media")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, prefix+"-*")
}

// cleanupTempDir removes a temp directory and the media parent when empty so
// no leftovers remain under layout.Tmp after a call.
func cleanupTempDir(dir string) {
	if dir == "" {
		return
	}
	_ = os.RemoveAll(dir)
	_ = os.Remove(filepath.Dir(dir))
}

func (s *Service) runFFmpeg(runCtx context.Context, workDir, src, outName string, codecArgs ...string) error {
	args := []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-i", src,
		"-vf", scaleFilter(),
		"-frames:v", "1",
	}
	args = append(args, codecArgs...)
	args = append(args, outName)
	debuglog.Logf("media", "thumbnail ffmpeg start src=%s out=%s", debuglog.Redact(src), debuglog.Redact(outName))
	ffmpegStarted := time.Now()
	cmd := exec.CommandContext(runCtx, s.ffmpegPath, args...)
	cmd.Dir = workDir
	cmd.Env = paths.ChildEnv(s.layout)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Run(); err != nil {
		debuglog.Warnf("media", "thumbnail ffmpeg failed src=%s durationMs=%d err=%v", debuglog.Redact(src), time.Since(ffmpegStarted).Milliseconds(), err)
		if runCtx.Err() != nil {
			return runCtx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[:600]
		}
		if msg != "" {
			return fmt.Errorf("ffmpeg: %w: %s", err, msg)
		}
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}

// GenerateThumbnailFromFile creates a single 720p thumbnail image from a
// local media file. It prefers WebP (libwebp) and falls back to JPEG, uses a
// temporary work directory under layout.Tmp, and returns model.ErrUnavailable
// when ffmpeg is not usable.
func (s *Service) GenerateThumbnailFromFile(ctx context.Context, srcPath, ext string) ([]byte, error) {
	if !s.Available() {
		return nil, fmt.Errorf("%w: ffmpeg is not available", model.ErrUnavailable)
	}
	_ = ext
	if strings.TrimSpace(srcPath) == "" {
		return nil, &model.PathError{Op: "thumbnail", Path: srcPath, Err: model.ErrInvalidPath}
	}
	st, err := os.Stat(srcPath)
	if err != nil {
		return nil, &model.PathError{Op: "thumbnail source", Path: srcPath, Err: err}
	}
	if st.IsDir() {
		return nil, &model.PathError{Op: "thumbnail source", Path: srcPath, Err: model.ErrNotFile}
	}
	absSrc, err := filepath.Abs(srcPath)
	if err != nil {
		absSrc = srcPath
	}

	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer s.release()

	workDir, err := s.makeTempDir("thumb")
	if err != nil {
		return nil, err
	}
	defer cleanupTempDir(workDir)

	runCtx, cancel := context.WithTimeout(ctx, ffmpegTimeout)
	defer cancel()

	type attempt struct {
		name  string
		codec []string
	}
	attempts := []attempt{
		{name: "thumb.webp", codec: []string{"-c:v", "libwebp", "-quality", "80", "-f", "webp"}},
		{name: "thumb.jpg", codec: []string{"-c:v", "mjpeg", "-q:v", "4", "-f", "image2"}},
	}
	var lastErr error
	for i, a := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if runCtx.Err() != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, runCtx.Err()
		}
		outPath := filepath.Join(workDir, a.name)
		_ = os.Remove(outPath)
		err := s.runFFmpeg(runCtx, workDir, absSrc, a.name, a.codec...)
		if err != nil {
			lastErr = err
			if i == 0 && (ctx.Err() != nil || runCtx.Err() != nil) {
				return nil, err
			}
			continue
		}
		data, rerr := os.ReadFile(outPath)
		if rerr != nil || len(data) == 0 {
			if rerr != nil {
				lastErr = rerr
			} else {
				lastErr = fmt.Errorf("ffmpeg produced an empty thumbnail")
			}
			continue
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("ffmpeg thumbnail failed")
	}
	return nil, lastErr
}

func sanitizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	ext = strings.TrimPrefix(ext, ".")
	if ext == "" {
		return ".bin"
	}
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		return ".bin"
	}
	return "." + ext
}

// GenerateThumbnailFromBytes writes data to a sanitized temp file under
// layout.Tmp and generates a thumbnail from it, cleaning up the temp directory
// afterwards.
func (s *Service) GenerateThumbnailFromBytes(ctx context.Context, data []byte, ext string) ([]byte, error) {
	if !s.Available() {
		return nil, fmt.Errorf("%w: ffmpeg is not available", model.ErrUnavailable)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("media: empty input data")
	}
	dir, err := s.makeTempDir("input")
	if err != nil {
		return nil, err
	}
	defer cleanupTempDir(dir)
	inputPath := filepath.Join(dir, "input"+sanitizeExt(ext))
	if err := os.WriteFile(inputPath, data, 0o600); err != nil {
		return nil, err
	}
	return s.GenerateThumbnailFromFile(ctx, inputPath, ext)
}

func isVideoExt(ext string) bool {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch ext {
	case "mp4", "mkv", "mov", "avi", "webm", "m4v", "wmv", "flv", "mpg", "mpeg", "3gp", "ts", "mts", "m2ts", "ogv":
		return true
	}
	return false
}

// GenerateThumbnailFromRange generates a thumbnail without downloading whole
// videos. Images up to 64 MiB are fetched whole; larger images return
// ErrNotSupported. Videos fetch at most the first 8 MiB.
func (s *Service) GenerateThumbnailFromRange(ctx context.Context, fetch func(off, length int64) ([]byte, error), size int64, ext string) ([]byte, error) {
	if !s.Available() {
		return nil, fmt.Errorf("%w: ffmpeg is not available", model.ErrUnavailable)
	}
	if fetch == nil {
		return nil, fmt.Errorf("media: nil range fetcher")
	}
	if size < 0 {
		return nil, fmt.Errorf("media: invalid size")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var fetchSize int64
	if isVideoExt(ext) {
		fetchSize = size
		if fetchSize > maxVideoFetch {
			fetchSize = maxVideoFetch
		}
	} else {
		if size > maxImageFetch {
			return nil, fmt.Errorf("%w: image is too large for thumbnail download (%d bytes)", model.ErrNotSupported, size)
		}
		fetchSize = size
	}
	if fetchSize <= 0 {
		return nil, fmt.Errorf("media: empty source")
	}
	data, err := fetch(0, fetchSize)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > fetchSize {
		data = data[:fetchSize]
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("media: empty source")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := s.makeTempDir("range")
	if err != nil {
		return nil, err
	}
	defer cleanupTempDir(dir)
	inputPath := filepath.Join(dir, "input"+sanitizeExt(ext))
	if err := os.WriteFile(inputPath, data, 0o600); err != nil {
		return nil, err
	}
	return s.GenerateThumbnailFromFile(ctx, inputPath, ext)
}

// Probe returns basic media metadata using ffprobe: the duration in seconds
// and the first video stream's width and height. It runs from layout.Tmp with
// a bounded timeout and returns model.ErrUnavailable when ffprobe is missing.
func (s *Service) Probe(ctx context.Context, srcPath string) (durationSec float64, width, height int, err error) {
	if s == nil || s.ffprobePath == "" || !toolUsable(s.ffprobePath) {
		return 0, 0, 0, fmt.Errorf("%w: ffprobe is not available", model.ErrUnavailable)
	}
	if err := os.MkdirAll(s.layout.Tmp, 0o700); err != nil {
		return 0, 0, 0, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, s.ffprobePath, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", srcPath)
	cmd.Dir = s.layout.Tmp
	cmd.Env = paths.ChildEnv(s.layout)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return 0, 0, 0, runCtx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return 0, 0, 0, fmt.Errorf("ffprobe: %w: %s", err, msg)
		}
		return 0, 0, 0, fmt.Errorf("ffprobe: %w", err)
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return 0, 0, 0, fmt.Errorf("ffprobe: %w", err)
	}
	if d, perr := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); perr == nil {
		durationSec = d
	}
	for _, st := range parsed.Streams {
		if st.CodecType != "video" {
			continue
		}
		if width == 0 && height == 0 {
			width, height = st.Width, st.Height
		}
		if durationSec == 0 {
			if d, perr := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); perr == nil {
				durationSec = d
			}
		}
		if width != 0 || height != 0 {
			break
		}
	}
	if width == 0 && height == 0 && durationSec == 0 && len(parsed.Streams) == 0 {
		return 0, 0, 0, errors.New("ffprobe: no media streams")
	}
	return durationSec, width, height, nil
}
