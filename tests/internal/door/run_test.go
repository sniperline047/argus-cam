package door_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/door"
)

// syncWriter collects what the helper logs.
type syncWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

type helperRun struct {
	t      *testing.T
	out    *syncWriter
	logger *log.Logger
	stop   context.CancelFunc
	done   chan error
}

func startHelper(t *testing.T, h door.Helper, settingsPath string) *helperRun {
	t.Helper()
	r := &helperRun{t: t, out: &syncWriter{}, done: make(chan error, 1)}
	r.logger = log.New(r.out, "", 0)
	h.Logger = r.logger
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() { r.done <- h.Run(ctx, settingsPath) }()
	t.Cleanup(cancel)
	return r
}

func (r *helperRun) wait() error {
	r.t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(10 * time.Second):
		r.t.Fatal("Run did not return")
		return nil
	}
}

func listener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func TestHelperServesUntilStopped(t *testing.T) {
	tg := newTarget(t, "echo")
	state := filepath.Join(t.TempDir(), "door-state")
	logFile := filepath.Join(t.TempDir(), "door.log")
	path := writeSettings(t, state, map[string]string{"DOOR_TARGET": tg.addr(), "DOOR_PORT": "2200", "DOOR_LOG_FILE": logFile})
	ln := listener(t)
	node := &fakeNode{lns: []net.Listener{ln}, who: &callers{}, closing: make(chan struct{})}
	var gotName, gotDir atomic.Value
	join := func(_ context.Context, hostname, dir string, _ func(string, ...any)) (door.Node, error) {
		gotName.Store(hostname)
		gotDir.Store(dir)
		return node, nil
	}
	r := startHelper(t, door.Helper{Join: join}, path)
	logged := func() string {
		data, _ := os.ReadFile(logFile)
		return string(data)
	}
	waitFor(t, "the door to open", func() bool { return strings.Contains(logged(), "open on port 2200 of spare-door.example.ts.net") })

	c := node.who.dial(t, ln.Addr().String(), &owner)
	if got, err := roundTrip(c, "hello"); err != nil || got != "hello\n" {
		t.Fatalf("the owner through the helper: %q %v", got, err)
	}
	if !closed(node.who.dial(t, ln.Addr().String(), &guest)) {
		t.Error("another sign-in was let through")
	}
	if gotName.Load() != "spare-door" || gotDir.Load() != filepath.Join(state, "tailscale") {
		t.Errorf("joined as %v with keys in %v", gotName.Load(), gotDir.Load())
	}
	for _, dir := range []string{state, filepath.Join(state, "tailscale")} {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, want a folder with mode 700", dir, err)
		}
	}
	if info, err := os.Stat(logFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log file: %v, want mode 600", err)
	}
	if _, err := door.Lock(state); err == nil || !strings.Contains(err.Error(), "another copy of argus-door is already running") {
		t.Errorf("the state folder was not locked while the helper ran: %v", err)
	}

	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
	select {
	case <-node.closing:
	default:
		t.Error("the Tailscale device was not closed")
	}
	if !closed(c) {
		t.Error("an open connection survived the stop")
	}
	for _, want := range []string{
		"these Tailscale sign-ins may reach the SSH server on this machine: owner@example.com",
		`joining your Tailscale network as "spare-door"`,
		"passing allowed devices to the SSH server at " + tg.addr(),
		"opened for owner-laptop",
		"guest-tablet (signed in as guest@example.com) was turned away",
		"argus-door: stopping",
		"argus-door: stopped",
	} {
		if !strings.Contains(logged(), want) {
			t.Errorf("log file lacks %q:\n%s", want, logged())
		}
	}
	if r.out.String() != "" || r.logger.Writer() != io.Writer(r.out) {
		t.Errorf("with a log file set, lines went elsewhere or the log was not handed back: %q", r.out.String())
	}
	unlock, err := door.Lock(state)
	if err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	unlock()
}

func TestHelperKeepsTryingToJoin(t *testing.T) {
	tg := newTarget(t, "echo")
	path := writeSettings(t, filepath.Join(t.TempDir(), "door-state"), map[string]string{"DOOR_TARGET": tg.addr()})
	ln := listener(t)
	node := &fakeNode{lns: []net.Listener{ln}, who: &callers{}}
	var tries atomic.Int32
	join := func(context.Context, string, string, func(string, ...any)) (door.Node, error) {
		if tries.Add(1) <= 3 {
			return nil, errors.New("no internet yet")
		}
		return node, nil
	}
	r := startHelper(t, door.Helper{Join: join, JoinRetry: 5 * time.Millisecond}, path)
	waitFor(t, "the door to open", func() bool { return strings.Contains(r.out.String(), "open on port 2222") })
	if n := strings.Count(r.out.String(), "could not join your Tailscale network, trying again every 5ms: no internet yet"); n != 1 {
		t.Errorf("three failures with the same cause were logged %d times, want once:\n%s", n, r.out.String())
	}
	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
}

func TestHelperStopsWhileWaitingToJoin(t *testing.T) {
	path := writeSettings(t, filepath.Join(t.TempDir(), "door-state"), map[string]string{"DOOR_TARGET": "127.0.0.1:1"})
	joining := make(chan struct{})
	join := func(ctx context.Context, _, _ string, logf func(string, ...any)) (door.Node, error) {
		logf("argus-door: waiting for the owner to approve")
		close(joining)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r := startHelper(t, door.Helper{Join: join}, path)
	<-joining
	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
	if out := r.out.String(); strings.Contains(out, "could not join") || !strings.Contains(out, "waiting for the owner to approve") || !strings.Contains(out, "argus-door: stopped") {
		t.Errorf("log:\n%s", out)
	}
}

func TestHelperStopsWhileWaitingToTryAgain(t *testing.T) {
	path := writeSettings(t, filepath.Join(t.TempDir(), "door-state"), map[string]string{"DOOR_TARGET": "127.0.0.1:1"})
	join := func(context.Context, string, string, func(string, ...any)) (door.Node, error) {
		return nil, errors.New("no internet yet")
	}
	r := startHelper(t, door.Helper{Join: join, JoinRetry: time.Hour}, path)
	waitFor(t, "the first failure", func() bool { return strings.Contains(r.out.String(), "could not join") })
	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
}

func TestHelperShutdownNeverHangs(t *testing.T) {
	tg := newTarget(t, "echo")
	path := writeSettings(t, filepath.Join(t.TempDir(), "door-state"), map[string]string{"DOOR_TARGET": tg.addr()})
	ln := listener(t)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	node := &fakeNode{lns: []net.Listener{ln}, who: &callers{}, closing: make(chan struct{}), hang: hang}
	join := func(context.Context, string, string, func(string, ...any)) (door.Node, error) { return node, nil }
	r := startHelper(t, door.Helper{Join: join, ShutdownWait: 50 * time.Millisecond}, path)
	waitFor(t, "the door to open", func() bool { return strings.Contains(r.out.String(), "open on port 2222") })
	c := node.who.dial(t, ln.Addr().String(), &owner)
	if got, err := roundTrip(c, "x"); err != nil || got != "x\n" {
		t.Fatalf("before shutdown: %q %v", got, err)
	}
	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
	<-node.closing
	if !strings.Contains(r.out.String(), "not everything closed within 50ms; stopping anyway") {
		t.Errorf("log:\n%s", r.out.String())
	}
	if !closed(c) {
		t.Error("the open connection survived the stop")
	}
}

func TestHelperTuneAdjustsTheDoor(t *testing.T) {
	tg := newTarget(t, "echo")
	path := writeSettings(t, filepath.Join(t.TempDir(), "door-state"), map[string]string{"DOOR_TARGET": tg.addr()})
	ln := listener(t)
	node := &fakeNode{lns: []net.Listener{ln}, who: &callers{}}
	join := func(context.Context, string, string, func(string, ...any)) (door.Node, error) { return node, nil }
	r := startHelper(t, door.Helper{Join: join, Tune: func(d *door.Door) { d.Idle = 200 * time.Millisecond }}, path)
	waitFor(t, "the door to open", func() bool { return strings.Contains(r.out.String(), "open on port 2222") })
	c := node.who.dial(t, ln.Addr().String(), &owner)
	if !closed(c) {
		t.Error("the idle limit set through Tune was not used")
	}
	r.stop()
	if err := r.wait(); err != nil {
		t.Errorf("Run after stop: %v", err)
	}
}

func TestHelperRefusesToStart(t *testing.T) {
	never := func(context.Context, string, string, func(string, ...any)) (door.Node, error) {
		t.Error("the helper tried to join Tailscale although it must not start")
		return nil, errors.New("unreachable")
	}
	run := func(h door.Helper, path string) (error, string) {
		out := &syncWriter{}
		if h.Logger == nil {
			h.Logger = log.New(out, "", 0)
		}
		return h.Run(context.Background(), path), out.String()
	}
	tmp := t.TempDir()
	state := filepath.Join(tmp, "door-state")

	if err, _ := run(door.Helper{Join: never}, filepath.Join(tmp, "missing.env")); err == nil {
		t.Error("started without a settings file")
	}
	if err := (door.Helper{Join: never}).Run(context.Background(), writeSettings(t, state, nil)); err == nil {
		t.Error("started without a log")
	}
	if err, _ := run(door.Helper{}, writeSettings(t, state, nil)); err == nil {
		t.Error("started without a way to join Tailscale")
	}

	path := writeSettings(t, state, map[string]string{"DOOR_LOG_FILE": filepath.Join(tmp, "no-such-folder", "door.log")})
	if err, _ := run(door.Helper{Join: never}, path); err == nil || !strings.Contains(err.Error(), "log file") {
		t.Errorf("a log file that cannot be opened: %v", err)
	}

	plainFile := filepath.Join(tmp, "a-file")
	if err := os.WriteFile(plainFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(tmp, "door.log")
	path = writeSettings(t, filepath.Join(plainFile, "state"), map[string]string{"DOOR_LOG_FILE": logFile})
	err, _ := run(door.Helper{Join: never}, path)
	if err == nil || !strings.Contains(err.Error(), "creating the helper's state folder") {
		t.Errorf("a state folder that cannot be made: %v", err)
	}
	if data, _ := os.ReadFile(logFile); !strings.Contains(string(data), "argus-door: creating the helper's state folder") {
		t.Errorf("the failure was not written to the log file: %q", data)
	}

	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := door.Lock(state)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err, _ := run(door.Helper{Join: never}, writeSettings(t, state, nil)); err == nil || !strings.Contains(err.Error(), "another copy of argus-door is already running") {
		t.Errorf("a second copy with the same state folder: %v", err)
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	unlock, err := door.Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, door.LockName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("lock file: %v, want mode 600", err)
	}
	if _, err := door.Lock(dir); err == nil {
		t.Error("the same folder was locked twice")
	}
	unlock()
	again, err := door.Lock(dir)
	if err != nil {
		t.Fatalf("after unlocking: %v", err)
	}
	again()
	if _, err := door.Lock(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing folder was locked")
	}
}
