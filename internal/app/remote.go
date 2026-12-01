package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"argus/internal/config"
	"argus/internal/maintenance"
	"argus/internal/server"
	"argus/internal/tailnet"
)

const remoteRetry = 30 * time.Second

// forceSignInMarker is a file in the state folder that makes the next start ask Tailscale for a fresh
// sign-in. It is needed once after the state is moved to another kind of machine.
const forceSignInMarker = "force-sign-in"

func keepRemote(ctx context.Context, cfg *config.Config, srv *server.Server, door *maintenance.Door, remote *http.Server, logger *log.Logger) {
	last := ""
	for ctx.Err() == nil {
		err := serveRemote(ctx, cfg, srv, door, remote, logger)
		if err == nil || errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
			return
		}
		if err.Error() != last {
			last = err.Error()
			logger.Printf("argus: remote access is off, retrying every %s: %v", remoteRetry, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(remoteRetry):
		}
	}
}

// certificateWait is how long start-up waits for the HTTPS certificate before serving without it.
const certificateWait = 3 * time.Minute

func serveRemote(ctx context.Context, cfg *config.Config, srv *server.Server, door *maintenance.Door, remote *http.Server, logger *log.Logger) error {
	dir := filepath.Join(cfg.StateDir, "tailscale")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating the Tailscale folder: %w", err)
	}
	logger.Printf("argus: joining your Tailscale network as %q", cfg.TailscaleName)
	marker := filepath.Join(cfg.StateDir, forceSignInMarker)
	if _, err := os.Stat(marker); err == nil {
		logger.Printf("argus: asking Tailscale for a fresh sign-in; open the link below and approve it")
		_ = os.Setenv("TSNET_FORCE_LOGIN", "1")
	}
	node, err := tailnet.Start(ctx, cfg.TailscaleName, dir, logger.Printf)
	if err != nil {
		return fmt.Errorf("joining the Tailscale network: %w", err)
	}
	defer node.Close()
	_ = os.Unsetenv("TSNET_FORCE_LOGIN")
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Printf("argus: could not remove %s, so the next start will ask for sign-in again: %v", marker, err)
	}

	certCtx, stopCert := context.WithTimeout(ctx, certificateWait)
	err = node.FetchCertificate(certCtx)
	stopCert()
	if err != nil {
		logger.Printf("argus: could not get the secure certificate for %s yet, so the page may not open; it is tried again when a device connects: %v", node.Host, err)
	} else {
		logger.Printf("argus: the secure certificate for %s is ready", node.Host)
	}

	ln, err := node.Listen()
	if err != nil {
		return fmt.Errorf("opening the Tailscale page: %w", err)
	}
	if door != nil {
		door.Identify = node.IdentifyAddr
		doorCtx, stopDoor := context.WithCancel(ctx)
		doorDone := make(chan struct{})
		go func() {
			defer close(doorDone)
			door.Run(doorCtx, node, cfg.Maintenance.Port)
		}()
		defer func() {
			stopDoor()
			<-doorDone
		}()
	}
	remote.Handler = srv.Handler(server.Site{
		Scheme: "https",
		Hosts:  []string{node.Host},
		Identify: func(r *http.Request) (server.Caller, error) {
			id, name, user, err := node.Identify(r)
			if err != nil {
				return server.Caller{}, err
			}
			return server.Caller{DeviceID: id, DeviceName: name, User: user}, nil
		},
	})
	logger.Printf("argus: from your other devices on Tailscale, open https://%s", node.Host)
	return remote.Serve(ln)
}
