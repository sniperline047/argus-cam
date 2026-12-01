package engine_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"argus/internal/engine"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// leftover starts a stand-in for an engine left behind by a crash, the way the app would have started it,
// and writes the record the app keeps.
func leftover(t *testing.T, name, config, pidFile string) int {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntrap 'exit 0' TERM\nwhile :; do sleep 0.1; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-c", config)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	data, _ := json.Marshal(map[string]any{"pid": pid, "config": config})
	if err := os.WriteFile(pidFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	return pid
}

func TestStopOrphanStopsOnlyOurOwnEngine(t *testing.T) {
	state := shortDir(t)
	engineDir := filepath.Join(state, "engine")
	pidFile := filepath.Join(state, "engine.pid")
	ownConfig := filepath.Join(engineDir, "argus-1", "engine.yaml")

	pid := leftover(t, "go2rtc", ownConfig, pidFile)
	stopped, err := engine.StopOrphan(pidFile, engineDir)
	if err != nil || !stopped {
		t.Fatalf("our own leftover engine: stopped=%v err=%v", stopped, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		t.Error("the leftover engine is still running")
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("the record was not removed")
	}

	for name, tc := range map[string]struct{ bin, config string }{
		"not named go2rtc":            {"something-else", ownConfig},
		"config outside our folder":   {"go2rtc", filepath.Join(state, "elsewhere", "engine.yaml")},
		"config in a look-alike path": {"go2rtc", engineDir + "-other/argus-1/engine.yaml"},
	} {
		pid := leftover(t, tc.bin, tc.config, pidFile)
		stopped, err := engine.StopOrphan(pidFile, engineDir)
		if err != nil || stopped {
			t.Errorf("%s: stopped=%v err=%v, want it left alone", name, stopped, err)
		}
		if !alive(pid) {
			t.Errorf("%s: a process that is not verifiably ours was stopped", name)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func TestStopOrphanWithNothingToStop(t *testing.T) {
	state := shortDir(t)
	pidFile := filepath.Join(state, "engine.pid")
	if stopped, err := engine.StopOrphan(pidFile, filepath.Join(state, "engine")); stopped || err != nil {
		t.Errorf("no record: stopped=%v err=%v", stopped, err)
	}

	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"pid": cmd.Process.Pid, "config": filepath.Join(state, "engine", "x", "engine.yaml")})
	if err := os.WriteFile(pidFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if stopped, err := engine.StopOrphan(pidFile, filepath.Join(state, "engine")); stopped || err != nil {
		t.Errorf("a process that already ended: stopped=%v err=%v", stopped, err)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("a stale record was kept")
	}

	if err := os.WriteFile(pidFile, []byte("rubbish"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stopped, _ := engine.StopOrphan(pidFile, filepath.Join(state, "engine")); stopped {
		t.Error("an unreadable record stopped something")
	}
}

func TestStartKeepsARecordThatStopRemoves(t *testing.T) {
	parent := shortDir(t)
	pidFile := filepath.Join(parent, "engine.pid")
	first, err := engine.Start(t.Context(), engine.Options{Bin: fakeEngine(t), Dir: parent, Logf: (&logs{}).logf, PIDFile: pidFile})
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		PID    int    `json:"pid"`
		Config string `json:"config"`
	}
	data, err := os.ReadFile(pidFile)
	if err != nil || json.Unmarshal(data, &r) != nil || r.PID <= 0 || filepath.Dir(filepath.Dir(r.Config)) != parent {
		t.Fatalf("record after start = %s, %v", data, err)
	}
	info, _ := os.Stat(pidFile)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("record mode = %o, want 600", perm)
	}

	second, err := engine.Start(t.Context(), engine.Options{Bin: fakeEngine(t), Dir: parent, Logf: (&logs{}).logf, PIDFile: pidFile})
	if err != nil {
		t.Fatal(err)
	}
	first.Stop()
	if _, err := os.Stat(pidFile); err != nil {
		t.Fatal("stopping the replaced engine removed the record of the one still running")
	}
	second.Stop()
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("the record is still there after the last engine stopped")
	}
}

func TestKeepPutsBackTheRecordAStoppedNewerEngineTookAway(t *testing.T) {
	parent := shortDir(t)
	pidFile := filepath.Join(parent, "engine.pid")
	first, err := engine.Start(t.Context(), engine.Options{Bin: fakeEngine(t), Dir: parent, Logf: (&logs{}).logf, PIDFile: pidFile})
	if err != nil {
		t.Fatal(err)
	}
	firstRecord, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.Start(t.Context(), engine.Options{Bin: fakeEngine(t), Dir: parent, Logf: (&logs{}).logf, PIDFile: pidFile})
	if err != nil {
		t.Fatal(err)
	}
	second.Stop()
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("the newer engine's record is still there after it stopped: %v", err)
	}
	second.Keep()
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("an engine that has stopped wrote a record of itself")
	}

	first.Keep()
	data, err := os.ReadFile(pidFile)
	if err != nil || string(data) != string(firstRecord) {
		t.Fatalf("record after Keep = %s, %v; want the running engine's own, %s", data, err, firstRecord)
	}
	if info, _ := os.Stat(pidFile); info.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %o, want 600", info.Mode().Perm())
	}
	select {
	case <-first.Done():
		t.Fatal("the engine in use stopped")
	default:
	}
	first.Stop()
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("the record is still there after the last engine stopped")
	}

	var none *engine.Engine
	none.Keep()
	(&engine.Engine{}).Keep()
}

func TestReadyWaitIsUsed(t *testing.T) {
	parent := shortDir(t)
	start := time.Now()
	_, err := engine.Start(t.Context(), engine.Options{Bin: script(t, "exec sleep 30\n"), Dir: parent, Logf: (&logs{}).logf, ReadyWait: 200 * time.Millisecond})
	if err == nil {
		t.Fatal("start succeeded although nothing answered")
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("a 200 ms limit took %s", took)
	}
}
