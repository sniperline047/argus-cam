// Package maintenance is the maintenance door: it forwards connections that arrive over Tailscale to the local SSH
// server, for admin devices only.
package maintenance

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"argus/internal/access"
)

// Defaults for Door fields left at zero.
const (
	DefaultMaxOpen         = 2
	DefaultIdle            = 15 * time.Minute
	DefaultRecheck         = 30 * time.Second
	DefaultIdentifyTimeout = 10 * time.Second
	// MaxIdentifying is how many connections may be waiting to be identified at once; more are closed at once.
	MaxIdentifying = 8
)

// Identify names the device behind a connection's remote address: its stable id, its name and its owner.
type Identify func(ctx context.Context, remoteAddr string) (id, name, user string, err error)

// Lookup finds a device in the device list without adding or changing it; *access.Store's Lookup is one.
type Lookup func(id string) (access.Device, bool)

// Door forwards each accepted connection from an admin device to Target. Everything else is closed at once. The
// device's role is checked again every RecheckEvery, and at once on Recheck(), for as long as the connection is open.
type Door struct {
	Target          string
	Identify        Identify
	Lookup          Lookup
	Logf            func(format string, args ...any)
	MaxOpen         int
	Idle            time.Duration
	RecheckEvery    time.Duration
	IdentifyTimeout time.Duration
	// Dial connects to Target; net.Dialer.DialContext when nil.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)

	once        sync.Once
	mu          sync.Mutex
	open        int
	identifying int
	checks      map[int]func()
	nextCheck   int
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
		if d.IdentifyTimeout <= 0 {
			d.IdentifyTimeout = DefaultIdentifyTimeout
		}
		if d.Dial == nil {
			var dialer net.Dialer
			d.Dial = dialer.DialContext
		}
		d.mu.Lock()
		d.checks, d.lastLog = map[int]func(){}, map[string]time.Time{}
		d.mu.Unlock()
	})
}

// Run listens on node's port and serves the door until ctx ends. If listening or accepting fails, it closes the
// listener, says so once, and tries again with a growing wait (1 second, doubling, at most a minute).
func (d *Door) Run(ctx context.Context, node Node, port int) {
	wait := time.Second
	said := false
	for ctx.Err() == nil {
		ln, err := node.ListenTCP(port)
		if err == nil {
			d.Logf("argus: maintenance door open on port %d for admin devices, forwarding to %s", port, d.Target)
			err = d.Serve(ctx, ln)
			ln.Close()
			if err == nil {
				return
			}
		}
		if !said {
			said = true
			d.Logf("argus: maintenance door stopped (%v); trying again", err)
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
			d.say("waiting", "argus: maintenance door: too many connections waiting to be identified; one was closed")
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

// Recheck checks the role of every open connection's device now, for example after the device list changed.
func (d *Door) Recheck() {
	d.defaults()
	d.mu.Lock()
	checks := make([]func(), 0, len(d.checks))
	for _, c := range d.checks {
		checks = append(checks, c)
	}
	d.mu.Unlock()
	for _, c := range checks {
		c()
	}
}

// say logs a line at most once a minute per key, so a flood of refused connections cannot flood the log.
func (d *Door) say(key, line string) {
	d.mu.Lock()
	last, seen := d.lastLog[key]
	if seen && time.Since(last) < time.Minute {
		d.mu.Unlock()
		return
	}
	d.lastLog[key] = time.Now()
	d.mu.Unlock()
	d.Logf("%s", line)
}

func (d *Door) admin(id string) bool {
	dev, ok := d.Lookup(id)
	return ok && dev.Role == access.Admin
}

func (d *Door) handle(ctx context.Context, conn net.Conn) {
	ask, cancel := context.WithTimeout(ctx, d.IdentifyTimeout)
	id, name, _, err := d.Identify(ask, conn.RemoteAddr().String())
	cancel()
	d.mu.Lock()
	d.identifying--
	d.mu.Unlock()
	if err != nil {
		d.say("unidentified", "argus: maintenance door: a connection from a device that could not be identified was closed")
		conn.Close()
		return
	}
	if !d.admin(id) {
		d.say("refused "+id, fmt.Sprintf("argus: maintenance door: %s is not an admin device, so its connection was closed", name))
		conn.Close()
		return
	}
	d.mu.Lock()
	if d.open >= d.MaxOpen {
		d.mu.Unlock()
		d.say("full "+id, fmt.Sprintf("argus: maintenance door: %s was turned away, %d connections are already open", name, d.MaxOpen))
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

	dial, cancel := context.WithTimeout(ctx, 5*time.Second)
	target, err := d.Dial(dial, "tcp", d.Target)
	cancel()
	if err != nil {
		d.Logf("argus: maintenance door: the SSH server on this machine did not answer, so %s's connection was closed", name)
		conn.Close()
		return
	}
	opened := time.Now()
	d.Logf("argus: maintenance door: opened for %s", name)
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
		if !d.admin(id) {
			closeBoth(", because it is no longer an admin device")
		}
	}
	d.mu.Lock()
	key := d.nextCheck
	d.nextCheck++
	d.checks[key] = check
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.checks, key)
		d.mu.Unlock()
	}()

	idle := &idleTimer{conns: []net.Conn{conn, target}, idle: d.Idle}
	idle.touch()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(idleWriter{dst, idle}, idleReader{src, idle})
		if cw, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			_ = cw.CloseWrite()
		} else {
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
	d.Logf("argus: maintenance door: closed for %s after %s%s", name, time.Since(opened).Round(time.Second), reason)
}

// Open reports how many connections are open now.
func (d *Door) Open() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open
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

// Node is the part of the Tailscale node the door needs; *tailnet.Node is one.
type Node interface {
	ListenTCP(port int) (net.Listener, error)
	IdentifyAddr(ctx context.Context, addr string) (id, name, user string, err error)
}
