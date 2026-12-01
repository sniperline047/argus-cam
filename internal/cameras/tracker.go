// Package cameras follows each camera to whatever network address it has now and notices when one goes quiet.
package cameras

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/netguard"
	"argus/internal/onvif"
)

const (
	locatePeriod = 2 * time.Minute
	// settlePeriod is the wait between rounds while some camera's state is not decided yet, such as just after
	// starting, so nobody waits minutes to learn whether a camera is live.
	settlePeriod = 15 * time.Second
	discoverWait = 2 * time.Second
	probeWait    = 1500 * time.Millisecond
	identifyWait = 4 * time.Second

	statusEvery = 5
)

// Server is the part of the web server the tracker updates when a camera moves, video restarts or the camera list
// changes.
type Server interface {
	SetAddress(id, ip string)
	SetCameras(cams []config.Camera)
	UseEngine(eng *engine.Engine)
}

// HomeCheck answers whether this machine is on the home network. *netguard.Guard is one.
type HomeCheck interface {
	AtHome() bool
}

// ChangeKind says what happened to a camera.
type ChangeKind string

const (
	// WentQuiet means the camera missed MissesBeforeLost rounds in a row.
	WentQuiet ChangeKind = "quiet"
	// CameBack means a quiet camera answered again.
	CameBack ChangeKind = "back"
	// NewAddress means the camera now has a different network address; an empty IP means it has none.
	NewAddress ChangeKind = "address"
	// RouterDown means every followed camera behind Router went quiet and the router does not answer either.
	// It is reported once, in place of those cameras' WentQuiet.
	RouterDown ChangeKind = "router_down"
	// RouterUp means a camera behind a router that was down answered again. Cameras lists those that came back
	// in the same round; ones returning later are reported as CameBack.
	RouterUp ChangeKind = "router_up"
)

// Change is one thing that happened, as reported to Options.OnChange. Camera is set for camera changes;
// Router and Cameras for router changes. For RouterUp, StillOffline lists the cameras behind the router that
// have not come back; each of them is also reported as its own WentQuiet. Since, when set, is when the
// change really began, such as the first missed round of a camera reported quiet late.
type Change struct {
	Kind         ChangeKind
	Camera       config.Camera
	Router       config.Router
	Cameras      []config.Camera
	StillOffline []config.Camera
	Since        time.Time
}

// Options are what a Tracker needs. Config, Home, Logf and Start are required.
type Options struct {
	Config *config.Config
	Home   HomeCheck
	Via    string
	Logf   func(format string, args ...any)
	Start  func(cams []config.Camera) (*engine.Engine, error)

	// Follow is whether cameras with a hardware address are identified with the camera login and followed to new
	// network addresses. Without it every camera is only looked for at its fixed address and no login is sent.
	Follow bool

	// Locate replaces the whole search, for tests. It returns network addresses keyed by Key of each camera found.
	Locate func(ctx context.Context) (map[string]string, error)
	// Discover replaces the search of the whole home network, for tests: the addresses that answered.
	Discover func(ctx context.Context) ([]string, error)
	// Probe replaces the direct search of one address, for tests: whether a camera answered there.
	Probe func(ctx context.Context, ip string) bool
	// Neighbour replaces the neighbour-table lookup, for tests: the hardware address this machine sees at ip.
	Neighbour func(ip string) (string, error)
	// Identify replaces asking a camera for its hardware address with the camera login, for tests.
	Identify func(ctx context.Context, ip string) (string, error)
	// OnChange, if set, is called for every camera that goes quiet, comes back or changes address,
	// and every router that stops or starts answering. It runs on the tracker's goroutine and must not block.
	OnChange func(Change)
	// Reach replaces the router check, for tests. The default tries a TCP connection on RouterPorts.
	Reach func(ctx context.Context, ip string) bool
	// Now replaces the clock, for tests.
	Now func() time.Time
}

// ErrNotAttached is returned by Restart before Attach has given the tracker a server and a video holder.
var ErrNotAttached = errors.New("the camera tracker has no server or video engine to update yet")

// Tracker follows each camera that has a hardware address. It is safe to read Cameras while Run is going.
type Tracker struct {
	opt Options

	// swap is held while a video engine is being replaced, so two replacements never overlap. tell is held while
	// the server is told about addresses or a new list, so it always ends up with what the tracker has.
	swap sync.Mutex
	tell sync.Mutex

	mu     sync.Mutex
	server Server
	video  *engine.Holder
	cams   []config.Camera
	// list counts changes to the camera list; a search that began under an older list is thrown away.
	list   int
	stale  bool
	seen   Presence
	rounds int

	status     map[string]Status
	firstMiss  map[string]time.Time
	routerDown map[string]bool
	unusable   map[string]bool
	checkedAt  time.Time
	search     *search
	direct     map[string]bool
}

// search is one round of looking for the cameras; callers that ask while it runs wait for it and share it. list is
// the camera list it began under.
type search struct {
	done chan struct{}
	list int
}

// NewTracker checks opt and returns a Tracker starting from the camera addresses in opt.Config.
func NewTracker(opt Options) (*Tracker, error) {
	switch {
	case opt.Config == nil:
		return nil, errors.New("camera tracker: no settings given")
	case opt.Home == nil:
		return nil, errors.New("camera tracker: no home-network check given")
	case opt.Logf == nil:
		return nil, errors.New("camera tracker: no log given")
	case opt.Start == nil:
		return nil, errors.New("camera tracker: no way to start video given")
	}
	t := &Tracker{
		opt:        opt,
		cams:       slices.Clone(opt.Config.Cameras),
		status:     map[string]Status{},
		firstMiss:  map[string]time.Time{},
		routerDown: map[string]bool{},
		unusable:   map[string]bool{},
	}
	if t.opt.Reach == nil {
		t.opt.Reach = defaultReach
	}
	if t.opt.Now == nil {
		t.opt.Now = time.Now
	}
	if t.opt.Discover == nil {
		t.opt.Discover = func(ctx context.Context) ([]string, error) {
			return onvif.Discover(ctx, opt.Via, discoverWait)
		}
	}
	if t.opt.Probe == nil {
		t.opt.Probe = func(ctx context.Context, ip string) bool {
			answered, _ := onvif.Probe(ctx, &net.UDPAddr{}, &net.UDPAddr{IP: net.ParseIP(ip), Port: onvif.DiscoveryPort}, probeWait)
			return len(answered) > 0
		}
	}
	if t.opt.Neighbour == nil {
		t.opt.Neighbour = netguard.NeighbourMAC
	}
	if t.opt.Identify == nil {
		t.opt.Identify = func(ctx context.Context, ip string) (string, error) {
			return onvif.New(ip, opt.Config.ONVIFPort, opt.Config.Username, opt.Config.Password).HardwareAddress(ctx)
		}
	}
	if t.opt.Locate == nil {
		t.opt.Locate = t.locate
	}
	return t, nil
}

// Attach gives the tracker the server and video holder it updates when a camera moves.
func (t *Tracker) Attach(srv Server, video *engine.Holder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.server, t.video = srv, video
}

// Cameras returns a copy of the cameras with their current addresses.
func (t *Tracker) Cameras() []config.Camera {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.cams)
}

// Update looks for the cameras once and reports whether any address changed. Nothing is sent to any camera
// unless the home-network check passes.
func (t *Tracker) Update(ctx context.Context) bool {
	home := t.opt.Home.AtHome()
	t.mu.Lock()
	list := t.list
	t.mu.Unlock()
	var found map[string]string
	var err error
	if home {
		found, err = t.opt.Locate(ctx)
	}

	now := t.opt.Now()
	t.mu.Lock()
	if t.list != list {
		t.mu.Unlock()
		return false
	}
	var lost, back []config.Camera
	var suspects []config.Router
	if home && err == nil {
		lost, back = t.seen.Observe(t.cams, found)
		t.statusLocked(found, lost, now)
		suspects = t.suspectsLocked(lost)
	}
	t.mu.Unlock()

	var silent []config.Router
	for _, r := range suspects {
		if !t.opt.Reach(ctx, r.IP) {
			silent = append(silent, r)
		}
	}

	t.tell.Lock()
	defer t.tell.Unlock()
	t.mu.Lock()
	current := t.list == list
	var changes []Change
	if home && err == nil {
		if current {
			t.checkedAt = now
		} else {
			lost, back = t.listedLocked(lost), t.listedLocked(back)
		}
		changes = t.routersLocked(lost, back, silent)
	}
	if t.rounds%statusEvery == 0 {
		switch {
		case !home:
			t.opt.Logf("argus: status: not on the home network")
		case err != nil:
			t.opt.Logf("argus: status: could not look for the cameras: %v", err)
		default:
			t.opt.Logf("argus: status: at home, %d of %d cameras live", Answering(t.cams, found), len(t.cams))
		}
	}
	t.rounds++
	var moved []config.Camera
	if home && err == nil && current {
		moved = Moved(t.cams, found)
	}
	srv := t.server
	t.mu.Unlock()

	for _, c := range moved {
		if c.IP == "" {
			t.opt.Logf("argus: %s is offline and another device now has its old address", c.Name)
		} else {
			t.opt.Logf("argus: %s is now at %s", c.Name, c.IP)
		}
		if srv != nil {
			srv.SetAddress(c.ID, c.IP)
		}
		changes = append(changes, Change{Kind: NewAddress, Camera: c})
	}
	if t.opt.OnChange != nil {
		for _, c := range changes {
			t.opt.OnChange(c)
		}
	}
	return len(moved) > 0
}

// Run looks for the cameras every few minutes until ctx ends, restarting video when an address changed. While a
// camera's state is not decided yet it looks again sooner. A failed restart is tried again on the next round.
func (t *Tracker) Run(ctx context.Context) {
	for {
		wait := locatePeriod
		if t.undecided() {
			wait = settlePeriod
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		t.Search(ctx)
	}
}

// Search looks for the cameras now and restarts video when an address changed. Only one search runs at a time: a
// caller that asks while one runs waits for that one and shares its result, unless the camera list changed after
// that search began, in which case a new one follows. It returns once the search is done or ctx ends.
func (t *Tracker) Search(ctx context.Context) {
	for ctx.Err() == nil {
		t.mu.Lock()
		cur := t.search
		if cur == nil {
			cur = &search{done: make(chan struct{}), list: t.list}
			t.search = cur
			go t.runSearch(context.WithoutCancel(ctx), cur)
		}
		t.mu.Unlock()
		select {
		case <-cur.done:
		case <-ctx.Done():
			return
		}
		t.mu.Lock()
		current := cur.list == t.list
		t.mu.Unlock()
		if current {
			return
		}
	}
}

func (t *Tracker) runSearch(ctx context.Context, cur *search) {
	defer func() {
		t.mu.Lock()
		t.search = nil
		t.mu.Unlock()
		close(cur.done)
	}()
	changed := t.Update(ctx)
	t.mu.Lock()
	t.stale = t.stale || changed
	t.mu.Unlock()
	t.swap.Lock()
	defer t.swap.Unlock()
	t.mu.Lock()
	stale := t.stale
	t.mu.Unlock()
	if stale {
		_ = t.restartLocked()
	}
}

func (t *Tracker) undecided() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.cams {
		if t.status[c.ID].State == "" {
			return true
		}
	}
	return false
}

// Restart starts a fresh video engine with the current camera addresses, hands it to the server and stops
// the old one. On failure the old engine keeps running and the next round of Run tries again.
func (t *Tracker) Restart() error {
	t.swap.Lock()
	defer t.swap.Unlock()
	return t.restartLocked()
}

func (t *Tracker) restartLocked() error {
	t.mu.Lock()
	srv, video, cams := t.server, t.video, slices.Clone(t.cams)
	t.mu.Unlock()
	if srv == nil || video == nil {
		return ErrNotAttached
	}
	fresh, err := t.opt.Start(cams)
	if err != nil {
		video.Current().Keep()
		t.opt.Logf("argus: could not restart video with the new camera addresses, will retry: %v", err)
		return fmt.Errorf("restarting video with the new camera addresses: %w", err)
	}
	srv.UseEngine(fresh)
	if old := video.Use(fresh); old != nil {
		old.Stop()
	}
	t.mu.Lock()
	t.stale = false
	t.mu.Unlock()
	return nil
}

// Change replaces the camera list while the app runs: a camera added, removed, or given another address by hand.
// edit gets the current list, with the addresses the cameras have now, and returns the new one; it must give the
// same answer when asked twice. A fresh video engine is started for the new list first. Then save, if set, is
// called to make the change permanent, and only when it succeeds does the new list take over: the server is given
// the list and the fresh engine, and the old engine is stopped. When the engine does not start or save fails,
// nothing has changed: the old list and the old engine carry on, and the fresh engine, if any, is stopped. Changes
// and the tracker's own restarts never overlap, so there is never more than one engine left running.
func (t *Tracker) Change(edit func(cams []config.Camera) ([]config.Camera, error), save func(next []config.Camera) error) ([]config.Camera, error) {
	t.swap.Lock()
	defer t.swap.Unlock()
	t.mu.Lock()
	srv, video, cur := t.server, t.video, slices.Clone(t.cams)
	t.mu.Unlock()
	if srv == nil || video == nil {
		return nil, ErrNotAttached
	}
	next, err := edit(cur)
	if err != nil {
		return nil, err
	}
	fresh, err := t.opt.Start(next)
	if err != nil {
		video.Current().Keep()
		return nil, fmt.Errorf("starting video with the new camera list: %w", err)
	}
	if save != nil {
		if err := save(slices.Clone(next)); err != nil {
			fresh.Stop()
			video.Current().Keep()
			return nil, err
		}
	}
	t.tell.Lock()
	t.mu.Lock()
	if now, err := edit(slices.Clone(t.cams)); err == nil && !slices.Equal(now, next) {
		next, t.stale = now, true
	} else {
		t.stale = false
	}
	t.cams = slices.Clone(next)
	t.list++
	keep := map[string]bool{}
	for _, c := range next {
		keep[c.ID] = true
	}
	for id := range t.status {
		if !keep[id] {
			delete(t.status, id)
		}
	}
	for id := range t.firstMiss {
		if !keep[id] {
			delete(t.firstMiss, id)
		}
	}
	for id := range t.direct {
		if !keep[id] {
			delete(t.direct, id)
		}
	}
	t.seen.Keep(keep)
	t.mu.Unlock()

	srv.SetCameras(slices.Clone(next))
	t.tell.Unlock()
	srv.UseEngine(fresh)
	if old := video.Use(fresh); old != nil {
		old.Stop()
	}
	return next, nil
}

// listedLocked returns the cameras of cams that are still in the list.
func (t *Tracker) listedLocked(cams []config.Camera) []config.Camera {
	var out []config.Camera
	for _, c := range cams {
		if slices.ContainsFunc(t.cams, func(x config.Camera) bool { return x.ID == c.ID }) {
			out = append(out, c)
		}
	}
	return out
}

// Key is what a search result is keyed by for camera c: its hardware address, or for a camera without one, "ip:"
// and its fixed address.
func Key(c config.Camera) string {
	if c.MAC != "" {
		return c.MAC
	}
	return "ip:" + c.IP
}

// locate looks for the cameras: one search of the whole home network, then a direct search of the last known
// address of every camera that did not answer, because some cameras stop hearing the network-wide search while they
// still work. With Follow, an answer is taken as a camera only when this machine's neighbour table gives the
// answering address one of the cameras' hardware addresses, and only then is the camera login sent to confirm it;
// a camera claiming any other hardware address than the table shows is ignored. Callers must have checked that this
// machine is at home.
func (t *Tracker) locate(ctx context.Context) (map[string]string, error) {
	hosts, err := t.opt.Discover(ctx)
	if err != nil {
		return nil, fmt.Errorf("searching the home network: %w", err)
	}
	t.mu.Lock()
	cams := slices.Clone(t.cams)
	t.mu.Unlock()

	answered := map[string]bool{}
	for _, h := range hosts {
		answered[h] = true
	}
	inSearch := maps.Clone(answered)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range cams {
		if c.IP == "" || answered[c.IP] {
			continue
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			if t.opt.Probe(ctx, ip) {
				mu.Lock()
				answered[ip] = true
				mu.Unlock()
			}
		}(c.IP)
	}
	wg.Wait()

	defer func() { t.noteDirect(cams, inSearch, answered) }()
	found := map[string]string{}
	cameraMACs := map[string]bool{}
	for _, c := range cams {
		if c.MAC == "" || !t.opt.Follow {
			if c.IP != "" && answered[c.IP] {
				found[Key(c)] = c.IP
			}
			continue
		}
		cameraMACs[c.MAC] = true
	}
	if len(cameraMACs) == 0 {
		return found, nil
	}
	ips := make([]string, 0, len(answered))
	for ip := range answered {
		ips = append(ips, ip)
	}
	slices.Sort(ips)
	for _, ip := range ips {
		mac, err := t.opt.Neighbour(ip)
		if err != nil || !cameraMACs[mac] {
			continue
		}
		if _, dup := found[mac]; dup {
			continue
		}
		ask, cancel := context.WithTimeout(ctx, identifyWait)
		claimed, err := t.opt.Identify(ask, ip)
		cancel()
		if err != nil {
			continue
		}
		if claimed != mac {
			t.opt.Logf("argus: a device at %s answered as a camera but its hardware address does not match; it is ignored", ip)
			continue
		}
		found[mac] = ip
	}
	return found, nil
}

// noteDirect logs once when a camera stops answering the network-wide search but answers at its address, and once
// when it answers the network-wide search again.
func (t *Tracker) noteDirect(cams []config.Camera, inSearch, answered map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.direct == nil {
		t.direct = map[string]bool{}
	}
	for _, c := range cams {
		if c.IP == "" {
			continue
		}
		direct := !inSearch[c.IP] && answered[c.IP]
		switch {
		case direct && !t.direct[c.ID]:
			t.opt.Logf("argus: %s did not answer the search of the home network, but answered at its address", c.Name)
		case !direct && t.direct[c.ID] && inSearch[c.IP]:
			t.opt.Logf("argus: %s answers the search of the home network again", c.Name)
		}
		t.direct[c.ID] = direct
	}
}
