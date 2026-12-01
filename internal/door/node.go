package door

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tsnet"
)

// DebugEnv, when set in the environment, sends Tailscale's own messages to the helper's log.
const DebugEnv = "ARGUS_DOOR_TAILSCALE_DEBUG"

// JoinFunc joins the Tailscale network as hostname, keeping the device's keys in dir. On first use it logs a
// sign-in link through logf and waits until the owner approves it.
type JoinFunc func(ctx context.Context, hostname, dir string, logf func(format string, args ...any)) (Node, error)

type tailscaleNode struct {
	srv  *tsnet.Server
	lc   *local.Client
	name string
}

// Join is the JoinFunc that really joins Tailscale. The device it makes listens on nothing by itself: no page,
// no local port, only what ListenTCP opens on its Tailscale name.
func Join(ctx context.Context, hostname, dir string, logf func(format string, args ...any)) (Node, error) {
	debug := os.Getenv(DebugEnv) != ""
	srv := &tsnet.Server{
		Hostname: hostname,
		Dir:      dir,
		Logf:     func(string, ...any) {},
		UserLogf: UserLog(logf, time.Now, debug),
	}
	if debug {
		srv.Logf = logf
	}
	status, err := srv.Up(ctx)
	if err != nil {
		_ = srv.Close()
		return nil, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		return nil, err
	}
	name := hostname
	if status != nil && status.Self != nil && status.Self.DNSName != "" {
		name = strings.TrimSuffix(status.Self.DNSName, ".")
	}
	return &tailscaleNode{srv: srv, lc: lc, name: name}, nil
}

func (n *tailscaleNode) ListenTCP(port int) (net.Listener, error) {
	return n.srv.Listen("tcp", ":"+strconv.Itoa(port))
}

func (n *tailscaleNode) WhoIs(ctx context.Context, remoteAddr string) (Caller, error) {
	who, err := n.lc.WhoIs(ctx, remoteAddr)
	if err != nil {
		return Caller{}, err
	}
	return CallerFrom(who)
}

func (n *tailscaleNode) Name() string { return n.name }

func (n *tailscaleNode) Close() error { return n.srv.Close() }

// CallerFrom turns Tailscale's answer about a connection into a Caller. It fails when the answer names no
// device. The sign-in name is kept only when the answer's user is the device's own user.
func CallerFrom(who *apitype.WhoIsResponse) (Caller, error) {
	if who == nil || who.Node == nil || who.Node.StableID == "" {
		return Caller{}, errors.New("caller is not a known device")
	}
	node := who.Node
	c := Caller{
		ID:      string(node.StableID),
		Name:    node.ComputedName,
		Tagged:  node.IsTagged(),
		Outside: !node.Sharer.IsZero() || node.Hostinfo.Valid() && node.Hostinfo.ShareeNode(),
	}
	if c.Name == "" {
		c.Name = strings.TrimSuffix(node.Name, ".")
	}
	if who.UserProfile != nil && !node.User.IsZero() && who.UserProfile.ID == node.User {
		c.Login = who.UserProfile.LoginName
	}
	return c, nil
}

// SignInLink returns the web link in one of Tailscale's own messages, or "" when it holds none.
func SignInLink(message string) string {
	i := strings.Index(message, "https://")
	if i < 0 {
		return ""
	}
	link := message[i:]
	if end := strings.IndexAny(link, " \t\r\n"); end >= 0 {
		link = link[:end]
	}
	return link
}

// UserLog returns the function Tailscale's own messages are sent to. A message holding the sign-in link is
// logged through logf in plain words, at most once a minute for the same link; the others are dropped unless
// debug is set.
func UserLog(logf func(format string, args ...any), now func() time.Time, debug bool) func(format string, args ...any) {
	var mu sync.Mutex
	var lastLink string
	var lastAt time.Time
	return func(format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		link := SignInLink(message)
		if link == "" {
			if debug {
				logf("argus-door: Tailscale: %s", message)
			}
			return
		}
		mu.Lock()
		at := now()
		repeat := link == lastLink && at.Sub(lastAt) < time.Minute
		if !repeat {
			lastLink, lastAt = link, at
		}
		mu.Unlock()
		if !repeat {
			logf("argus-door: this helper is not on your Tailscale network yet. On a device where you are signed in to Tailscale, open this link and approve the new device: %s", link)
		}
	}
}
