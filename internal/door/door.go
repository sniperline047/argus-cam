package door

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Defaults for Door fields left at zero.
const (
	DefaultMaxOpen      = 2
	DefaultIdle         = 15 * time.Minute
	DefaultRecheck      = 30 * time.Second
	DefaultWhoIsTimeout = 10 * time.Second
	DefaultDialTimeout  = 5 * time.Second
	// MaxIdentifying is how many connections may be waiting for Tailscale to name them at once; more are closed.
	MaxIdentifying = 8
	// LogEvery is how often the same device's refusals are logged at most.
	LogEvery = time.Minute
	// MaxLogKeys is how many devices the refusal log keeps apart; past it, the rest share one line per LogEvery.
	MaxLogKeys = 64
)

// Caller is what Tailscale says about the device behind a connection.
type Caller struct {
	// ID is the device's stable Tailscale ID and Name its name on the network.
	ID   string
	Name string
	// Login is the Tailscale sign-in name of the device's user, or empty when it has none.
	Login string
	// Tagged is set for a tagged device, which acts as a machine and not as its user.
	Tagged bool
	// Outside is set for a device of another Tailscale network that this helper's device was shared with.
	Outside bool
}

// WhoIs asks Tailscale which device is behind a connection's remote address.
type WhoIs func(ctx context.Context, remoteAddr string) (Caller, error)

// Node is the part of the helper's Tailscale device the door needs.
type Node interface {
	ListenTCP(port int) (net.Listener, error)
	WhoIs(ctx context.Context, remoteAddr string) (Caller, error)
	// Name is the name other devices on the network use to reach the helper.
	Name() string
	Close() error
}

// Door passes each accepted connection to Target when its caller is a person's own device signed in with one of
// the Allowed names. Everything else is closed at once. The caller is asked about again every RecheckEvery for as
// long as the connection is open.
type Door struct {
	Target       string
	Allowed      []string
	WhoIs        WhoIs
	Logf         func(format string, args ...any)
	MaxOpen      int
	Idle         time.Duration
	RecheckEvery time.Duration
	WhoIsTimeout time.Duration
	DialTimeout  time.Duration
	// Dial connects to Target; net.Dialer.DialContext when nil.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Now is the clock used to space out repeated log lines; time.Now when nil.
	Now func() time.Time

	once        sync.Once
	mu          sync.Mutex
	open        int
	identifying int
	lastLog     map[string]time.Time
}

func (d *Door) defaults() {
	d.once.Do(func() {
		if d.MaxOpen <= 0 {
			d.MaxOpen = DefaultMaxOpen
		}
		if d.Idle <= 0 {
			d.Idle = DefaultIdle
		}
		if d.RecheckEvery <= 0 {
			d.RecheckEvery = DefaultRecheck
		}
		if d.WhoIsTimeout <= 0 {
			d.WhoIsTimeout = DefaultWhoIsTimeout
		}
		if d.DialTimeout <= 0 {
			d.DialTimeout = DefaultDialTimeout
		}
		if d.Dial == nil {
			var dialer net.Dialer
			d.Dial = dialer.DialContext
		}
		if d.Now == nil {
			d.Now = time.Now
		}
		d.mu.Lock()
		d.lastLog = map[string]time.Time{}
		d.mu.Unlock()
	})
}

// Refusal says in plain words why c is not let through, or "" when it is: c must be a known device that is not
// tagged, has a user, belongs to this Tailscale network, and whose sign-in name is exactly one of Allowed.
func (d *Door) Refusal(c Caller) string {
	name := plain(c.Name)
	switch {
	case c.ID == "":
		return "a device that Tailscale could not name was turned away"
	case c.Tagged:
		return fmt.Sprintf("%s was turned away: it is a tagged device, not a person's own device", name)
	case c.Login == "":
		return fmt.Sprintf("%s was turned away: no Tailscale user is signed in on it", name)
	case c.Outside:
		return fmt.Sprintf("%s (signed in as %s) was turned away: it belongs to another Tailscale network", name, plain(c.Login))
	case !slices.Contains(d.Allowed, c.Login):
		return fmt.Sprintf("%s (signed in as %s) was turned away: that sign-in is not on the allowed list (DOOR_ALLOWED_LOGINS)", name, plain(c.Login))
	}
	return ""
}

// plain makes a name from the network safe to put on one log line.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	if s == "" {
		return "a device with no name"
	}
	return s
}

// Run listens on node's port and serves the door until ctx ends. If listening or accepting fails, it closes the
// listener, says so once, and tries again with a growing wait (1 second, doubling, at most a minute).
func (d *Door) Run(ctx context.Context, node Node, port int) {
	wait := time.Second
	said := false
	for ctx.Err() == nil {
		ln, err := node.ListenTCP(port)
		if err == nil {
			d.Logf("argus-door: open on port %d of %s, passing allowed devices to the SSH server at %s", port, node.Name(), d.Target)
			err = d.Serve(ctx, ln)
			ln.Close()
			if err == nil {
				return
			}
		}
		if !said {
			said = true
			d.Logf("argus-door: stopped listening (%v); trying again", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
}

// Serve accepts connections on ln until ctx ends (it then returns nil) or Accept fails (it returns the error).
// Open connections are closed and waited for before it returns.
func (d *Door) Serve(ctx context.Context, ln net.Listener) error {
	d.defaults()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	served, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			cancel()
			return err
		}
		d.mu.Lock()
		if d.identifying >= MaxIdentifying {
			d.mu.Unlock()
			d.say("waiting", "argus-door: too many connections were waiting to be checked at once; one was closed")
			conn.Close()
			continue
		}
		d.identifying++
		d.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.handle(served, conn)
		}()
	}
}

// Open reports how many connections are open now.
func (d *Door) Open() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open
}

// say logs a line at most once per LogEvery per key, so a flood of refused connections cannot flood the log.
func (d *Door) say(key, line string) {
	now := d.Now()
	d.mu.Lock()
	recent := func(k string) bool {
		last, seen := d.lastLog[k]
		return seen && now.Sub(last) < LogEvery
	}
	if !recent(key) && len(d.lastLog) >= MaxLogKeys {
		for k := range d.lastLog {
			if !recent(k) {
				delete(d.lastLog, k)
			}
		}
		if len(d.lastLog) >= MaxLogKeys {
			key = "the rest"
		}
	}
	if recent(key) {
		d.mu.Unlock()
		return
	}
	d.lastLog[key] = now
	d.mu.Unlock()
	d.Logf("%s", line)
}

func (d *Door) ask(ctx context.Context, remoteAddr string) (Caller, error) {
	ctx, cancel := context.WithTimeout(ctx, d.WhoIsTimeout)
	defer cancel()
	return d.WhoIs(ctx, remoteAddr)
}

func (d *Door) handle(ctx context.Context, conn net.Conn) {
	remote := conn.RemoteAddr().String()
	caller, err := d.ask(ctx, remote)
	d.mu.Lock()
	d.identifying--
	d.mu.Unlock()
	if ctx.Err() != nil {
		conn.Close()
		return
	}
	if err != nil {
		d.say("unidentified", "argus-door: a connection was closed because Tailscale could not say which device it came from")
		conn.Close()
		return
	}
	if why := d.Refusal(caller); why != "" {
		d.say("refused "+caller.ID, "argus-door: "+why)
		conn.Close()
		return
	}
	name := plain(caller.Name)
	d.mu.Lock()
	if d.open >= d.MaxOpen {
		d.mu.Unlock()
		d.say("full "+caller.ID, fmt.Sprintf("argus-door: %s was turned away: %d connections are already open, which is the most allowed", name, d.MaxOpen))
		conn.Close()
		return
	}
	d.open++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.open--
		d.mu.Unlock()
	}()

	dial, cancel := context.WithTimeout(ctx, d.DialTimeout)
	target, err := d.Dial(dial, "tcp", d.Target)
	cancel()
	if err != nil {
		d.say("down "+caller.ID, fmt.Sprintf("argus-door: the SSH server on this machine (%s) did not answer, so %s's connection was closed", d.Target, name))
		conn.Close()
		return
	}
	opened := time.Now()
	d.Logf("argus-door: opened for %s (signed in as %s)", name, plain(caller.Login))
	var closeOnce sync.Once
	reason := ""
	closeBoth := func(why string) {
		closeOnce.Do(func() {
			reason = why
			conn.Close()
			target.Close()
		})
	}
	check := func() {
		now, err := d.ask(ctx, remote)
		if ctx.Err() != nil {
			return
		}
		if err != nil || now.ID != caller.ID || d.Refusal(now) != "" {
			closeBoth(", because Tailscale no longer confirms it is an allowed device")
		}
	}

	idle := &idleTimer{conns: []net.Conn{conn, target}, idle: d.Idle}
	idle.touch()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(idleWriter{dst, idle}, idleReader{src, idle})
		cw, canHalfClose := dst.(interface{ CloseWrite() error })
		switch {
		case err == nil && canHalfClose:
			_ = cw.CloseWrite()
		case errors.Is(err, os.ErrDeadlineExceeded):
			closeBoth(fmt.Sprintf(", because nothing passed for %s", d.Idle))
		default:
			closeBoth("")
		}
		done <- struct{}{}
	}
	go pipe(target, conn)
	go pipe(conn, target)
	stop := context.AfterFunc(ctx, func() { closeBoth("") })
	tick := time.NewTicker(d.RecheckEvery)
	finished := 0
	for finished < 2 {
		select {
		case <-done:
			finished++
		case <-tick.C:
			check()
		}
	}
	tick.Stop()
	stop()
	closeBoth("")
	d.Logf("argus-door: closed for %s after %s%s", name, time.Since(opened).Round(time.Second), reason)
}

// idleTimer closes both sides when nothing has passed in either direction for idle.
type idleTimer struct {
	conns []net.Conn
	idle  time.Duration
}

func (t *idleTimer) touch() {
	at := time.Now().Add(t.idle)
	for _, c := range t.conns {
		_ = c.SetDeadline(at)
	}
}

type idleReader struct {
	c net.Conn
	t *idleTimer
}

func (r idleReader) Read(p []byte) (int, error) {
	n, err := r.c.Read(p)
	if n > 0 {
		r.t.touch()
	}
	return n, err
}

type idleWriter struct {
	c net.Conn
	t *idleTimer
}

func (w idleWriter) Write(p []byte) (int, error) {
	n, err := w.c.Write(p)
	if n > 0 {
		w.t.touch()
	}
	return n, err
}
