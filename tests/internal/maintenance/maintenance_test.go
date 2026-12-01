package maintenance_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/maintenance"
)

// echoServer stands in for the local SSH server: it answers every line with "echo: <line>".
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					fmt.Fprintf(c, "echo: %s\n", sc.Text())
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// fakeNode plays the Tailscale node: a local listener, and a table from a connection's local port to a device.
type fakeNode struct {
	ln      net.Listener
	mu      sync.Mutex
	devices map[string]string
}

func (n *fakeNode) ListenTCP(int) (net.Listener, error) { return n.ln, nil }

func (n *fakeNode) IdentifyAddr(_ context.Context, addr string) (string, string, string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if id, ok := n.devices[addr]; ok {
		return id, id + "-name", "owner@example.com", nil
	}
	return "", "", "", errors.New("unknown")
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(f string, a ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
	l.mu.Unlock()
}

func (l *logs) has(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.lines {
		if strings.Contains(x, part) {
			return true
		}
	}
	return false
}

type rig struct {
	t     *testing.T
	node  *fakeNode
	door  *maintenance.Door
	log   *logs
	store *access.Store
	addr  string
	stop  context.CancelFunc
	done  chan error
}

func newRig(t *testing.T, idle time.Duration) *rig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]access.Role{"laptop": access.Admin, "tv": access.Viewer, "phone": access.Admin} {
		if _, _, err := store.Seen(id, id+"-name", ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SetRole(id, role); err != nil {
			t.Fatal(err)
		}
	}
	g := &rig{t: t, node: &fakeNode{ln: ln, devices: map[string]string{}}, log: &logs{}, store: store, addr: ln.Addr().String(), done: make(chan error, 1)}
	g.door = &maintenance.Door{Target: echoServer(t), Identify: g.node.IdentifyAddr, Lookup: store.Lookup, Logf: g.log.logf, Idle: idle}
	ctx, cancel := context.WithCancel(context.Background())
	g.stop = cancel
	go func() { g.done <- g.door.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-g.done
	})
	return g
}

// connect dials the door as device (empty for an unknown device).
func (g *rig) connect(device string) net.Conn {
	g.t.Helper()
	d := net.Dialer{}
	g.node.mu.Lock()
	defer g.node.mu.Unlock()
	c, err := d.Dial("tcp", g.addr)
	if err != nil {
		g.t.Fatal(err)
	}
	if device != "" {
		g.node.devices[c.LocalAddr().String()] = device
	}
	return c
}

func roundTrip(c net.Conn, line string) (string, error) {
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintln(c, line); err != nil {
		return "", err
	}
	return bufio.NewReader(c).ReadString('\n')
}

func closedSoon(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := c.Read(make([]byte, 1))
	return errors.Is(err, io.EOF) || err != nil && !strings.Contains(err.Error(), "timeout")
}

func TestAdminIsForwardedOthersAreClosed(t *testing.T) {
	g := newRig(t, time.Minute)
	admin := g.connect("laptop")
	if got, err := roundTrip(admin, "hello"); err != nil || got != "echo: hello\n" {
		t.Fatalf("admin through the door: %q, %v", got, err)
	}
	viewer := g.connect("tv")
	if !closedSoon(viewer) {
		t.Error("a viewer's connection was not closed")
	}
	stranger := g.connect("")
	if !closedSoon(stranger) {
		t.Error("an unidentified connection was not closed")
	}
	admin.Close()
	waitFor(t, func() bool { return g.log.has("closed for laptop-name") })
	for _, want := range []string{"opened for laptop-name", "tv-name is not an admin device", "could not be identified"} {
		if !g.log.has(want) {
			t.Errorf("log lacks %q: %v", want, g.log.lines)
		}
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAtMostTwoAtATime(t *testing.T) {
	g := newRig(t, time.Minute)
	a := g.connect("laptop")
	b := g.connect("phone")
	for _, c := range []net.Conn{a, b} {
		time.Sleep(30 * time.Millisecond)
		if _, err := roundTrip(c, "x"); err != nil {
			t.Fatal(err)
		}
	}
	third := g.connect("laptop")
	if !closedSoon(third) {
		t.Error("a third connection was let in")
	}
	if !g.log.has("turned away") {
		t.Error("turning a connection away was not logged")
	}
	a.Close()
	waitFor(t, func() bool { return g.door.Open() == 1 })
	again := g.connect("laptop")
	if got, err := roundTrip(again, "y"); err != nil || got != "echo: y\n" {
		t.Errorf("after one closed, a new connection: %q %v", got, err)
	}
}

func TestIdleConnectionsAreClosed(t *testing.T) {
	g := newRig(t, 300*time.Millisecond)
	c := g.connect("laptop")
	if _, err := roundTrip(c, "x"); err != nil {
		t.Fatal(err)
	}
	if !closedSoon(c) {
		t.Error("an idle connection stayed open")
	}
	waitFor(t, func() bool { return g.door.Open() == 0 })
}

func TestStopEndsServeAndOpenUsesTheNode(t *testing.T) {
	g := newRig(t, time.Minute)
	c := g.connect("laptop")
	g.stop()
	select {
	case <-g.done:
		g.done <- nil
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after stop")
	}
	if !closedSoon(c) {
		t.Error("an open connection survived the stop")
	}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	node := &fakeNode{ln: ln, devices: map[string]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	log := &logs{}
	done := make(chan error, 1)
	d := &maintenance.Door{Target: echoServer(t), Identify: node.IdentifyAddr, Lookup: g.store.Lookup, Logf: log.logf}
	go func() { d.Run(ctx, node, 2222); done <- nil }()
	waitFor(t, func() bool { return log.has("maintenance door open on port 2222") })
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Open after stop: %v", err)
	}
}

type target struct {
	ln       net.Listener
	mu       sync.Mutex
	accepted int
	live     int
	maxLive  int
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
			tg.maxLive = max(tg.maxLive, tg.live)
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
		tg.mu.Lock()
		tg.got = append(tg.got, data...)
		tg.mu.Unlock()
		fmt.Fprintf(c, "got %d\n", len(data))
	case "talk":
		for {
			if _, err := c.Write([]byte("tick\n")); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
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

func (tg *target) stats() (accepted, maxLive int, got []byte) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	return tg.accepted, tg.maxLive, append([]byte(nil), tg.got...)
}

type door struct {
	t      *testing.T
	addr   string
	store  *access.Store
	log    *logs
	d      *maintenance.Door
	mu     sync.Mutex
	who    map[string]string
	ident  func(ctx context.Context, device string) error
	stop   context.CancelFunc
	served chan error
}

func newDoor(t *testing.T, targetAddr string, idle time.Duration) *door {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]access.Role{"laptop": access.Admin, "phone": access.Admin, "tv": access.Viewer, "kid": access.Blocked} {
		if _, _, err := store.Seen(id, id+"-name", ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SetRole(id, role); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.Seen("visitor", "visitor-name", ""); err != nil {
		t.Fatal(err)
	}
	g := &door{t: t, addr: ln.Addr().String(), store: store, log: &logs{}, who: map[string]string{}, served: make(chan error, 1)}
	identify := func(ctx context.Context, addr string) (string, string, string, error) {
		deadline := time.Now().Add(time.Second)
		for {
			g.mu.Lock()
			dev, ok := g.who[addr]
			hook := g.ident
			g.mu.Unlock()
			if ok {
				if hook != nil {
					if err := hook(ctx, dev); err != nil {
						return "", "", "", err
					}
				}
				if dev == "" {
					return "", "", "", errors.New("not a known device")
				}
				return dev, dev + "-name", "", nil
			}
			if time.Now().After(deadline) {
				return "", "", "", errors.New("never registered")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	g.d = &maintenance.Door{Target: targetAddr, Identify: identify, Lookup: store.Lookup, Logf: g.log.logf, Idle: idle,
		IdentifyTimeout: 500 * time.Millisecond, RecheckEvery: 200 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	g.stop = cancel
	go func() { g.served <- g.d.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-g.served:
		case <-time.After(15 * time.Second):
			t.Error("Serve did not return after the test")
		}
	})
	return g
}

func (g *door) dial(device string) net.Conn {
	g.t.Helper()
	c, err := net.Dial("tcp", g.addr)
	if err != nil {
		g.t.Fatal(err)
	}
	g.mu.Lock()
	g.who[c.LocalAddr().String()] = device
	g.mu.Unlock()
	return c
}

func (g *door) waitOpen(n int) {
	g.t.Helper()
	waitFor(g.t, func() bool { return g.d.Open() == n })
}

func TestAdminIsForwardedByteForByte(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	c := g.dial("laptop")
	defer c.Close()
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte(i*7 + i>>8)
	}
	go func() { _, _ = c.Write(payload) }()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	back := make([]byte, len(payload))
	if _, err := io.ReadFull(c, back); err != nil {
		t.Fatalf("reading the echo: %v", err)
	}
	if !bytes.Equal(back, payload) {
		t.Error("the bytes that came back differ from those sent")
	}
}

func TestOnlyAdminsReachTheTarget(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	for _, who := range []string{"tv", "kid", "visitor", "stranger-device", ""} {
		c := g.dial(who)
		_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.0 secret-handshake\n"))
		if !closedSoon(c) {
			t.Errorf("%q: the connection was not closed", who)
		}
		c.Close()
	}
	time.Sleep(100 * time.Millisecond)
	if accepted, _, got := tg.stats(); accepted != 0 || len(got) != 0 {
		t.Errorf("the target saw %d connections and %d bytes from devices that are not admins", accepted, len(got))
	}
	if _, known := g.store.Lookup("stranger-device"); known {
		t.Error("an unknown device knocking on the door was added to the device list; the door must never add devices")
	}
}

func TestIdentificationErrorsAndHangs(t *testing.T) {
	tg := newTarget(t, "sink")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	g.mu.Lock()
	g.ident = func(ctx context.Context, device string) error {
		switch device {
		case "laptop":
			return errors.New("lookup failed")
		case "phone":
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	g.mu.Unlock()
	failing := g.dial("laptop")
	if !closedSoon(failing) {
		t.Error("a failed identification left the connection open")
	}
	start := time.Now()
	hanging := g.dial("phone")
	_ = hanging.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := hanging.Read(make([]byte, 1))
	if err == nil {
		t.Error("a hanging identification let data through")
	}
	if took := time.Since(start); took < 400*time.Millisecond || took > 3*time.Second {
		t.Errorf("a hanging identification was given up after %s, want about the 500 ms identify timeout", took.Round(10*time.Millisecond))
	}
	if accepted, _, _ := tg.stats(); accepted != 0 {
		t.Errorf("the target saw %d connections", accepted)
	}
	if g.d.Open() != 0 {
		t.Errorf("%d connections counted as open", g.d.Open())
	}
}

func TestTheLimitHoldsUnderConcurrentOpenAndClose(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	var wg sync.WaitGroup
	var seenMu sync.Mutex
	maxOpen := 0
	stopWatch := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopWatch:
				return
			default:
			}
			n := g.d.Open()
			seenMu.Lock()
			maxOpen = max(maxOpen, n)
			seenMu.Unlock()
		}
	}()
	served := 0
	var servedMu sync.Mutex
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				c := g.dial([]string{"laptop", "phone"}[i%2])
				if got, err := roundTrip(c, "hi"); err == nil && got == "hi\n" {
					servedMu.Lock()
					served++
					servedMu.Unlock()
				}
				c.Close()
			}
		}()
	}
	wg.Wait()
	close(stopWatch)
	if _, maxLive, _ := tg.stats(); maxLive > 2 {
		t.Errorf("the target had %d connections at once", maxLive)
	}
	seenMu.Lock()
	defer seenMu.Unlock()
	if maxOpen > 2 {
		t.Errorf("Open reported %d", maxOpen)
	}
	if served == 0 {
		t.Error("no connection got through at all")
	}
	g.waitOpen(0)
}

func TestIdleTimeoutCountsBothDirections(t *testing.T) {
	quiet := newTarget(t, "sink")
	g := newDoor(t, quiet.ln.Addr().String(), 300*time.Millisecond)
	c := g.dial("laptop")
	end := time.Now().Add(time.Second)
	for time.Now().Before(end) {
		if _, err := c.Write([]byte("k")); err != nil {
			t.Fatalf("a connection with the client typing was closed after %s", time.Until(end))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !closedSoon(c) {
		t.Error("the connection stayed open once the client stopped")
	}

	talker := newTarget(t, "talk")
	g2 := newDoor(t, talker.ln.Addr().String(), 300*time.Millisecond)
	c2 := g2.dial("laptop")
	_ = c2.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	r := bufio.NewReader(c2)
	lines := 0
	for {
		if _, err := r.ReadString('\n'); err != nil {
			break
		}
		lines++
	}
	if lines < 20 {
		t.Errorf("a connection with the server talking got only %d lines before closing", lines)
	}
	c2.Close()
}

func TestHalfClosedConnection(t *testing.T) {
	tg := newTarget(t, "count")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	c := g.dial("laptop").(*net.TCPConn)
	_, _ = c.Write([]byte("hello"))
	_ = c.CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	reply, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || reply != "got 5\n" {
		t.Errorf("reply after a half-close: %q, %v", reply, err)
	}
}

func TestTargetDown(t *testing.T) {
	gone, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := gone.Addr().String()
	gone.Close()
	g := newDoor(t, addr, time.Minute)
	c := g.dial("laptop")
	if !closedSoon(c) {
		t.Error("with the SSH server down the connection stayed open")
	}
	waitFor(t, func() bool { return g.log.has("did not answer") })
	g.waitOpen(0)
}

func TestShutdownLeavesNothingBehind(t *testing.T) {
	before := runtime.NumGoroutine()
	tg := newTarget(t, "echo")
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	store, _ := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	_, _, _ = store.Seen("laptop", "laptop", "")
	_ = store.SetRole("laptop", access.Admin)
	var mu sync.Mutex
	who := map[string]bool{}
	d := &maintenance.Door{Target: tg.ln.Addr().String(), Lookup: store.Lookup, Logf: func(string, ...any) {}, Idle: time.Minute,
		Identify: func(_ context.Context, addr string) (string, string, string, error) {
			for range 500 {
				mu.Lock()
				ok := who[addr]
				mu.Unlock()
				if ok {
					return "laptop", "laptop", "", nil
				}
				time.Sleep(2 * time.Millisecond)
			}
			return "", "", "", errors.New("unknown")
		}}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- d.Serve(ctx, ln) }()
	var conns []net.Conn
	for range 2 {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		who[c.LocalAddr().String()] = true
		mu.Unlock()
		if got, err := roundTrip(c, "x"); err != nil || got != "x\n" {
			t.Fatalf("before shutdown: %q %v", got, err)
		}
		conns = append(conns, c)
	}
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve after shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after shutdown")
	}
	for i, c := range conns {
		if !closedSoon(c) {
			t.Errorf("connection %d survived shutdown", i)
		}
		c.Close()
	}
	if _, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		t.Error("the listener still accepts after shutdown")
	}
	tg.ln.Close()
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > before+1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+1 {
		t.Errorf("%d goroutines before, %d after shutdown", before, n)
	}
}

func TestRoleLoweredWhileConnectedClosesTheConnection(t *testing.T) {
	tg := newTarget(t, "echo")
	g := newDoor(t, tg.ln.Addr().String(), time.Minute)
	c := g.dial("laptop")
	defer c.Close()
	if got, err := roundTrip(c, "before"); err != nil || got != "before\n" {
		t.Fatalf("before the change: %q %v", got, err)
	}
	if err := g.store.SetRole("laptop", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if !closedSoon(c) {
		t.Error("an admin lowered to viewer kept the SSH connection")
	}
	waitFor(t, func() bool { return g.log.has("no longer an admin device") })
	newer := g.dial("laptop")
	if !closedSoon(newer) {
		t.Error("a new connection from the lowered device was let in")
	}
}

// failOnce is a listener whose first Accept fails, as a broken network node might.
type failOnce struct {
	net.Listener
	failed bool
}

func (f *failOnce) Accept() (net.Conn, error) {
	if !f.failed {
		f.failed = true
		return nil, errors.New("the network went away")
	}
	return f.Listener.Accept()
}

type twoListeners struct {
	mu    sync.Mutex
	calls int
	lns   []net.Listener
}

func (n *twoListeners) ListenTCP(int) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	ln := n.lns[min(n.calls, len(n.lns)-1)]
	n.calls++
	return ln, nil
}

func (n *twoListeners) IdentifyAddr(context.Context, string) (string, string, string, error) {
	return "laptop", "laptop-name", "", nil
}

func TestRunKeepsTheDoorOpenAfterAnAcceptError(t *testing.T) {
	first, _ := net.Listen("tcp", "127.0.0.1:0")
	second, _ := net.Listen("tcp", "127.0.0.1:0")
	node := &twoListeners{lns: []net.Listener{&failOnce{Listener: first}, second}}
	store, _ := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	_, _, _ = store.Seen("laptop", "laptop-name", "")
	_ = store.SetRole("laptop", access.Admin)
	log := &logs{}
	d := &maintenance.Door{Target: echoServer(t), Identify: node.IdentifyAddr, Lookup: store.Lookup, Logf: log.logf}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx, node, 2222); close(done) }()
	waitFor(t, func() bool { node.mu.Lock(); defer node.mu.Unlock(); return node.calls >= 2 })
	c, err := net.Dial("tcp", second.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := roundTrip(c, "still here"); err != nil || got != "echo: still here\n" {
		t.Errorf("after the accept error: %q %v", got, err)
	}
	c.Close()
	if !log.has("maintenance door stopped") {
		t.Errorf("the failure was not logged: %v", log.lines)
	}
	cancel()
	<-done
}

func TestRecheckClosesADemotedSessionAtOnceAndNothingIsAdded(t *testing.T) {
	g := newRig(t, time.Minute)
	g.door.RecheckEvery = time.Hour
	c := g.connect("laptop")
	if got, err := roundTrip(c, "hi"); err != nil || got != "echo: hi\n" {
		t.Fatalf("admin: %q %v", got, err)
	}
	if err := g.store.SetRole("laptop", access.Pending); err != nil {
		t.Fatal(err)
	}
	g.door.Recheck()
	if !closedSoon(c) {
		t.Error("Recheck left a demoted device's session open")
	}
	for _, id := range []string{"tv", "stranger"} {
		if !closedSoon(g.connect(id)) {
			t.Errorf("%s was let through", id)
		}
	}
	if _, known := g.store.Lookup("stranger"); known {
		t.Error("the door added an unknown device to the list")
	}
}

func TestOnlyEightWaitForIdentification(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	release := make(chan struct{})
	var waiting atomic.Int32
	log := &logs{}
	store, _ := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	d := &maintenance.Door{Target: echoServer(t), Lookup: store.Lookup, Logf: log.logf, IdentifyTimeout: 5 * time.Second,
		Identify: func(ctx context.Context, _ string) (string, string, string, error) {
			waiting.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return "", "", "", errors.New("unknown")
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, ln) }()
	var conns []net.Conn
	for i := 0; i < 20; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	waitFor(t, func() bool { return log.has("too many connections waiting") })
	time.Sleep(100 * time.Millisecond)
	if n := waiting.Load(); n != maintenance.MaxIdentifying {
		t.Errorf("%d connections were being identified at once, want %d", n, maintenance.MaxIdentifying)
	}
	log.mu.Lock()
	lines := 0
	for _, l := range log.lines {
		if strings.Contains(l, "too many connections waiting") {
			lines++
		}
	}
	log.mu.Unlock()
	if lines != 1 {
		t.Errorf("turning connections away was logged %d times, want once a minute", lines)
	}
	close(release)
	for _, c := range conns {
		c.Close()
	}
	cancel()
	<-done
}

func TestAnUnreadableDeviceListClosesTheSession(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	var broken atomic.Bool
	lookup := func(id string) (access.Device, bool) {
		if broken.Load() {
			return access.Device{}, false
		}
		return access.Device{ID: id, Role: access.Admin}, true
	}
	log := &logs{}
	d := &maintenance.Door{Target: echoServer(t), Lookup: lookup, Logf: log.logf, RecheckEvery: 100 * time.Millisecond,
		Identify: func(context.Context, string) (string, string, string, error) { return "laptop", "laptop-name", "", nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, ln) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := roundTrip(c, "hi"); err != nil || got != "echo: hi\n" {
		t.Fatalf("before: %q %v", got, err)
	}
	broken.Store(true)
	start := time.Now()
	if !closedSoon(c) {
		t.Error("the session stayed open when the device could no longer be found")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("closing took %s, want within one recheck", took)
	}
	waitFor(t, func() bool { return d.Open() == 0 })
	cancel()
	<-done
}
