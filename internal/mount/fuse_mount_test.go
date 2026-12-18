//go:build skyfuse

package mount

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFuseMountReadWrite(t *testing.T) {
	if err := fuseAvailable(); err != nil {
		t.Skipf("FUSE not available: %v", err)
	}
	engine, mm, _, _ := testEnv(t)
	mnt := filepath.Join(t.TempDir(), "mnt")
	if err := os.Mkdir(mnt, 0o755); err != nil {
		t.Fatal(err)
	}
	rec, err := mm.Mount(testCtx(t), "all", "fuse", mnt)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "fuse") || strings.Contains(msg, "permission") ||
			strings.Contains(msg, "/dev/fuse") || strings.Contains(msg, "fusermount") ||
			strings.Contains(msg, "not ready") {
			t.Skipf("FUSE mount not usable in this environment: %v", err)
		}
		t.Fatalf("mount fuse: %v", err)
	}
	if rec.Mode != "fuse" || rec.Location != mnt {
		t.Fatalf("unexpected record %+v", rec)
	}
	defer func() {
		if err := mm.Unmount(testCtx(t), rec.ID); err != nil {
			t.Errorf("unmount: %v", err)
		}
	}()

	// Read an existing file through the mounted filesystem.
	raw, err := os.ReadFile(filepath.Join(mnt, "Drive", "readme.txt"))
	if err != nil {
		t.Fatalf("read through FUSE: %v", err)
	}
	if string(raw) != readmeContent {
		t.Errorf("read content = %q, want %q", raw, readmeContent)
	}

	// Root directory lists the account alias.
	entries, err := os.ReadDir(mnt)
	if err != nil {
		t.Fatalf("readdir root: %v", err)
	}
	foundDrive := false
	for _, e := range entries {
		if e.Name() == "Drive" && e.IsDir() {
			foundDrive = true
		}
	}
	if !foundDrive {
		t.Errorf("root listing did not contain Drive: %+v", entries)
	}

	// Write a new file and read it back.
	const payload = "written through fuse"
	newPath := filepath.Join(mnt, "Drive", "fuse-new.txt")
	if err := os.WriteFile(newPath, []byte(payload), 0o644); err != nil {
		t.Fatalf("write through FUSE: %v", err)
	}
	got, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("read back through FUSE: %v", err)
	}
	if string(got) != payload {
		t.Errorf("read back = %q, want %q", got, payload)
	}
	if viaEngine := engineContent(t, engine, "/Drive/fuse-new.txt"); viaEngine != payload {
		t.Errorf("engine content = %q, want %q", viaEngine, payload)
	}

	// Mkdir and remove.
	dirPath := filepath.Join(mnt, "Drive", "fuse-dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir through FUSE: %v", err)
	}
	if err := os.Remove(dirPath); err != nil {
		t.Fatalf("rmdir through FUSE: %v", err)
	}
	// Rename the new file, then overwrite the original readme through FUSE.
	renamed := filepath.Join(mnt, "Drive", "fuse-renamed.txt")
	if err := os.Rename(newPath, renamed); err != nil {
		t.Fatalf("rename through FUSE: %v", err)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Errorf("old path still exists after rename: %v", err)
	}
	readmePath := filepath.Join(mnt, "Drive", "readme.txt")
	const overwritten = "overwritten through fuse"
	if err := os.WriteFile(readmePath, []byte(overwritten), 0o644); err != nil {
		t.Fatalf("overwrite through FUSE: %v", err)
	}
	if got, err := os.ReadFile(readmePath); err != nil || string(got) != overwritten {
		t.Errorf("read after overwrite = %q, %v", got, err)
	}
	if viaEngine := engineContent(t, engine, "/Drive/readme.txt"); viaEngine != overwritten {
		t.Errorf("engine content after overwrite = %q, want %q", viaEngine, overwritten)
	}
	// Unlink the renamed file.
	if err := os.Remove(renamed); err != nil {
		t.Fatalf("unlink through FUSE: %v", err)
	}
}
