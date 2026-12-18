package ops

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

type thumbCall struct {
	done chan struct{}
	data []byte
	mime string
	err  error
}

func sniffThumbMime(data []byte) string {
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8 {
		return "image/jpeg"
	}
	if len(data) >= 8 && bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

func thumbExtFor(mime string, data []byte) string {
	if strings.Contains(mime, "webp") {
		return "webp"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "webp"
	}
	return "jpg"
}

func extHintForProvider(mimeType string, data []byte, fallback string) string {
	mt := strings.ToLower(mimeType)
	switch {
	case strings.Contains(mt, "webp"):
		return "webp"
	case strings.Contains(mt, "png"):
		return "png"
	case strings.Contains(mt, "jpeg"), strings.Contains(mt, "jpg"):
		return "jpg"
	case strings.Contains(mt, "gif"):
		return "gif"
	case strings.Contains(mt, "bmp"):
		return "bmp"
	}
	if len(data) >= 8 && bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
		return "png"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "webp"
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8 {
		return "jpg"
	}
	if fallback != "" {
		return fallback
	}
	return "jpg"
}

// Thumbnail returns a single-tier 720p thumbnail for a file, generating and
// caching it on demand. Concurrent requests for the same file/version share
// one generation. A transient provider preview is still normalized through the
// local 720p ffmpeg tier, and range fetches avoid downloading whole videos.
func (e *Engine) Thumbnail(ctx context.Context, path string) (data []byte, mime string, err error) {
	p := model.NormalizePath(path)
	if p == "/" {
		return nil, "", pathError("thumbnail", p, model.ErrNotFile)
	}
	settings := e.store.Settings()
	if !settings.ThumbnailsEnabled || settings.ThumbnailLimitBytes <= 0 {
		return nil, "", pathError("thumbnail", p, model.ErrNotSupported)
	}
	acc, remote, err := e.vfs.Resolve(p)
	if err != nil {
		return nil, "", err
	}
	if acc.ID == "" {
		return nil, "", pathError("thumbnail", p, model.ErrNotSupported)
	}
	info, err := e.vfs.Stat(ctx, p)
	if err != nil {
		return nil, "", err
	}
	if info.IsDir {
		return nil, "", pathError("thumbnail", p, model.ErrNotFile)
	}
	version := versionFor(info)

	if cached, ok := e.cache.ThumbnailData(acc.ID, p, version); ok {
		debuglog.Logf("thumbnail", "cache hit path=%s bytes=%d", p, len(cached))
		return cached, sniffThumbMime(cached), nil
	}
	debuglog.Logf("thumbnail", "cache miss generating path=%s size=%d kind=%s", p, info.Size, info.Kind)

	key := acc.ID + "|" + p + "|" + version
	e.thumbMu.Lock()
	if existing, ok := e.thumbsInflight[key]; ok {
		e.thumbMu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return nil, "", existing.err
			}
			return existing.data, existing.mime, nil
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	c := &thumbCall{done: make(chan struct{})}
	e.thumbsInflight[key] = c
	e.thumbMu.Unlock()
	defer func() {
		e.thumbMu.Lock()
		c.data = data
		c.mime = mime
		c.err = err
		delete(e.thumbsInflight, key)
		close(c.done)
		e.thumbMu.Unlock()
	}()

	nameExt := strings.TrimPrefix(strings.ToLower(filepath.Ext(model.BaseName(p))), ".")

	// Prefer a provider-generated transient preview when available, but always
	// normalize it through the single 720p local tier.
	if prov, perr := e.vfs.Provider(acc.ID); perr == nil {
		if tp, ok := prov.(providers.ThumbnailProvider); ok {
			raw, pmime, terr := tp.Thumbnail(ctx, remote)
			if terr == nil && len(raw) > 0 {
				hint := extHintForProvider(pmime, raw, nameExt)
				if converted, cerr := e.media.GenerateThumbnailFromBytes(ctx, raw, hint); cerr == nil && len(converted) > 0 {
					data = converted
					mime = sniffThumbMime(data)
					_, _ = e.cache.PutThumbnail(acc.ID, p, version, data, thumbExtFor(mime, data))
					debuglog.Logf("thumbnail", "generated from provider preview path=%s bytes=%d mime=%s", p, len(data), mime)
					return data, mime, nil
				}
			}
		}
	}

	fetch := func(off, length int64) ([]byte, error) {
		return e.cache.ReadRange(ctx, acc.ID, p, version, off, length, func(o, l int64) ([]byte, error) {
			return e.vfs.ReadRange(ctx, p, o, l)
		})
	}
	generated, gerr := e.media.GenerateThumbnailFromRange(ctx, fetch, info.Size, nameExt)
	if gerr != nil {
		debuglog.Warnf("thumbnail", "generation failed path=%s err=%v", p, gerr)
		return nil, "", pathError("thumbnail", p, gerr)
	}
	if len(generated) == 0 {
		return nil, "", pathError("thumbnail", p, model.ErrNotSupported)
	}
	data = generated
	mime = sniffThumbMime(data)
	_, _ = e.cache.PutThumbnail(acc.ID, p, version, data, thumbExtFor(mime, data))
	debuglog.Logf("thumbnail", "generated path=%s bytes=%d mime=%s", p, len(data), mime)
	return data, mime, nil
}
