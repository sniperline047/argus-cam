package app

import (
	"context"
	"net"
	"net/netip"
	"time"

	"argus/internal/camadmin"
	"argus/internal/camcheck"
	"argus/internal/cameras"
	"argus/internal/cloud"
	"argus/internal/config"
	"argus/internal/events"
	"argus/internal/netguard"
	"argus/internal/onvif"
	"argus/internal/recorder"
	"argus/internal/roster"
	"argus/internal/rtsp"
	"argus/internal/settings"
	"argus/internal/streams"
)

// Waits used when a camera is looked for or tested from the app.
const (
	searchWait = 3 * time.Second
	reachWait  = 2 * time.Second
)

// CameraTester returns the test a camera must pass before it is saved, using the sign-in and the video paths from
// the settings. Every step only asks the camera something; nothing on it is changed.
func CameraTester(cfg *config.Config) camcheck.Tester {
	return camcheck.Tester{
		Probe: func(ctx context.Context, ip string) bool {
			answered, _ := onvif.Probe(ctx, &net.UDPAddr{}, &net.UDPAddr{IP: net.ParseIP(ip), Port: onvif.DiscoveryPort}, reachWait)
			return len(answered) > 0
		},
		Neighbour: netguard.NeighbourMAC,
		Identify: func(ctx context.Context, ip string) (string, error) {
			return onvif.New(ip, cfg.ONVIFPort, cfg.Username, cfg.Password).HardwareAddress(ctx)
		},
		Describe: func(ctx context.Context, ip string, sharp bool) (string, error) {
			path := cfg.RTSPPathSD
			if sharp {
				path = cfg.RTSPPathHD
			}
			d, err := rtsp.Client{}.Describe(ctx, streams.Address(cfg, ip, path), cfg.Username, cfg.Password)
			return d.Video, err
		},
	}
}

// HomeRule returns the rule for which addresses a camera may have: on the home router's own network while the
// home-network check is on, and on any private network this machine is directly connected to when the owner has
// switched the check off.
func HomeRule(cfg *config.Config, guard *netguard.Guard) netguard.HomeRule {
	return netguard.HomeRule{Gateway: cfg.HomeGatewayIP, Checked: guard.Enabled()}
}

// CameraManager wires the manager that adds, changes and removes cameras to the running parts of the app.
func CameraManager(cfg *config.Config, guard *netguard.Guard, list *roster.Store, track *cameras.Tracker, choices *settings.Store,
	rec *recorder.Recorder, uploads *cloud.Queue, history *events.Store, name func(id string) string,
	logf func(format string, args ...any)) (*camadmin.Manager, error) {
	return camadmin.New(camadmin.Options{
		List: list,
		Home: guard.AtHome,
		Rule: HomeRule(cfg, guard),
		Search: func(ctx context.Context, local netip.Addr, direct []netip.Addr) ([]onvif.Found, error) {
			targets := make([]net.IP, 0, len(direct))
			for _, addr := range direct {
				targets = append(targets, net.IP(addr.AsSlice()))
			}
			return onvif.Search(ctx, net.IP(local.AsSlice()), targets, searchWait)
		},
		Test:     CameraTester(cfg).Run,
		Tracker:  track,
		Settings: choices,
		Recorder: rec,
		Uploads:  uploads,
		Record: func(ev events.Event) {
			if _, err := history.Add(ev); err != nil {
				logf("argus: %v", err)
			}
		},
		Name: name,
		Logf: logf,
	})
}
