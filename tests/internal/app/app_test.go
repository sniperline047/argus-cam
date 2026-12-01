package app_test

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"argus/internal/app"
	"argus/internal/config"
)

func TestSecretForms(t *testing.T) {
	forms := app.SecretForms("a b/c@d")
	for _, want := range []string{"a b/c@d", "a+b%2Fc%40d", "a%20b%2Fc@d", "a%20b%2Fc%40d"} {
		if !slices.Contains(forms, want) {
			t.Errorf("forms %v are missing %q", forms, want)
		}
	}
}

func TestDevelopmentPagesNeverWithRemoteAccess(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("DEVELOPMENT COPY"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(pages fs.FS) string {
		data, _ := fs.ReadFile(pages, "index.html")
		return string(data)
	}
	var logged []string
	logf := func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	if got := read(app.PageFiles(dir, true, logf)); got == "DEVELOPMENT COPY" || got == "" {
		t.Errorf("with remote access on the development folder was served: %q", got)
	}
	if len(logged) != 0 {
		t.Errorf("logged %v with remote access on", logged)
	}
	if got := read(app.PageFiles(dir, false, logf)); got != "DEVELOPMENT COPY" {
		t.Errorf("with remote access off the development folder was not served: %q", got)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "for development") {
		t.Errorf("log = %v, want one line saying the development folder is in use", logged)
	}
	if got := read(app.PageFiles("", false, logf)); got == "DEVELOPMENT COPY" || got == "" {
		t.Errorf("without a folder: %q", got)
	}
}

func TestOneCopyPerStateFolder(t *testing.T) {
	dir := t.TempDir()
	unlock, err := app.LockState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.LockState(dir); err == nil || !strings.Contains(err.Error(), "another copy of argus is already running") {
		t.Errorf("a second copy: %v", err)
	}
	unlock()
	again, err := app.LockState(dir)
	if err != nil {
		t.Errorf("after the first copy stopped: %v", err)
	} else {
		again()
	}
}

// The settings below also say APP_LISTEN=off with remote access off, which Run refuses one step after the check
// under test, so a Run that missed the check still stops before it opens or starts anything.
func TestTheAppDoesNotStartWhenClipsWouldGoUpUnlocked(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	body := "CAMERA_USERNAME=u\nCAMERA_PASSWORD=p\nRTSP_PORT=554\nRTSP_PATH_HD=/hd\nRTSP_PATH_SD=/sd\nONVIF_PORT=80\nCAMERA_1_IP=192.0.2.1\n" +
		"APP_STATE_DIR=" + filepath.Join(dir, "state") + "\nAPP_LISTEN=off\nTAILSCALE_HOSTNAME=\n" +
		"CLOUD_ENDPOINT=https://s3.example.com\nCLOUD_BUCKET=home-clips\nCLOUD_REGION=auto\nCLOUD_ACCESS_KEY=a\nCLOUD_SECRET_KEY=s\n"
	if err := os.WriteFile(env, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	err := app.Run(env, log.New(&logged, "", 0))
	if err == nil || err.Error() != config.NoLockKey {
		t.Fatalf("Run with cloud upload set up and no locking key: %v, want the refusal that says what to do", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "state")); statErr == nil {
		t.Error("the state folder was created before the refusal")
	}
}
