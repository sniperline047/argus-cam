// Package dnsfix makes name lookups work on systems with no resolver settings file, such as Android.
package dnsfix

import (
	"context"
	"net"
	"os"
	"time"
)

// ResolverFile is the system resolver settings file whose absence turns the fallback on.
const ResolverFile = "/etc/resolv.conf"

// Apply sends name lookups to servers when ResolverFile is missing. Without that file Go asks this machine
// itself, where nothing answers. It reports whether it took over.
func Apply(servers []string) bool {
	if _, err := os.Stat(ResolverFile); err == nil || len(servers) == 0 {
		return false
	}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(PickServer(servers, address), "53"))
		},
	}
	return true
}

// PickServer maps Go's two built-in fallback addresses onto the first and second configured server,
// so Go's own retry moves on to the second server when the first does not answer.
func PickServer(servers []string, address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil && host != "127.0.0.1" && len(servers) > 1 {
		return servers[1]
	}
	return servers[0]
}
