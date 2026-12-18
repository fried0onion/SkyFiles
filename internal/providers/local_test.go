package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fried0onion/SkyFiles/internal/model"
)

func newTestLocalProvider(t *testing.T, root string) *LocalProvider {
	t.Helper()
	p, err := newLocalProvider(model.Account{Config: map[string]string{"root": root}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lp, ok := p.(*LocalProvider)
	if !ok {
		t.Fatalf("expected *LocalProvider, got %T", p)
	}
	return lp
}

func writeLocalFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Symlinks inside the local root that point outside it must not let
// Stat/ReadRange/Delete/Upload escape the configured root.
func TestLocalProviderRejectsEscapingSymlinks(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outside := t.TempDir()
	writeLocalFile(t, filepath.Join(outside, "secret.txt"), "outside")
	writeLocalFile(t, filepath.Join(outside, "dir", "nested.txt"), "nested")
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape-file")); err != nil {
		t.Fatal(err)
	}
	p := newTestLocalProvider(t, root)

	if _, err := p.Stat(ctx, "/escape-file"); err == nil {
		t.Fatal("Stat through escaping file symlink must fail")
	}
	if _, err := p.ReadRange(ctx, "/escape-dir/nested.txt", 0, 10); err == nil {
		t.Fatal("ReadRange through escaping dir symlink must fail")
	}
	if err := p.Delete(ctx, "/escape-dir/nested.txt"); err == nil {
		t.Fatal("Delete through escaping dir symlink must fail")
	}
	if err := p.Delete(ctx, "/escape-file"); err == nil {
		t.Fatal("Delete of escaping file symlink must fail")
	}
	if err := p.Upload(ctx, "/escape-dir/new.txt", strings.NewReader("x"), 1, false); err == nil {
		t.Fatal("Upload through escaping dir symlink must fail")
	}

	// The outside files must be untouched.
	if got, err := os.ReadFile(filepath.Join(outside, "secret.txt")); err != nil || string(got) != "outside" {
		t.Fatalf("outside file changed: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "dir", "nested.txt")); err != nil || string(got) != "nested" {
		t.Fatalf("outside nested file changed: %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("upload escaped the root: stat err=%v", err)
	}
}

// A symlink that stays inside the root remains usable.
func TestLocalProviderAllowsInternalSymlink(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeLocalFile(t, filepath.Join(root, "real", "hello.txt"), "hello")
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	p := newTestLocalProvider(t, root)
	data, err := p.ReadRange(ctx, "/alias/hello.txt", 0, 5)
	if err != nil {
		t.Fatalf("ReadRange through internal symlink: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("data = %q, want hello", data)
	}
}

// Ordinary direct-file operations keep working after symlink hardening.
func TestLocalProviderNormalOpsUnaffected(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	p := newTestLocalProvider(t, root)
	if err := p.Upload(ctx, "/docs/note.txt", strings.NewReader("body"), 4, false); err != nil {
		// Parent dir does not exist yet for a fresh upload; create then retry.
		if err2 := p.Mkdir(ctx, "/docs"); err2 != nil {
			t.Fatal(err2)
		}
		if err := p.Upload(ctx, "/docs/note.txt", strings.NewReader("body"), 4, false); err != nil {
			t.Fatal(err)
		}
	}
	data, err := p.ReadRange(ctx, "/docs/note.txt", 0, 4)
	if err != nil || string(data) != "body" {
		t.Fatalf("read back = %q err=%v", data, err)
	}
	if err := p.Delete(ctx, "/docs/note.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("file still exists after delete: err=%v", err)
	}
}
