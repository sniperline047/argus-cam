package disk_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"argus/internal/disk"
)

func TestFree(t *testing.T) {
	free, err := disk.Free(t.TempDir())
	if err != nil || free == 0 {
		t.Errorf("free space in a temp folder = %d, %v; want some", free, err)
	}
	if _, err := disk.Free(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing folder gave no error")
	}
}

func TestFreeOnAFileAndAgreement(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	onDir, err := disk.Free(dir)
	if err != nil {
		t.Fatal(err)
	}
	onFile, err := disk.Free(file)
	if err != nil {
		t.Fatalf("free space for a file's drive: %v", err)
	}
	diff := int64(onDir) - int64(onFile)
	if diff < 0 {
		diff = -diff
	}
	if diff > 64<<20 {
		t.Errorf("the folder and a file in it report %d and %d bytes free", onDir, onFile)
	}
	if _, err := disk.Free(""); err == nil {
		t.Error("an empty path gave no error")
	}
	_, err = disk.Free(filepath.Join(dir, "missing"))
	if err == nil || !strings.Contains(err.Error(), "checking free space") {
		t.Errorf("missing folder error = %v, want it to say what was being checked", err)
	}
}
