package door

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"argus/internal/certroots"
	"argus/internal/dnsfix"
	"argus/internal/logfile"
)

// Defaults for Helper fields left at zero.
const (
	DefaultJoinRetry    = 30 * time.Second
	DefaultShutdownWait = 10 * time.Second
)

// LockName is the file in the state folder that keeps two copies of the helper from sharing it.
const LockName = "argus-door.lock"

// Helper is the whole program: it reads its settings file, joins Tailscale through Join and serves the door.
type Helper struct {
	Join   JoinFunc
	Logger *log.Logger
	// JoinRetry is the wait between attempts to join Tailscale.
	JoinRetry time.Duration
	// ShutdownWait is the longest Run waits for open connections and Tailscale to close after ctx ends.
	ShutdownWait time.Duration
	// Tune, when set, may adjust the door before it starts serving.
	Tune func(*Door)
}

// Run serves the door with the settings file at settingsPath until ctx ends, then returns nil. It never waits
// longer than ShutdownWait to stop. With DOOR_LOG_FILE set, the logger writes to that file while Run runs.
func (h Helper) Run(ctx context.Context, settingsPath string) (failure error) {
	if h.Join == nil || h.Logger == nil {
		return errors.New("the helper was started without a way to join Tailscale or without a log")
	}
	if h.JoinRetry <= 0 {
		h.JoinRetry = DefaultJoinRetry
	}
	if h.ShutdownWait <= 0 {
		h.ShutdownWait = DefaultShutdownWait
	}
	logger := h.Logger
	s, err := LoadSettings(settingsPath)
	if err != nil {
		return err
	}
	if s.LogFile != "" {
		file, err := logfile.Open(s.LogFile, int64(s.LogMaxMB)<<20)
		if err != nil {
			return err
		}
		before := logger.Writer()
		logger.SetOutput(file)
		defer func() {
			if failure != nil {
				logger.Printf("argus-door: %v", failure)
			}
			logger.SetOutput(before)
			_ = file.Close()
		}()
	}
	if path := certroots.Apply(); path != "" {
		logger.Printf("argus-door: trusting the certificate authorities listed in %s", path)
	}
	if dnsfix.Apply(s.DNSServers) {
		logger.Printf("argus-door: this system has no name-lookup settings, using %s", strings.Join(s.DNSServers, ", "))
	}
	if err := os.MkdirAll(s.StateDir, 0o700); err != nil {
		return fmt.Errorf("creating the helper's state folder: %w", err)
	}
	if err := os.Chmod(s.StateDir, 0o700); err != nil {
		return fmt.Errorf("making the helper's state folder private: %w", err)
	}
	unlock, err := Lock(s.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	keys := filepath.Join(s.StateDir, "tailscale")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		return fmt.Errorf("creating the helper's Tailscale folder: %w", err)
	}

	logger.Printf("argus-door: starting; these Tailscale sign-ins may reach the SSH server on this machine: %s", strings.Join(s.AllowedLogins, ", "))
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		h.serve(ctx, s, keys)
	}()
	<-ctx.Done()
	logger.Printf("argus-door: stopping")
	select {
	case <-finished:
		logger.Printf("argus-door: stopped")
	case <-time.After(h.ShutdownWait):
		logger.Printf("argus-door: not everything closed within %s; stopping anyway", h.ShutdownWait)
	}
	return nil
}

func (h Helper) serve(ctx context.Context, s *Settings, keys string) {
	logger := h.Logger
	last := ""
	for ctx.Err() == nil {
		logger.Printf("argus-door: joining your Tailscale network as %q", s.Hostname)
		node, err := h.Join(ctx, s.Hostname, keys, logger.Printf)
		if err == nil {
			d := &Door{Target: s.Target, Allowed: s.AllowedLogins, WhoIs: node.WhoIs, Logf: logger.Printf}
			if h.Tune != nil {
				h.Tune(d)
			}
			d.Run(ctx, node, s.Port)
			_ = node.Close()
			return
		}
		if ctx.Err() != nil {
			return
		}
		if err.Error() != last {
			last = err.Error()
			logger.Printf("argus-door: could not join your Tailscale network, trying again every %s: %v", h.JoinRetry, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(h.JoinRetry):
		}
	}
}

// Lock holds an exclusive lock on <dir>/argus-door.lock until the returned function is called, so two copies of
// the helper never share one set of Tailscale keys.
func Lock(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, LockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the helper's state folder lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another copy of argus-door is already running with this state folder")
		}
		return nil, fmt.Errorf("locking the helper's state folder: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
