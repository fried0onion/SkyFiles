package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateDaemonLogBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")
	if err := os.WriteFile(path, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotateDaemonLog(path, 1<<20)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("small log should not rotate: %v", err)
	}
	big := strings.Repeat("x", 1<<20)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	// An older backup must be replaced rather than kept forever.
	if err := os.WriteFile(path+".1", []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotateDaemonLog(path, 1<<20)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("log at cap should have been rotated away: %v", err)
	}
	info, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("rotated backup missing: %v", err)
	}
	if info.Size() != int64(len(big)) {
		t.Fatalf("backup size = %d, want %d", info.Size(), len(big))
	}
}
