package cameras

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"syscall"
	"time"

	"argus/internal/config"
)

// States a camera can be in.
const (
	// StateStarting means no search has been completed since the app started, so nothing is decided yet.
	StateStarting = "starting"
	StateLive     = "live"
	StateOffline  = "offline"
	// StateAway is never kept by the tracker. It is what a camera is reported as while this machine is not on the
	// home network: it cannot look at the camera at all, so it says neither live nor offline.
	StateAway = "away"
)

// Status is what the tracker knows about one camera. OfflineSince is when it first missed a round, set only
// while it is offline. LastSeen is the last round it answered in. CheckedAt is the last round that could look
// at all. State is the last decided state: a camera found is live at once; one not found in the first search is
// offline at once, but a camera already live is reported offline (and its event sent) only after MissesBeforeLost
// rounds in a row, and a round that could not look (away from home, or the search failed) changes nothing.
type Status struct {
	ID           string
	State        string
	OfflineSince time.Time
	LastSeen     time.Time
	CheckedAt    time.Time
	AddressKnown bool
	Router       string
}

// Reported returns st as it is told to people. At home that is st unchanged. Away from home the remembered state
// is replaced by StateAway and OfflineSince is cleared, because nothing can be known about the camera right now;
// LastSeen and CheckedAt stay, as they are still true. The tracker's own state is not touched, so the remembered
// state is reported again as soon as this machine is back home.
func (st Status) Reported(home bool) Status {
	if home {
		return st
	}
	st.State = StateAway
	st.OfflineSince = time.Time{}
	return st
}

// RouterPorts are the only ports tried when checking whether a router answers.
var RouterPorts = []int{80, 443, 53}

const reachWait = 2 * time.Second

// Dial opens a network connection, like net.Dialer.DialContext.
type Dial func(ctx context.Context, network, address string) (net.Conn, error)

// Answers reports whether anything at ip answers a TCP connection on one of ports. A refused connection
// counts as an answer, because only a working device sends the refusal. It sends no data.
func Answers(ctx context.Context, dial Dial, ip string, ports []int) bool {
	for _, port := range ports {
		try, cancel := context.WithTimeout(ctx, reachWait)
		conn, err := dial(try, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		cancel()
		if err == nil {
			conn.Close()
			return true
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return true
		}
	}
	return false
}

func defaultReach(ctx context.Context, ip string) bool {
	var d net.Dialer
	return Answers(ctx, d.DialContext, ip, RouterPorts)
}

// statusLocked updates every camera's status from one round of answers taken at now.
func (t *Tracker) statusLocked(found map[string]string, lost []config.Camera, now time.Time) {
	for _, c := range t.cams {
		st := t.status[c.ID]
		st.AddressKnown = c.IP != ""
		if _, ok := found[Key(c)]; ok {
			st.LastSeen = now
			st.State = StateLive
			st.OfflineSince = time.Time{}
			t.firstMiss[c.ID] = time.Time{}
		} else {
			if t.firstMiss[c.ID].IsZero() {
				t.firstMiss[c.ID] = now
			}
			if st.State == "" {
				st.State = StateOffline
				st.OfflineSince = t.firstMiss[c.ID]
			}
		}
		t.status[c.ID] = st
	}
	for _, c := range lost {
		st := t.status[c.ID]
		st.State = StateOffline
		st.OfflineSince = t.firstMiss[c.ID]
		t.status[c.ID] = st
	}
}

// suspectsLocked returns the routers that are not yet reported down, lost a camera this round, and have every
// followed camera behind them offline. Only these routers are checked.
func (t *Tracker) suspectsLocked(lost []config.Camera) []config.Router {
	var out []config.Router
	for _, r := range t.opt.Config.Routers {
		if t.routerDown[r.ID] || t.unusable[r.ID] || !slices.ContainsFunc(lost, func(c config.Camera) bool { return c.Router == r.ID }) {
			continue
		}
		if len(t.behindLocked(r.ID)) > 0 && !slices.ContainsFunc(t.behindLocked(r.ID), func(c config.Camera) bool {
			return t.status[c.ID].State != StateOffline
		}) {
			out = append(out, r)
		}
	}
	return out
}

func (t *Tracker) behindLocked(router string) []config.Camera {
	var out []config.Camera
	for _, c := range t.cams {
		if c.Router == router {
			out = append(out, c)
		}
	}
	return out
}

// routersLocked folds the per-camera changes of one round into router changes: a router in silent (a suspect
// that did not answer) gets one RouterDown in place of its cameras' WentQuiet; when a camera behind a router
// that was down comes back, one RouterUp replaces the CameBack of the cameras returning with it.
func (t *Tracker) routersLocked(lost, back []config.Camera, silent []config.Router) []Change {
	var out []Change
	skip := map[string]bool{}
	for _, r := range silent {
		behind := t.behindLocked(r.ID)
		t.routerDown[r.ID] = true
		for _, c := range behind {
			skip[c.ID] = true
		}
		t.opt.Logf("argus: %s is not answering, so the cameras behind it are offline (its Wi-Fi is down)", r.Name)
		out = append(out, Change{Kind: RouterDown, Router: r, Cameras: behind})
	}
	for _, c := range lost {
		if !skip[c.ID] {
			t.opt.Logf("argus: %s is offline", c.Name)
			out = append(out, Change{Kind: WentQuiet, Camera: c})
		}
	}

	upSkip := map[string]bool{}
	for _, r := range t.opt.Config.Routers {
		if !t.routerDown[r.ID] {
			continue
		}
		var returned []config.Camera
		for _, c := range back {
			if c.Router == r.ID {
				returned = append(returned, c)
				upSkip[c.ID] = true
			}
		}
		if len(returned) == 0 {
			continue
		}
		t.routerDown[r.ID] = false
		var still []config.Camera
		for _, c := range t.behindLocked(r.ID) {
			if !upSkip[c.ID] && t.status[c.ID].State == StateOffline {
				still = append(still, c)
			}
		}
		t.opt.Logf("argus: %s is answering again; %d of its cameras are back online", r.Name, len(returned))
		out = append(out, Change{Kind: RouterUp, Router: r, Cameras: returned, StillOffline: still})
		for _, c := range still {
			t.opt.Logf("argus: %s is still offline", c.Name)
			out = append(out, Change{Kind: WentQuiet, Camera: c, Since: t.status[c.ID].OfflineSince})
		}
	}
	for _, c := range back {
		if !upSkip[c.ID] {
			t.opt.Logf("argus: %s is back online", c.Name)
			out = append(out, Change{Kind: CameBack, Camera: c})
		}
	}
	return out
}

// Statuses returns every camera's status, in settings-file order.
func (t *Tracker) Statuses() []Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Status, 0, len(t.cams))
	for _, c := range t.cams {
		st := t.status[c.ID]
		st.ID, st.Router, st.AddressKnown = c.ID, c.Router, c.IP != ""
		st.CheckedAt = t.checkedAt
		if st.State == "" {
			st.State = StateStarting
		}
		out = append(out, st)
	}
	return out
}

// CheckRouters tries every configured router once, when at home, and returns the ones that answered on none of
// RouterPorts. Those are left out of the "router not answering" grouping from then on, because a router that
// never answers would always look down. It does nothing away from home.
func (t *Tracker) CheckRouters(ctx context.Context) []config.Router {
	if !t.opt.Home.AtHome() {
		return nil
	}
	var silent []config.Router
	for _, r := range t.opt.Config.Routers {
		if !t.opt.Reach(ctx, r.IP) {
			silent = append(silent, r)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range silent {
		t.unusable[r.ID] = true
	}
	return silent
}

// Seed starts the tracker from what was already reported before the app restarted: offline maps camera ids to when
// they went offline, and routersDown lists routers reported down. Those cameras count as already lost, so the
// first search reports them back when they answer and reports nothing again while they stay away. Call it before
// the first Update.
func (t *Tracker) Seed(offline map[string]time.Time, routersDown []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.cams {
		since, ok := offline[c.ID]
		if !ok {
			continue
		}
		t.seen.Assume(c.ID)
		t.firstMiss[c.ID] = since
		st := t.status[c.ID]
		st.State, st.OfflineSince = StateOffline, since
		t.status[c.ID] = st
	}
	for _, id := range routersDown {
		if slices.ContainsFunc(t.opt.Config.Routers, func(r config.Router) bool { return r.ID == id }) {
			t.routerDown[id] = true
		}
	}
}

// RouterDown reports whether the router with id is currently reported as not answering.
func (t *Tracker) RouterDown(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.routerDown[id]
}
