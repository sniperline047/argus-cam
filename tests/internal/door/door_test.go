package door_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/door"
)

var (
	owner      = door.Caller{ID: "n-owner", Name: "owner-laptop", Login: "owner@example.com"}
	ownerPhone = door.Caller{ID: "n-owner-phone", Name: "owner-phone", Login: "owner@example.com"}
	guest      = door.Caller{ID: "n-guest", Name: "guest-tablet", Login: "guest@example.com"}
	tagged     = door.Caller{ID: "n-server", Name: "server", Login: "owner@example.com", Tagged: true}
	noUser     = door.Caller{ID: "n-nobody", Name: "nobody"}
	outside    = door.Caller{ID: "n-outside", Name: "outside-laptop", Login: "owner@example.com", Outside: true}
	// broken makes the fake "who is calling" fail as if Tailscale itself did not answer.
	broken = door.Caller{ID: "whois-error"}
)

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(f string, a ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
	l.mu.Unlock()
}

func (l *logs) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, x := range l.lines {
		if strings.Contains(x, part) {
			n++
		}
	}
	return n
}

func (l *logs) has(part string) bool { return l.count(part) > 0 }

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// callers is the fake "who is calling": a table from a connection's own address to the device behind it. The
// table is locked while a test dials, so the door can never ask about a connection before the test has named it.
type callers struct {
	mu  sync.Mutex
	who map[string]door.Caller
}

func (c *callers) whoIs(_ context.Context, addr string) (door.Caller, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	caller, known := c.who[addr]
	switch {
	case !known:
		return door.Caller{}, errors.New("peer not found")
	case caller.ID == broken.ID:
		return door.Caller{}, errors.New("Tailscale did not answer")
	}
	return caller, nil
}

// dial connects to addr as caller; with nil the device stays unknown to Tailscale.
func (c *callers) dial(t *testing.T, addr string, caller *door.Caller) net.Conn {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if caller != nil {
		if c.who == nil {
			c.who = map[string]door.Caller{}
		}
		c.who[conn.LocalAddr().String()] = *caller
	}
	return conn
}

func (c *callers) set(conn net.Conn, caller *door.Caller) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if caller == nil {
		delete(c.who, conn.LocalAddr().String())
		return
	}
	c.who[conn.LocalAddr().String()] = *caller
}

// target stands in for the SSH server on this machine.
type target struct {
	ln       net.Listener
	mu       sync.Mutex
	accepted int
	live     int
	got      []byte
	mode     string
}

func newTarget(t *testing.T, mode string) *target {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tg := &target{ln: ln, mode: mode}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			tg.mu.Lock()
			tg.accepted++
			tg.live++
			tg.mu.Unlock()
			go tg.serve(c)
		}
	}()
	return tg
}

func (tg *target) serve(c net.Conn) {
	defer func() {
		c.Close()
		tg.mu.Lock()
		tg.live--
		tg.mu.Unlock()
	}()
	switch tg.mode {
	case "echo":
		_, _ = io.Copy(c, c)
	case "count":
		data, _ := io.ReadAll(c)
		fmt.Fprintf(c, "got %d\n", len(data))
	case "sink":
		buf := make([]byte, 1024)
		for {
			n, err := c.Read(buf)
			tg.mu.Lock()
			tg.got = append(tg.got, buf[:n]...)
			tg.mu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

func (tg *target) addr() string { return tg.ln.Addr().String() }

func (tg *target) stats() (accepted, live, got int) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	return tg.accepted, tg.live, len(tg.got)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type rig struct {
	t      *testing.T
	addr   string
	d      *door.Door
	log    *logs
	who    *callers
	clock  *clock
	stop   context.CancelFunc
	served chan error
}

// newRig serves a door on a local listener that plays the helper's Tailscale name.
func newRig(t *testing.T, targetAddr string, tune func(*door.Door)) *rig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := &rig{t: t, addr: ln.Addr().String(), log: &logs{}, who: &callers{}, clock: &clock{now: time.Unix(1_700_000_000, 0)},
		served: make(chan error, 1)}
	g.d = &door.Door{Target: targetAddr, Allowed: []string{"owner@example.com"}, WhoIs: g.who.whoIs, Logf: g.log.logf, Now: g.clock.Now}
	if tune != nil {
		tune(g.d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.stop = cancel
	go func() { g.served <- g.d.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-g.served:
			g.served <- err
		case <-time.After(15 * time.Second):
			t.Error("Serve did not return after the test")
		}
	})
	return g
}

func (g *rig) dial(caller *door.Caller) net.Conn { return g.who.dial(g.t, g.addr, caller) }

func (g *rig) waitOpen(n int) {
	g.t.Helper()
	waitFor(g.t, fmt.Sprintf("%d open connections", n), func() bool { return g.d.Open() == n })
}

func roundTrip(c net.Conn, line string) (string, error) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	defer c.SetDeadline(time.Time{})
	if _, err := fmt.Fprintln(c, line); err != nil {
		return "", err
	}
	return bufio.NewReader(c).ReadString('\n')
}

// closed reports whether the other side closes c; it gives up after ten seconds.
func closed(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err := c.Read(make([]byte, 1))
	var timeout net.Error
	return err != nil && !(errors.As(err, &timeout) && timeout.Timeout())
}

func TestAllowedLoginPassesBytesBothWays(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newRig(t, tg.addr(), nil)
	c := g.dial(&owner)
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte(i*7 + i>>8)
	}
	go func() { _, _ = c.Write(payload) }()
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	back := make([]byte, len(payload))
	if _, err := io.ReadFull(c, back); err != nil {
		t.Fatalf("reading what came back: %v", err)
	}
	if !bytes.Equal(back, payload) {
		t.Error("the bytes that came back differ from those sent")
	}
	c.Close()
	waitFor(t, "the closing log line", func() bool { return g.log.has("closed for owner-laptop after") })
	if !g.log.has("opened for owner-laptop (signed in as owner@example.com)") {
		t.Errorf("opening was not logged: %s", g.log.all())
	}
	g.waitOpen(0)
}

func TestEveryoneElseIsRefusedBeforeTheTargetIsTouched(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newRig(t, tg.addr(), nil)
	for _, tc := range []struct {
		name   string
		caller *door.Caller
		logged string
	}{
		{"wrong login", &guest, "guest-tablet (signed in as guest@example.com) was turned away: that sign-in is not on the allowed list"},
		{"tagged device", &tagged, "server was turned away: it is a tagged device"},
		{"device with no user", &noUser, "nobody was turned away: no Tailscale user is signed in on it"},
		{"device of another network", &outside, "outside-laptop (signed in as owner@example.com) was turned away: it belongs to another Tailscale network"},
		{"unknown device", nil, "Tailscale could not say which device it came from"},
		{"WhoIs error", &broken, "Tailscale could not say which device it came from"},
	} {
		c := g.dial(tc.caller)
		_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.0 hello\n"))
		if !closed(c) {
			t.Errorf("%s: the connection was not closed", tc.name)
		}
		if !g.log.has(tc.logged) {
			t.Errorf("%s: log lacks %q:\n%s", tc.name, tc.logged, g.log.all())
		}
	}
	if accepted, _, got := tg.stats(); accepted != 0 || got != 0 {
		t.Errorf("the target saw %d connections and %d bytes from callers that must be refused", accepted, got)
	}
	if g.d.Open() != 0 {
		t.Errorf("%d connections counted as open", g.d.Open())
	}
}

func TestRefusalMatchesTheSignInExactly(t *testing.T) {
	d := &door.Door{Allowed: []string{"owner@example.com", "partner@example.com"}}
	for _, login := range []string{"owner@example.com", "partner@example.com"} {
		if why := d.Refusal(door.Caller{ID: "n1", Name: "laptop", Login: login}); why != "" {
			t.Errorf("%s was refused: %s", login, why)
		}
	}
	for _, login := range []string{"Owner@example.com", "owner@example.com ", "owner@example.com.evil.test", "xowner@example.com",
		"owner@example.co", "owner", "*", "tagged-devices", ""} {
		if why := d.Refusal(door.Caller{ID: "n1", Name: "laptop", Login: login}); why == "" {
			t.Errorf("%q was let through", login)
		}
	}
	if why := d.Refusal(door.Caller{Name: "laptop", Login: "owner@example.com"}); !strings.Contains(why, "could not name") {
		t.Errorf("a caller with no device ID: %q", why)
	}
	nobody := &door.Door{}
	if why := nobody.Refusal(owner); why == "" {
		t.Error("a door with an empty allowed list let someone through")
	}
	why := d.Refusal(door.Caller{ID: "n2", Name: "bad\nargus-door: opened for owner\x1b[0m" + strings.Repeat("x", 200), Login: "a\tb@example.com"})
	if strings.ContainsAny(why, "\n\t\x1b") {
		t.Errorf("control characters from a device name reached the log line: %q", why)
	}
	if len(why) > 300 {
		t.Errorf("a very long device name was not cut: %d characters", len(why))
	}
	if why := d.Refusal(door.Caller{ID: "n3", Name: "\n", Login: "guest@example.com"}); !strings.Contains(why, "a device with no name") {
		t.Errorf("a device with an empty name: %q", why)
	}
}

func TestAtMostTwoAtATime(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newRig(t, tg.addr(), nil)
	a := g.dial(&owner)
	b := g.dial(&ownerPhone)
	for _, c := range []net.Conn{a, b} {
		if got, err := roundTrip(c, "x"); err != nil || got != "x\n" {
			t.Fatalf("one of the first two: %q %v", got, err)
		}
	}
	third := g.dial(&owner)
	if !closed(third) {
		t.Error("a third connection was let in")
	}
	if !g.log.has("owner-laptop was turned away: 2 connections are already open") {
		t.Errorf("turning the third away was not logged:\n%s", g.log.all())
	}
	if accepted, _, _ := tg.stats(); accepted != 2 {
		t.Errorf("the target saw %d connections, want 2", accepted)
	}
	a.Close()
	g.waitOpen(1)
	again := g.dial(&owner)
	if got, err := roundTrip(again, "y"); err != nil || got != "y\n" {
		t.Errorf("after one closed, a new connection: %q %v", got, err)
	}
	if got, err := roundTrip(b, "still"); err != nil || got != "still\n" {
		t.Errorf("the second connection after all that: %q %v", got, err)
	}
}

func TestIdleConnectionIsClosed(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newRig(t, tg.addr(), func(d *door.Door) { d.Idle = 300 * time.Millisecond })
	c := g.dial(&owner)
	if _, err := roundTrip(c, "x"); err != nil {
		t.Fatal(err)
	}
	if !closed(c) {
		t.Error("an idle connection stayed open")
	}
	waitFor(t, "the idle log line", func() bool { return g.log.has("because nothing passed for 300ms") })
	g.waitOpen(0)
	waitFor(t, "the target's side to close", func() bool { _, live, _ := tg.stats(); return live == 0 })
}

func TestBusyConnectionOutlivesTheIdleLimit(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newRig(t, tg.addr(), func(d *door.Door) { d.Idle = 800 * time.Millisecond })
	c := g.dial(&owner)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got, err := roundTrip(c, "k"); err != nil || got != "k\n" {
			t.Fatalf("a connection in use was closed %s before the end: %q %v", time.Until(end).Round(time.Millisecond), got, err)
		}
	}
	if g.d.Open() != 1 {
		t.Errorf("%d connections open, want 1", g.d.Open())
	}
}

func TestHalfClosedConnection(t *testing.T) {
	tg := newTarget(t, "count")
	g := newRig(t, tg.addr(), nil)
	c := g.dial(&owner).(*net.TCPConn)
	_, _ = c.Write([]byte("hello"))
	_ = c.CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || reply != "got 5\n" {
		t.Errorf("reply after a half-close: %q, %v", reply, err)
	}
	g.waitOpen(0)
}

func TestTargetDown(t *testing.T) {
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := gone.Addr().String()
	gone.Close()
	g := newRig(t, addr, nil)
	for range 3 {
		if !closed(g.dial(&owner)) {
			t.Error("with the SSH server down the connection stayed open")
		}
	}
	if n := g.log.count("the SSH server on this machine (" + addr + ") did not answer, so owner-laptop's connection was closed"); n != 1 {
		t.Errorf("the SSH server being down was logged %d times for three tries in a minute, want once:\n%s", n, g.log.all())
	}
	g.waitOpen(0)
}

func TestTargetThatNeverAnswersIsGivenUpOn(t *testing.T) {
	gaveUp := make(chan error, 1)
	g := newRig(t, "127.0.0.1:1", func(d *door.Door) {
		d.DialTimeout = 100 * time.Millisecond
		d.Dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			gaveUp <- ctx.Err()
			return nil, ctx.Err()
		}
	})
	if !closed(g.dial(&owner)) {
		t.Error("the connection stayed open while the target never answered")
	}
	if err := <-gaveUp; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the dial ended with %v, want the dial timeout", err)
	}
	if !g.log.has("did not answer") {
		t.Errorf("giving up was not logged:\n%s", g.log.all())
	}
	g.waitOpen(0)
}

func TestRepeatedRefusalsDoNotFloodTheLog(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newRig(t, tg.addr(), nil)
	knock := func(caller *door.Caller, times int) {
		t.Helper()
		for range times {
			if !closed(g.dial(caller)) {
				t.Fatal("a refused connection was not closed")
			}
		}
	}
	knock(&guest, 10)
	if n := g.log.count("guest-tablet"); n != 1 {
		t.Errorf("ten refusals of one device within a minute were logged %d times, want once", n)
	}
	knock(&tagged, 3)
	if n := g.log.count("server was turned away"); n != 1 {
		t.Errorf("another device's refusals were logged %d times, want once", n)
	}
	knock(nil, 5)
	if n := g.log.count("could not say which device"); n != 1 {
		t.Errorf("unknown devices were logged %d times, want once", n)
	}
	g.clock.add(59 * time.Second)
	knock(&guest, 2)
	if n := g.log.count("guest-tablet"); n != 1 {
		t.Errorf("after 59 seconds the same device was logged again (%d lines)", n)
	}
	g.clock.add(2 * time.Second)
	knock(&guest, 4)
	if n := g.log.count("guest-tablet"); n != 2 {
		t.Errorf("after a minute the device's refusals were logged %d times in all, want 2", n)
	}
	if accepted, _, _ := tg.stats(); accepted != 0 {
		t.Errorf("the target saw %d connections", accepted)
	}
}

func TestManyRefusedDevicesShareOneLogLine(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newRig(t, tg.addr(), nil)
	knock := func(from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			stranger := door.Caller{ID: fmt.Sprintf("n-stranger-%d", i), Name: fmt.Sprintf("stranger-%d", i), Login: "stranger@example.com"}
			if !closed(g.dial(&stranger)) {
				t.Fatal("a refused connection was not closed")
			}
		}
	}
	knock(0, door.MaxLogKeys+20)
	if n := g.log.count("was turned away"); n != door.MaxLogKeys+1 {
		t.Errorf("%d different refused devices produced %d log lines, want %d", door.MaxLogKeys+20, n, door.MaxLogKeys+1)
	}
	g.clock.add(61 * time.Second)
	knock(1000, 1002)
	if n := g.log.count("was turned away"); n != door.MaxLogKeys+3 {
		t.Errorf("a minute later two new devices brought the log to %d lines, want %d", n, door.MaxLogKeys+3)
	}
}

func TestShutdownWithAConnectionOpen(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newRig(t, tg.addr(), nil)
	conns := []net.Conn{g.dial(&owner), g.dial(&ownerPhone)}
	for _, c := range conns {
		if got, err := roundTrip(c, "x"); err != nil || got != "x\n" {
			t.Fatalf("before shutdown: %q %v", got, err)
		}
	}
	g.stop()
	select {
	case err := <-g.served:
		g.served <- err
		if err != nil {
			t.Errorf("Serve after shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after shutdown with connections open")
	}
	for i, c := range conns {
		if !closed(c) {
			t.Errorf("connection %d survived shutdown", i)
		}
	}
	if c, err := net.DialTimeout("tcp", g.addr, time.Second); err == nil {
		c.Close()
		t.Error("the listener still accepts after shutdown")
	}
	if g.d.Open() != 0 {
		t.Errorf("%d connections still counted as open", g.d.Open())
	}
	waitFor(t, "the target's side to close", func() bool { _, live, _ := tg.stats(); return live == 0 })
	if n := g.log.count("closed for owner-"); n != 2 {
		t.Errorf("%d closing lines, want 2:\n%s", n, g.log.all())
	}
}

func TestOpenConnectionIsClosedWhenTailscaleNoLongerConfirmsTheCaller(t *testing.T) {
	for name, now := range map[string]*door.Caller{"another device": &guest, "now tagged": &tagged, "unknown": nil, "WhoIs error": &broken} {
		t.Run(name, func(t *testing.T) {
			tg := newTarget(t, "echo")
			g := newRig(t, tg.addr(), func(d *door.Door) { d.RecheckEvery = 20 * time.Millisecond })
			c := g.dial(&owner)
			if got, err := roundTrip(c, "before"); err != nil || got != "before\n" {
				t.Fatalf("before the change: %q %v", got, err)
			}
			g.who.set(c, now)
			if !closed(c) {
				t.Error("the connection stayed open")
			}
			waitFor(t, "the log line", func() bool { return g.log.has("because Tailscale no longer confirms it is an allowed device") })
			g.waitOpen(0)
		})
	}
}

func TestRecheckLeavesAnAllowedCallerAlone(t *testing.T) {
	tg := newTarget(t, "echo")
	var asked atomic.Int32
	g := newRig(t, tg.addr(), func(d *door.Door) {
		d.RecheckEvery = 10 * time.Millisecond
		inner := d.WhoIs
		d.WhoIs = func(ctx context.Context, addr string) (door.Caller, error) {
			asked.Add(1)
			return inner(ctx, addr)
		}
	})
	c := g.dial(&owner)
	waitFor(t, "five rechecks", func() bool { return asked.Load() >= 6 })
	if got, err := roundTrip(c, "still here"); err != nil || got != "still here\n" {
		t.Errorf("after rechecks: %q %v", got, err)
	}
}

func TestOnlyEightWaitToBeIdentified(t *testing.T) {
	tg := newTarget(t, "sink")
	release := make(chan struct{})
	var waiting, most atomic.Int32
	g := newRig(t, tg.addr(), func(d *door.Door) {
		d.WhoIs = func(ctx context.Context, _ string) (door.Caller, error) {
			n := waiting.Add(1)
			for {
				seen := most.Load()
				if n <= seen || most.CompareAndSwap(seen, n) {
					break
				}
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			waiting.Add(-1)
			return door.Caller{}, errors.New("unknown")
		}
	})
	var conns []net.Conn
	for range 20 {
		conns = append(conns, g.dial(nil))
	}
	waitFor(t, "eight to be waiting and the rest logged", func() bool {
		return waiting.Load() == door.MaxIdentifying && g.log.has("too many connections were waiting")
	})
	close(release)
	for i, c := range conns {
		if !closed(c) {
			t.Errorf("connection %d was not closed", i)
		}
	}
	if n := most.Load(); n != door.MaxIdentifying {
		t.Errorf("%d connections were being identified at once, want %d", n, door.MaxIdentifying)
	}
	if n := g.log.count("too many connections were waiting"); n != 1 {
		t.Errorf("turning connections away was logged %d times, want once a minute", n)
	}
}

func TestSlowIdentificationIsGivenUpOn(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newRig(t, tg.addr(), func(d *door.Door) {
		d.WhoIsTimeout = 100 * time.Millisecond
		d.WhoIs = func(ctx context.Context, _ string) (door.Caller, error) {
			<-ctx.Done()
			return door.Caller{}, ctx.Err()
		}
	})
	if !closed(g.dial(&owner)) {
		t.Error("a connection Tailscale never named stayed open")
	}
	if accepted, _, _ := tg.stats(); accepted != 0 {
		t.Errorf("the target saw %d connections", accepted)
	}
}

// fakeNode plays the helper's Tailscale device.
type fakeNode struct {
	mu      sync.Mutex
	lns     []net.Listener
	listens int
	who     *callers
	closing chan struct{}
	hang    chan struct{}
}

func (n *fakeNode) ListenTCP(int) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.listens++
	if len(n.lns) == 0 {
		return nil, errors.New("the network is not ready")
	}
	ln := n.lns[0]
	if len(n.lns) > 1 {
		n.lns = n.lns[1:]
	}
	return ln, nil
}

func (n *fakeNode) WhoIs(ctx context.Context, addr string) (door.Caller, error) {
	return n.who.whoIs(ctx, addr)
}

func (n *fakeNode) Name() string { return "spare-door.example.ts.net" }

func (n *fakeNode) Close() error {
	if n.closing != nil {
		close(n.closing)
	}
	if n.hang != nil {
		<-n.hang
	}
	return nil
}

// failOnce is a listener whose first Accept fails, as a broken network device might.
type failOnce struct {
	net.Listener
	failed atomic.Bool
}

func (f *failOnce) Accept() (net.Conn, error) {
	if !f.failed.Swap(true) {
		return nil, errors.New("the network went away")
	}
	return f.Listener.Accept()
}

func TestRunListensAgainAfterAnAcceptError(t *testing.T) {
	first, _ := net.Listen("tcp", "127.0.0.1:0")
	second, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { first.Close(); second.Close() })
	node := &fakeNode{lns: []net.Listener{&failOnce{Listener: first}, second}, who: &callers{}}
	tg := newTarget(t, "echo")
	log := &logs{}
	d := &door.Door{Target: tg.addr(), Allowed: []string{"owner@example.com"}, WhoIs: node.WhoIs, Logf: log.logf}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx, node, 2222); close(done) }()
	waitFor(t, "the second listen", func() bool { node.mu.Lock(); defer node.mu.Unlock(); return node.listens >= 2 })
	c := node.who.dial(t, second.Addr().String(), &owner)
	if got, err := roundTrip(c, "still here"); err != nil || got != "still here\n" {
		t.Errorf("after the accept error: %q %v", got, err)
	}
	for _, want := range []string{"open on port 2222 of spare-door.example.ts.net", "stopped listening (the network went away); trying again"} {
		if !log.has(want) {
			t.Errorf("log lacks %q:\n%s", want, log.all())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after stop")
	}
}

func TestRunStopsWhileItCannotListen(t *testing.T) {
	node := &fakeNode{who: &callers{}}
	log := &logs{}
	d := &door.Door{Target: "127.0.0.1:1", Logf: log.logf}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx, node, 2222); close(done) }()
	waitFor(t, "the failure to be logged", func() bool { return log.has("stopped listening (the network is not ready); trying again") })
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after stop")
	}
}
