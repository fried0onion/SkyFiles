package providers

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func init() {
	Register(Registration{
		Spec: model.ProviderSpec{
			ID:          "demo",
			Name:        "Demo cloud",
			Description: "Explore SkyFiles with a sample workspace. No account required; all sample files stay inside SkyFiles' data folder.",
			Color:       "#0EA5E9",
			Glyph:       "sparkles",
		},
		New: newDemoProvider,
	})
}

// DemoProvider is a local provider backed by a seeded sample folder inside the
// SkyFiles data root. It exists so the app is useful immediately after install.
type DemoProvider struct {
	*LocalProvider
}

func newDemoProvider(account model.Account, secrets map[string]string) (Provider, error) {
	root := strings.TrimSpace(account.Config["root"])
	if root == "" {
		root = filepath.Join(paths.New("").Root, "demo")
	}
	if err := seedDemo(root); err != nil {
		return nil, err
	}
	lp, err := newLocalProvider(model.Account{Provider: "local", Config: map[string]string{"root": root}}, nil)
	if err != nil {
		return nil, err
	}
	return &DemoProvider{LocalProvider: lp.(*LocalProvider)}, nil
}

func seedDemo(root string) error {
	if _, err := os.Stat(filepath.Join(root, ".seeded")); err == nil {
		return nil
	}
	dirs := []string{"", "Documents", "Photos", "Projects", "Notes"}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		"README.md":             "# Welcome to SkyFiles\n\nThis is a demo cloud. Everything here is stored inside the SkyFiles data folder and can be edited, moved, or deleted safely.\n\n- Add real clouds with **Add cloud**\n- Mount everything as drive with **Mount all**\n- Open files on demand; nothing is downloaded until you need it\n",
		"Documents/Welcome.md":  "# Your clouds, one sky\n\nSkyFiles brings Google Drive, Dropbox, OneDrive, S3, WebDAV and local folders into one place.\n\nFiles stream on demand, thumbnails are generated locally, and mounts are served by a background daemon so they keep working when the window is closed.\n",
		"Documents/Roadmap.txt": "SkyFiles roadmap\n=================\n\n[ ] Connect more clouds\n[x] Unified virtual filesystem\n[x] On-demand 720p thumbnails\n[x] Local-only generated media\n[x] Background mount daemon\n[ ] Team libraries\n",
		"Notes/ideas.txt":       "Ideas\n-----\n- Pin project assets for offline use\n- Use the command palette (Ctrl/Cmd + K) to jump anywhere\n- Check the Mounts page to map all clouds as a drive\n",
		"Projects/hello.go":     "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello from SkyFiles demo\")\n}\n",
		"Projects/config.json":  "{\n  \"name\": \"skyfiles-demo\",\n  \"onDemand\": true,\n  \"thumbnails\": \"720p\"\n}\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	images := map[string][2]color.RGBA{
		"Photos/Sunrise.png": {color.RGBA{0xFB, 0xBF, 0x24, 0xff}, color.RGBA{0xF4, 0x72, 0xB6, 0xff}},
		"Photos/Ocean.png":   {color.RGBA{0x0E, 0xA5, 0xE9, 0xff}, color.RGBA{0x1E, 0x3A, 0x8A, 0xff}},
		"Photos/Forest.png":  {color.RGBA{0x34, 0xD3, 0x99, 0xff}, color.RGBA{0x0F, 0x76, 0x6E, 0xff}},
	}
	for rel, c := range images {
		f, err := os.Create(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		img := sampleGradient(960, 600, c[0], c[1])
		err = png.Encode(f, img)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("seed demo image: %w", err)
		}
	}
	return os.WriteFile(filepath.Join(root, ".seeded"), []byte("1\n"), 0o644)
}

func sampleGradient(w, h int, a, b color.RGBA) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			t := float64(x+y) / float64(w+h-2)
			// Add a soft radial glow to make demo thumbnails look alive.
			dx := (float64(x)/float64(w) - 0.3) * 1.6
			dy := (float64(y)/float64(h) - 0.25) * 1.6
			glow := 0.22 * (1 - (dx*dx + dy*dy))
			if glow < 0 {
				glow = 0
			}
			mix := func(u, v uint8) uint8 {
				val := float64(u)*(1-t) + float64(v)*t + glow*90
				if val > 255 {
					val = 255
				}
				return uint8(val)
			}
			img.SetRGBA(x, y, color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 255})
		}
	}
	return img
}

// Make sure DemoProvider satisfies Provider through embedding.
var _ Provider = (*DemoProvider)(nil)

// Ensure context import is used even if methods evolve.
var _ = context.Background
