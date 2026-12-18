package vfs_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/vfs"
)

func setupVfs(t *testing.T) (*vfs.Vfs, *config.Store, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	store, err := config.Open(layout)
	if err != nil {
		t.Fatal(err)
	}
	localRoot := filepath.Join(root, "local-files")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddAccount("local", "My Drive", "", map[string]string{"root": localRoot}, nil); err != nil {
		t.Fatal(err)
	}
	return vfs.Open(store), store, localRoot
}

func TestUnifiedRootAndLocalOperations(t *testing.T) {
	v, store, localRoot := setupVfs(t)
	ctx := context.Background()
	// Add a second account to verify root listing.
	root2 := t.TempDir()
	if _, err := store.AddAccount("local", "Backup", "", map[string]string{"root": root2}, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := v.List(ctx, "/")
	if err != nil {
		t.Fatalf("List root: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "Backup" || entries[1].Name != "My Drive" || !entries[1].IsDir {
		t.Fatalf("root entries = %+v", entries)
	}
	if _, err := v.List(ctx, "/Missing"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing account err = %v", err)
	}

	if err := v.Mkdir(ctx, "/My Drive/Docs"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	content := []byte("hello skyfiles")
	if err := v.Upload(ctx, "/My Drive/Docs/readme.txt", bytes.NewReader(content), int64(len(content)), false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if err := v.Upload(ctx, "/My Drive/Docs/readme.txt", bytes.NewReader(content), int64(len(content)), false); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("overwrite=false err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(localRoot, "Docs", "readme.txt")); err != nil {
		t.Fatalf("file not written to local root: %v", err)
	}
	got, err := v.ReadRange(ctx, "/My Drive/Docs/readme.txt", 6, 2)
	if err != nil || string(got) != "sk" {
		t.Fatalf("ReadRange = %q, %v", got, err)
	}
	st, err := v.Stat(ctx, "/My Drive/Docs/readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	if st.IsDir || st.Size != int64(len(content)) || st.AccountID == "" || st.Kind != "text" || st.Path != "/My Drive/Docs/readme.txt" {
		t.Fatalf("stat = %+v", st)
	}
	list, err := v.List(ctx, "/My Drive/Docs")
	if err != nil || len(list) != 1 || list[0].Name != "readme.txt" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := v.Copy(ctx, "/My Drive/Docs/readme.txt", "/My Drive/Docs/copy.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if err := v.Move(ctx, "/My Drive/Docs/copy.txt", "/My Drive/moved.txt"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if _, err := v.Stat(ctx, "/My Drive/moved.txt"); err != nil {
		t.Fatalf("moved stat: %v", err)
	}
	if err := v.Delete(ctx, "/My Drive/Docs"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := v.Stat(ctx, "/My Drive/Docs"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("deleted stat err = %v", err)
	}
	if err := v.Move(ctx, "/My Drive/moved.txt", "/Backup/moved.txt"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("cross-account move err = %v", err)
	}
}

func TestSearchAndTraversal(t *testing.T) {
	v, _, _ := setupVfs(t)
	ctx := context.Background()
	_ = v.Mkdir(ctx, "/My Drive/Projects")
	_ = v.Upload(ctx, "/My Drive/Projects/report-final.txt", strings.NewReader("x"), 1, true)
	_ = v.Upload(ctx, "/My Drive/notes.txt", strings.NewReader("y"), 1, true)
	res, err := v.Search(ctx, "/", "report", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 || res[0].Name != "report-final.txt" || res[0].Path != "/My Drive/Projects/report-final.txt" {
		t.Fatalf("search results = %+v", res)
	}
	// Path traversal must be rejected by providers.
	if _, err := v.List(ctx, "/My Drive/../../etc"); err == nil {
		t.Fatal("expected traversal path to fail")
	}
	// Root must not be deletable/mkdir-able.
	if err := v.Delete(ctx, "/"); err == nil {
		t.Fatal("expected root delete to fail")
	}
	if err := v.Mkdir(ctx, "/"); err == nil {
		t.Fatal("expected root mkdir to fail")
	}
}

func TestDemoProviderSeedsWorkspace(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	store, _ := config.Open(layout)
	if _, err := store.AddAccount("demo", "Demo cloud", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	v := vfs.Open(store)
	defer v.Close()
	entries, err := v.List(context.Background(), "/Demo cloud")
	if err != nil {
		t.Fatalf("list demo: %v", err)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
	}
	for _, want := range []string{"README.md", "Documents", "Photos", "Projects"} {
		if !names[want] {
			t.Fatalf("demo missing %q in %v", want, names)
		}
	}
	// Ensure seeded demo files live inside the data root.
	if _, err := os.Stat(filepath.Join(root, "demo", "README.md")); err != nil {
		t.Fatalf("demo seed outside data root: %v", err)
	}
	r, err := v.ReadRange(context.Background(), "/Demo cloud/Photos/Sunrise.png", 0, 8)
	if err != nil || len(r) != 8 || string(r[:4]) != "\x89PNG" {
		t.Fatalf("demo png read = %v, %v", r, err)
	}
}
