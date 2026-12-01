package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// FindBinary returns the go2rtc program to run: configured if set, else go2rtc on the PATH, else ~/go/bin/go2rtc.
func FindBinary(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if path, err := exec.LookPath("go2rtc"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		path := filepath.Join(home, "go", "bin", "go2rtc")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("go2rtc was not found; set GO2RTC_BIN in the settings file")
}
