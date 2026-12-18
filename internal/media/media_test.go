package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 180, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertImageMagic(t *testing.T, data []byte) string {
	t.Helper()
	if len(data) == 0 {
		t.Fatal("empty thumbnail")
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "webp"
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8 {
		return "jpg"
	}
	t.Fatalf("unknown thumbnail magic: %x", data[:min(len(data), 16)])
	return ""
}

func tmpFileCount(t *testing.T, root string) int {
	t.Helper()
	count := 0
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			count++
		}
		return nil
	})
	return count
}

func TestThumbnailFromFileAndBytes(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	if !svc.Available() {
		t.Skip("ffmpeg not available")
	}
	if svc.FFmpegPath() == "" {
		t.Fatal("missing FFmpegPath")
	}
	fixtureDir := t.TempDir()
	src := filepath.Join(fixtureDir, "big.png")
	if err := os.WriteFile(src, makePNG(t, 1600, 1200), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data, err := svc.GenerateThumbnailFromFile(ctx, src, "png")
	if err != nil {
		t.Fatalf("GenerateThumbnailFromFile: %v", err)
	}
	ext := assertImageMagic(t, data)
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers in layout.Tmp: %d files", got)
	}
	// Verify the 720p box if ffprobe can inspect the output.
	if outPath := filepath.Join(fixtureDir, "thumb."+ext); os.WriteFile(outPath, data, 0o600) == nil {
		if _, w, h, perr := svc.Probe(ctx, outPath); perr == nil {
			if w <= 0 || h <= 0 || w > ThumbnailMaxWidth || h > ThumbnailMaxHeight {
				t.Fatalf("thumbnail dims %dx%d exceed %dx%d", w, h, ThumbnailMaxWidth, ThumbnailMaxHeight)
			}
		}
	}

	// Bytes helper (small PNG must not be upscaled).
	small := makePNG(t, 100, 50)
	bdata, err := svc.GenerateThumbnailFromBytes(ctx, small, "png")
	if err != nil {
		t.Fatalf("GenerateThumbnailFromBytes: %v", err)
	}
	ext = assertImageMagic(t, bdata)
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers in layout.Tmp after bytes: %d files", got)
	}
	outSmall := filepath.Join(fixtureDir, "small."+ext)
	if os.WriteFile(outSmall, bdata, 0o600) == nil {
		if _, w, h, perr := svc.Probe(ctx, outSmall); perr == nil {
			if w > 100 || h > 50 || w <= 0 || h <= 0 {
				t.Fatalf("small thumbnail upscaled: %dx%d", w, h)
			}
		}
	}
}

func TestThumbnailFromRangeImageAndVideo(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	if !svc.Available() {
		t.Skip("ffmpeg not available")
	}
	ctx := context.Background()
	pngData := makePNG(t, 320, 240)

	var fetchedOff, fetchedLen int64
	data, err := svc.GenerateThumbnailFromRange(ctx, func(off, length int64) ([]byte, error) {
		fetchedOff, fetchedLen = off, length
		if off != 0 || length != int64(len(pngData)) {
			return nil, errors.New("unexpected range")
		}
		return pngData, nil
	}, int64(len(pngData)), "png")
	if err != nil {
		t.Fatalf("range image: %v", err)
	}
	assertImageMagic(t, data)
	if fetchedOff != 0 || fetchedLen != int64(len(pngData)) {
		t.Fatalf("image fetch = %d+%d", fetchedOff, fetchedLen)
	}
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers after range image: %d", got)
	}

	// Large image must not be fetched at all.
	calls := 0
	_, err = svc.GenerateThumbnailFromRange(ctx, func(off, length int64) ([]byte, error) {
		calls++
		return nil, errors.New("should not fetch")
	}, maxImageFetch+1, "png")
	if !errors.Is(err, model.ErrNotSupported) || calls != 0 {
		t.Fatalf("large image: err=%v calls=%d", err, calls)
	}

	// Generate a small test video with ffmpeg.
	vidPath := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command(svc.FFmpegPath(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=1",
		"-pix_fmt", "yuv420p", vidPath)
	cmd.Env = paths.ChildEnv(layout)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot generate test video with ffmpeg: %v: %s", err, out)
	}
	vidData, err := os.ReadFile(vidPath)
	if err != nil {
		t.Fatal(err)
	}
	vdata, err := svc.GenerateThumbnailFromFile(ctx, vidPath, "mp4")
	if err != nil {
		t.Fatalf("video file thumbnail: %v", err)
	}
	assertImageMagic(t, vdata)
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers after video file: %d", got)
	}

	// For a large video only the first 8 MiB may be requested.
	var reqLen int64
	vrange, err := svc.GenerateThumbnailFromRange(ctx, func(off, length int64) ([]byte, error) {
		if off != 0 {
			return nil, errors.New("unexpected video offset")
		}
		reqLen = length
		return vidData, nil
	}, 200<<20, "mp4")
	if err != nil {
		t.Fatalf("video range thumbnail: %v", err)
	}
	assertImageMagic(t, vrange)
	if reqLen != maxVideoFetch {
		t.Fatalf("video fetch length = %d want %d", reqLen, maxVideoFetch)
	}
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers after range video: %d", got)
	}

	// Probe returns video dimensions/duration when ffprobe is present.
	if d, w, h, perr := svc.Probe(ctx, vidPath); perr == nil {
		if w != 320 || h != 240 || d <= 0 {
			t.Fatalf("unexpected probe: duration=%v %dx%d", d, w, h)
		}
	} else if serr := perr; serr != nil && !errors.Is(serr, model.ErrUnavailable) {
		t.Fatalf("Probe failed: %v", serr)
	}
}

func TestMissingFFmpeg(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(layout.Root, "no-such-ffmpeg")
	svc := newWithPaths(layout, missing, "")
	if svc.Available() {
		t.Fatal("service with missing ffmpeg should be unavailable")
	}
	if svc.FFmpegPath() != missing {
		t.Fatalf("FFmpegPath=%q", svc.FFmpegPath())
	}
	ctx := context.Background()
	if _, err := svc.GenerateThumbnailFromFile(ctx, missing, "png"); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
	if _, err := svc.GenerateThumbnailFromBytes(ctx, []byte("x"), "png"); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("bytes expected ErrUnavailable, got %v", err)
	}
	if _, err := svc.GenerateThumbnailFromRange(ctx, func(int64, int64) ([]byte, error) { return []byte("x"), nil }, 1, "png"); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("range expected ErrUnavailable, got %v", err)
	}
}

func TestGenerateCanceledContext(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := paths.Ensure(layout); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	if !svc.Available() {
		t.Skip("ffmpeg not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	src := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(src, makePNG(t, 10, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GenerateThumbnailFromFile(ctx, src, "png"); err == nil {
		t.Fatal("expected error for already-canceled context")
	}
	if got := tmpFileCount(t, layout.Tmp); got != 0 {
		t.Fatalf("leftovers after canceled call: %d", got)
	}
}
