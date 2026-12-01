// Package tailnet joins the app to the owner's Tailscale network as its own device.
package tailnet

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"

	"tailscale.com/client/local"
	"tailscale.com/tsnet"
)

// debugEnv, when set in the environment, sends Tailscale's internal messages to the app log.
const debugEnv = "ARGUS_TAILSCALE_DEBUG"

// Node is the app's presence on the Tailscale network.
type Node struct {
	srv *tsnet.Server
	lc  *local.Client

	// Host is the HTTPS name other devices on the network use to open the app.
	Host string
}

// Start joins the network, keeping the device's keys in dir. On first use it logs a sign-in link through logf
// and waits until the owner approves it.
func Start(ctx context.Context, hostname, dir string, logf func(format string, args ...any)) (*Node, error) {
	srv := &tsnet.Server{
		Hostname: hostname,
		Dir:      dir,
		Logf:     func(string, ...any) {},
		UserLogf: logf,
	}
	if os.Getenv(debugEnv) != "" {
		srv.Logf = logf
	}
	if _, err := srv.Up(ctx); err != nil {
		_ = srv.Close()
		return nil, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		return nil, err
	}
	domains := srv.CertDomains()
	if len(domains) == 0 {
		_ = srv.Close()
		return nil, errors.New("this Tailscale network has no HTTPS names yet; turn on MagicDNS and HTTPS Certificates in the Tailscale admin console (DNS page)")
	}
	return &Node{srv: srv, lc: lc, Host: domains[0]}, nil
}

// FetchCertificate gets the HTTPS certificate for Host now, or confirms the saved one is still good. The first
// certificate for a new name takes longer than a connecting device is willing to wait, so it is fetched before
// the page is served.
func (n *Node) FetchCertificate(ctx context.Context) error {
	_, _, err := n.lc.CertPair(ctx, n.Host)
	return err
}

// Listen returns an HTTPS listener that only devices on the Tailscale network can reach.
func (n *Node) Listen() (net.Listener, error) {
	return n.srv.ListenTLS("tcp", ":443")
}

// ListenTCP returns a plain TCP listener on port that only devices on the Tailscale network can reach.
func (n *Node) ListenTCP(port int) (net.Listener, error) {
	return n.srv.Listen("tcp", ":"+strconv.Itoa(port))
}

// Identify returns the calling device's stable ID, its name and its owner's sign-in name.
func (n *Node) Identify(r *http.Request) (id, name, user string, err error) {
	return n.IdentifyAddr(r.Context(), r.RemoteAddr)
}

// IdentifyAddr is Identify for a connection's remote address.
func (n *Node) IdentifyAddr(ctx context.Context, addr string) (id, name, user string, err error) {
	who, err := n.lc.WhoIs(ctx, addr)
	if err != nil {
		return "", "", "", err
	}
	if who.Node == nil || who.Node.StableID == "" {
		return "", "", "", errors.New("caller is not a known device")
	}
	name = who.Node.ComputedName
	if name == "" {
		name = who.Node.Name
	}
	if who.UserProfile != nil {
		user = who.UserProfile.LoginName
	}
	return string(who.Node.StableID), name, user, nil
}

// Close leaves the network without forgetting the device's keys.
func (n *Node) Close() error { return n.srv.Close() }
