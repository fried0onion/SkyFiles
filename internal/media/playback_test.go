package media

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func newPlaybackTestService(t *testing.T) (*Service, paths.Layout) {
	t.Helper()
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	if !svc.Available() {
		t.Skip("ffmpeg not available")
	}
	if svc.ffprobePath == "" {
		t.Skip("ffprobe not available")
	}
	return svc, layout
}

func generateFixture(t *testing.T, svc *Service, layout paths.Layout, outPath string, args ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		t.Fatal(err)
	}
	full := append([]string{"-y", "-hide_banner", "-loglevel", "error"}, args...)
	full = append(full, outPath)
	cmd := exec.Command(svc.FFmpegPath(), full...)
	cmd.Env = paths.ChildEnv(layout)
	cmd.Dir = layout.Root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("cannot generate media fixture with bundled ffmpeg: %v: %s", err, out)
	}
	st, err := os.Stat(outPath)
	if err != nil || st.Size() == 0 {
		t.Skipf("generated fixture is missing or empty: %v", err)
	}
}

func generateMP4Fixture(t *testing.T, svc *Service, layout paths.Layout, outPath string) {
	t.Helper()
	generateFixture(t, svc, layout, outPath,
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-t", "1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-movflags", "+faststart",
	)
}

func generateMKVFixture(t *testing.T, svc *Service, layout paths.Layout, outPath string) {
	t.Helper()
	generateFixture(t, svc, layout, outPath,
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "ac3",
	)
}

func tmpEntryCount(root string) int {
	count := 0
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && p != root {
			count++
		}
		return nil
	})
	return count
}

func waitForTmpEmpty(t *testing.T, tmpRoot string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		n := tmpEntryCount(tmpRoot)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("leftovers under layout.Tmp: %d entries", n)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func argValue(args []string, flag string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1], true
		}
	}
	return "", false
}

func argIndex(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

func assertMP4PipeTail(t *testing.T, args []string) {
	t.Helper()
	if len(args) < 3 {
		t.Fatalf("args too short: %v", args)
	}
	tail := args[len(args)-3:]
	if tail[0] != "-f" || tail[1] != "mp4" || tail[2] != "pipe:1" {
		t.Fatalf("output tail = %v, want [-f mp4 pipe:1]", tail)
	}
}

func TestProbeFileMP4WebViewCompatible(t *testing.T) {
	svc, layout := newPlaybackTestService(t)
	ctx := context.Background()
	fixture := filepath.Join(layout.Root, "fixtures", "clip.mp4")
	generateMP4Fixture(t, svc, layout, fixture)

	info, err := svc.ProbeFile(ctx, fixture)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	if !info.WebViewCompatible {
		t.Fatalf("expected WebViewCompatible, reason=%q", info.Reason)
	}
	if info.RecommendedEngine != "webview" {
		t.Fatalf("RecommendedEngine=%q want webview", info.RecommendedEngine)
	}
	if info.VideoCodec != "h264" || info.AudioCodec != "aac" {
		t.Fatalf("codecs=%q/%q want h264/aac", info.VideoCodec, info.AudioCodec)
	}
	if info.Width != 160 || info.Height != 120 {
		t.Fatalf("dimensions=%dx%d want 160x120", info.Width, info.Height)
	}
	if info.DurationSec <= 0 {
		t.Fatalf("DurationSec=%v want >0", info.DurationSec)
	}
	if info.AudioStreams != 1 || info.SubtitleStreams != 0 {
		t.Fatalf("streams audio=%d subtitle=%d", info.AudioStreams, info.SubtitleStreams)
	}
	if info.Container != "mp4" {
		t.Fatalf("Container=%q want mp4", info.Container)
	}
	if len(info.ContainerFormats) == 0 {
		t.Fatalf("missing ContainerFormats")
	}
	if info.Path != fixture {
		t.Fatalf("Path=%q want %q", info.Path, fixture)
	}
	if !strings.Contains(info.Reason, "H.264") || !strings.Contains(info.Reason, "AAC") {
		t.Fatalf("Reason=%q", info.Reason)
	}

	// Local files outside the data root must be rejected.
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "other.mp4")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProbeFile(ctx, outside); err == nil || !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("outside ProbeFile err=%v, want ErrInvalidPath", err)
	}
}

func TestProbeFileMKVRequiresTranscode(t *testing.T) {
	svc, layout := newPlaybackTestService(t)
	ctx := context.Background()
	fixture := filepath.Join(layout.Root, "fixtures", "clip.mkv")
	generateMKVFixture(t, svc, layout, fixture)

	info, err := svc.ProbeFile(ctx, fixture)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	if info.WebViewCompatible {
		t.Fatalf("expected MKV/H.264/AC3 to need transcode, got webview reason=%q", info.Reason)
	}
	if info.RecommendedEngine != "transcode" {
		t.Fatalf("RecommendedEngine=%q want transcode", info.RecommendedEngine)
	}
	if info.VideoCodec != "h264" || info.AudioCodec != "ac3" {
		t.Fatalf("codecs=%q/%q want h264/ac3", info.VideoCodec, info.AudioCodec)
	}
	if info.Container != "matroska" {
		t.Fatalf("Container=%q want matroska", info.Container)
	}
	if !strings.Contains(strings.ToLower(info.Reason), "matroska") && !strings.Contains(info.Reason, "MKV") {
		t.Fatalf("Reason=%q should mention container", info.Reason)
	}
	if !strings.Contains(info.Reason, "ac3") {
		t.Fatalf("Reason=%q should mention offending audio codec", info.Reason)
	}
}

func TestValidatePlaybackURLAndProbeURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:8080/video.mp4",
		"http://127.0.0.1/video.mp4?token=abc&x=1",
		"http://localhost:3000/stream",
		"https://localhost/video.mp4",
		"http://[::1]:9000/video.mp4",
	}
	for _, raw := range valid {
		if err := ValidatePlaybackURL(raw); err != nil {
			t.Fatalf("ValidatePlaybackURL(%q) = %v, want nil", raw, err)
		}
	}
	invalid := []string{
		"",
		"file:///etc/passwd",
		"ftp://127.0.0.1/x.mp4",
		"http://example.com/x.mp4",
		"http://127.0.0.1.evil.com/x.mp4",
		"http://user:pass@127.0.0.1/x.mp4",
		"http://localhost@example.com/x.mp4",
		"relative/x.mp4",
		"/etc/passwd",
		"http://127.0.0.1/x#frag",
	}
	for _, raw := range invalid {
		if err := ValidatePlaybackURL(raw); err == nil {
			t.Fatalf("ValidatePlaybackURL(%q) = nil, want error", raw)
		} else if !errors.Is(err, model.ErrInvalidPath) {
			t.Fatalf("ValidatePlaybackURL(%q) err=%v, want ErrInvalidPath", raw, err)
		}
	}

	svc, layout := newPlaybackTestService(t)
	ctx := context.Background()
	fixture := filepath.Join(layout.Root, "fixtures", "clip.mp4")
	generateMP4Fixture(t, svc, layout, fixture)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, fixture)
	}))
	defer srv.Close()

	mediaURL := srv.URL + "/clip.mp4"
	info, err := svc.ProbeURL(ctx, mediaURL)
	if err != nil {
		t.Fatalf("ProbeURL loopback: %v", err)
	}
	if !info.WebViewCompatible || info.RecommendedEngine != "webview" {
		t.Fatalf("loopback MP4: compatible=%v engine=%q reason=%q", info.WebViewCompatible, info.RecommendedEngine, info.Reason)
	}
	if info.VideoCodec != "h264" || info.AudioCodec != "aac" || info.Width != 160 {
		t.Fatalf("loopback probe info = %+v", info)
	}
	if info.Path != mediaURL {
		t.Fatalf("Path=%q want %q", info.Path, mediaURL)
	}

	// Non-loopback and file:// URLs must be rejected before ffprobe runs.
	broken := newWithPaths(layout, filepath.Join(layout.Root, "no-ffmpeg"), filepath.Join(layout.Root, "no-ffprobe"))
	for _, raw := range []string{"http://example.com/x.mp4", "file:///etc/passwd", "http://user:pass@127.0.0.1/x.mp4"} {
		if _, err := broken.ProbeURL(ctx, raw); err == nil || !errors.Is(err, model.ErrInvalidPath) {
			t.Fatalf("ProbeURL(%q) err=%v, want ErrInvalidPath (validation before spawn)", raw, err)
		}
	}
}

func TestTranscodeArgs(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)

	loopback := "http://127.0.0.1:43210/video.mp4?x=1&y=2"
	args, err := svc.TranscodeArgs(TranscodeOptions{
		InputURL:         loopback,
		StartSec:         1.5,
		MaxHeight:        720,
		VideoBitrateKbps: 2500,
		AudioBitrateKbps: 192,
		Hardware:         "auto",
	})
	if err != nil {
		t.Fatalf("TranscodeArgs: %v", err)
	}
	if got, _ := argValue(args, "-c:v"); got != "libx264" {
		t.Fatalf("auto -c:v=%q want libx264 (args=%v)", got, args)
	}
	inputVal, ok := argValue(args, "-i")
	if !ok || inputVal != loopback {
		t.Fatalf("-i input=%q ok=%v want URL as single arg", inputVal, ok)
	}
	ssIdx := argIndex(args, "-ss")
	iIdx := argIndex(args, "-i")
	if ssIdx < 0 || ssIdx >= iIdx {
		t.Fatalf("-ss must appear before -i (ss=%d i=%d args=%v)", ssIdx, iIdx, args)
	}
	if args[ssIdx+1] != "1.5" {
		t.Fatalf("-ss value=%q want 1.5", args[ssIdx+1])
	}
	if got, _ := argValue(args, "-vf"); !strings.Contains(got, "scale=-2:") || !strings.Contains(got, "720") {
		t.Fatalf("-vf=%q want scale with max height 720", got)
	}
	if got, _ := argValue(args, "-b:v"); got != "2500k" {
		t.Fatalf("-b:v=%q want 2500k", got)
	}
	if got, _ := argValue(args, "-c:a"); got != "aac" {
		t.Fatalf("-c:a=%q want aac", got)
	}
	if got, _ := argValue(args, "-b:a"); got != "192k" {
		t.Fatalf("-b:a=%q want 192k", got)
	}
	if got, _ := argValue(args, "-ac"); got != "2" {
		t.Fatalf("-ac=%q want 2", got)
	}
	if got, _ := argValue(args, "-movflags"); !strings.Contains(got, "frag_keyframe") || !strings.Contains(got, "empty_moov") || !strings.Contains(got, "default_base_moof") {
		t.Fatalf("-movflags=%q not fragmented", got)
	}
	if got, _ := argValue(args, "-map"); got != "0:v:0" {
		t.Fatalf("first -map=%q want 0:v:0", got)
	}
	hasOptionalAudioMap := false
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-map" && args[i+1] == "0:a:0?" {
			hasOptionalAudioMap = true
		}
	}
	if !hasOptionalAudioMap {
		t.Fatalf("missing optional audio map: %v", args)
	}
	if argIndex(args, "-sn") < 0 || argIndex(args, "-dn") < 0 {
		t.Fatalf("missing -sn/-dn: %v", args)
	}
	if argIndex(args, "-y") >= 0 {
		t.Fatalf("unexpected -y for pipe output: %v", args)
	}
	assertMP4PipeTail(t, args)

	// Zero values use quality-based encoding and omit -ss/-vf.
	minArgs, err := svc.TranscodeArgs(TranscodeOptions{InputURL: "http://localhost/stream.mp4"})
	if err != nil {
		t.Fatalf("minimal TranscodeArgs: %v", err)
	}
	if argIndex(minArgs, "-ss") >= 0 {
		t.Fatalf("unexpected -ss for StartSec=0: %v", minArgs)
	}
	if argIndex(minArgs, "-vf") >= 0 {
		t.Fatalf("unexpected -vf for MaxHeight=0: %v", minArgs)
	}
	if argIndex(minArgs, "-b:v") >= 0 {
		t.Fatalf("unexpected -b:v when bitrate=0: %v", minArgs)
	}
	if got, _ := argValue(minArgs, "-crf"); got != "23" {
		t.Fatalf("-crf=%q want 23", got)
	}
	if got, _ := argValue(minArgs, "-b:a"); got != "128k" {
		t.Fatalf("default -b:a=%q want 128k", got)
	}

	// Local paths are allowed only inside the data root, and kept as a single
	// argv element even when they contain spaces/shell metacharacters.
	localDir := filepath.Join(layout.Root, "media dir")
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(localDir, "my clip;$(x).mkv")
	if err := os.WriteFile(localPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	localArgs, err := svc.TranscodeArgs(TranscodeOptions{InputURL: localPath})
	if err != nil {
		t.Fatalf("local TranscodeArgs: %v", err)
	}
	if got, _ := argValue(localArgs, "-i"); got != localPath {
		t.Fatalf("local -i=%q want %q as one argument", got, localPath)
	}

	rejected := []TranscodeOptions{
		{InputURL: "http://example.com/x.mp4"},
		{InputURL: "file:///etc/passwd"},
		{InputURL: "rtmp://127.0.0.1/live"},
		{InputURL: filepath.Join(t.TempDir(), "outside.mp4")},
		{InputURL: loopback, Hardware: "magic"},
		{InputURL: loopback, StartSec: -1},
		{InputURL: loopback, MaxHeight: -1},
		{InputURL: loopback, VideoBitrateKbps: -1},
		{InputURL: loopback, AudioBitrateKbps: -1},
	}
	for _, opts := range rejected {
		if _, err := svc.TranscodeArgs(opts); err == nil {
			t.Fatalf("TranscodeArgs(%+v) = nil error, want rejection", opts)
		}
	}

	hardwareCases := []struct {
		hardware string
		encoder  string
	}{
		{"none", "libx264"},
		{"auto", "libx264"},
		{"videotoolbox", "h264_videotoolbox"},
		{"nvenc", "h264_nvenc"},
		{"qsv", "h264_qsv"},
		{"amf", "h264_amf"},
		{"vaapi", "h264_vaapi"},
	}
	for _, tc := range hardwareCases {
		hwArgs, err := svc.TranscodeArgs(TranscodeOptions{
			InputURL:  loopback,
			MaxHeight: 480,
			Hardware:  tc.hardware,
		})
		if err != nil {
			t.Fatalf("hardware %s: %v", tc.hardware, err)
		}
		if got, _ := argValue(hwArgs, "-c:v"); got != tc.encoder {
			t.Fatalf("hardware %s: -c:v=%q want %q", tc.hardware, got, tc.encoder)
		}
		assertMP4PipeTail(t, hwArgs)
		if argIndex(hwArgs, "-movflags") < 0 {
			t.Fatalf("hardware %s: missing -movflags", tc.hardware)
		}
		if tc.hardware == "vaapi" {
			if got, _ := argValue(hwArgs, "-vaapi_device"); got == "" {
				t.Fatalf("vaapi: missing -vaapi_device")
			}
			vf, _ := argValue(hwArgs, "-vf")
			if !strings.Contains(vf, "format=nv12") || !strings.Contains(vf, "hwupload") {
				t.Fatalf("vaapi -vf=%q want format=nv12,hwupload", vf)
			}
		}
	}
}

func TestStartTranscodeOutputsFragmentedMP4AndCleansTemp(t *testing.T) {
	svc, layout := newPlaybackTestService(t)
	fixture := filepath.Join(layout.Root, "fixtures", "clip.mkv")
	generateMKVFixture(t, svc, layout, fixture)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, out, err := svc.StartTranscode(ctx, TranscodeOptions{
		InputURL:  fixture,
		MaxHeight: 120,
		Hardware:  "auto",
	})
	if err != nil {
		t.Fatalf("StartTranscode: %v", err)
	}
	defer func() {
		cancel()
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		if out != nil {
			_ = out.Close()
		}
	}()

	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		data, rerr := io.ReadAll(out)
		_ = out.Close()
		ch <- readResult{data: data, err: rerr}
	}()
	var res readResult
	select {
	case res = <-ch:
	case <-time.After(30 * time.Second):
		cancel()
		t.Fatal("timed out reading transcoded output")
	}
	if res.err != nil {
		t.Fatalf("reading transcode output: %v", res.err)
	}
	if len(res.data) < 12 {
		t.Fatalf("transcode output too small: %d bytes", len(res.data))
	}
	if string(res.data[4:8]) != "ftyp" {
		t.Fatalf("output does not start with an MP4 ftyp box: %x", res.data[:min(len(res.data), 16)])
	}
	waitForTmpEmpty(t, layout.Tmp, 10*time.Second)

	// Canceling the context kills the process and still cleans the workdir.
	cancelCtx, cancelTranscode := context.WithCancel(context.Background())
	cmd2, out2, err := svc.StartTranscode(cancelCtx, TranscodeOptions{InputURL: fixture})
	if err != nil {
		cancelTranscode()
		t.Fatalf("StartTranscode cancel case: %v", err)
	}
	defer func() {
		cancelTranscode()
		if cmd2 != nil && cmd2.Process != nil {
			_ = cmd2.Process.Kill()
		}
		if out2 != nil {
			_ = out2.Close()
		}
	}()
	cancelTranscode()
	_ = out2.Close()
	waitForTmpEmpty(t, layout.Tmp, 10*time.Second)

	// Already-canceled context must not leave temp directories behind.
	deadCtx, deadCancel := context.WithCancel(context.Background())
	deadCancel()
	if _, out3, err := svc.StartTranscode(deadCtx, TranscodeOptions{InputURL: fixture}); err == nil {
		_ = out3.Close()
		t.Fatal("StartTranscode with canceled context returned nil error")
	}
	waitForTmpEmpty(t, layout.Tmp, 5*time.Second)
}

func TestHardwareEncodersListsH264(t *testing.T) {
	svc, _ := newPlaybackTestService(t)
	ctx := context.Background()
	encoders := svc.HardwareEncoders(ctx)
	if len(encoders) == 0 {
		t.Skip("ffmpeg did not advertise any H.264 encoders")
	}
	foundLibx264 := false
	for _, name := range encoders {
		if name == "libx264" {
			foundLibx264 = true
		}
	}
	if !foundLibx264 {
		t.Fatalf("HardwareEncoders missing libx264: %v", encoders)
	}
	// Cached result must be returned as a copy.
	encoders[0] = "mutated"
	again := svc.HardwareEncoders(ctx)
	if len(again) == 0 || again[0] == "mutated" {
		t.Fatalf("HardwareEncoders cache was mutated: %v", again)
	}
}

// TestTranscodeArgsThroughSymlinkedRoot reproduces the macOS failure where
// the data root sits under a symlinked temp dir (/var -> /private/var):
// both the root and the input file are addressed through the symlink, and
// validation must compare canonical forms instead of rejecting the file
// as "outside the SkyFiles data root".
func TestTranscodeArgsThroughSymlinkedRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "linkroot")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	layout := paths.New(linkRoot)
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	localPath := filepath.Join(linkRoot, "clip.mkv")
	if err := os.WriteFile(localPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TranscodeArgs(TranscodeOptions{InputURL: localPath}); err != nil {
		t.Fatalf("TranscodeArgs through symlinked root: %v", err)
	}
	// A sibling outside the real root must still be rejected.
	outside := filepath.Join(linkParent, "outside.mkv")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TranscodeArgs(TranscodeOptions{InputURL: outside}); err == nil {
		t.Fatal("TranscodeArgs outside the data root must fail")
	}
}
