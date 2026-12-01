package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type record struct {
	PID    int    `json:"pid"`
	Config string `json:"config"`
}

func writeRecord(path string, r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readRecord(path string) (record, error) {
	var r record
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil || r.PID <= 0 {
		return r, fmt.Errorf("the engine record %s cannot be read", path)
	}
	return r, nil
}

// Keep writes this engine's process ID to its PIDFile again. A newer engine that was started and then stopped
// without ever taking over removed the record, and without one a crash of the app would leave this engine running
// with nothing to find it by.
func (e *Engine) Keep() {
	if e == nil || e.pidFile == "" {
		return
	}
	select {
	case <-e.done:
		return
	default:
	}
	if err := writeRecord(e.pidFile, record{PID: e.pid, Config: filepath.Join(e.dir, configName)}); err != nil {
		e.logf("video engine: could not note its process number, so a crash may leave it running: %v", err)
	}
}

// StopOrphan stops a video engine left running by an earlier run of the app that died without stopping it.
// It reads the record at pidFile and stops that process only if it is still running and is verifiably ours:
// its command line names go2rtc and a config file inside engineDir. It reports whether it stopped one.
// It never looks processes up by name. The record is removed afterwards.
func StopOrphan(pidFile, engineDir string) (bool, error) {
	r, err := readRecord(pidFile)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	defer os.Remove(pidFile)
	if err != nil {
		return false, err
	}
	if syscall.Kill(r.PID, 0) != nil {
		return false, nil
	}
	args, err := commandLine(r.PID)
	if err != nil || !ours(args, r.Config, engineDir) {
		return false, nil
	}
	if err := syscall.Kill(r.PID, syscall.SIGTERM); err != nil {
		return false, fmt.Errorf("stopping the old video engine (process %d): %w", r.PID, err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if syscall.Kill(r.PID, 0) != nil {
			return true, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := syscall.Kill(r.PID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return false, fmt.Errorf("stopping the old video engine (process %d): %w", r.PID, err)
	}
	return true, nil
}

func ours(args []string, config, engineDir string) bool {
	if len(args) == 0 || config == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(engineDir), filepath.Clean(config))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	namesEngine, namesConfig := false, false
	for _, a := range args {
		if strings.Contains(filepath.Base(a), "go2rtc") {
			namesEngine = true
		}
		if a == config {
			namesConfig = true
		}
	}
	return namesEngine && namesConfig
}
