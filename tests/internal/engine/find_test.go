package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"argus/internal/engine"
)

func executable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestFindBinaryPrefersTheSetting(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	got, err := engine.FindBinary("/opt/custom/go2rtc")
	if err != nil || got != "/opt/custom/go2rtc" {
		t.Errorf("got %q, %v; want the configured program", got, err)
	}
}

func TestFindBinaryLooksOnThePath(t *testing.T) {
	onPath := t.TempDir()
	home := t.TempDir()
	executable(t, filepath.Join(onPath, "go2rtc"))
	executable(t, filepath.Join(home, "go", "bin", "go2rtc"))
	t.Setenv("PATH", onPath)
	t.Setenv("HOME", home)
	got, err := engine.FindBinary("")
	if err != nil || got != filepath.Join(onPath, "go2rtc") {
		t.Errorf("got %q, %v; want the program on the PATH", got, err)
	}
}

func TestFindBinaryFallsBackToGoBin(t *testing.T) {
	home := t.TempDir()
	executable(t, filepath.Join(home, "go", "bin", "go2rtc"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", home)
	got, err := engine.FindBinary("")
	if err != nil || got != filepath.Join(home, "go", "bin", "go2rtc") {
		t.Errorf("got %q, %v; want the program in ~/go/bin", got, err)
	}
}

func TestFindBinaryExplainsWhenNothingIsFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	got, err := engine.FindBinary("")
	if err == nil {
		t.Fatalf("got %q, want an error", got)
	}
	if !strings.Contains(err.Error(), "GO2RTC_BIN") {
		t.Errorf("error %q does not tell the owner which setting to use", err)
	}
}
