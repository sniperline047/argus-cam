package cameras_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"argus/internal/cameras"
	"argus/internal/config"
)

const (
	macPatio  = "02:00:00:00:01:01"
	macCabin  = "02:00:00:00:01:02"
	macGarage = "02:00:00:00:01:03"
)

type world struct {
	found      map[string]string
	routerUp   bool
	reachAsked []string
	changes    []cameras.Change
	clock      time.Time
	track      *cameras.Tracker
}

func newWorld(t *testing.T) *world {
	t.Helper()
	cfg := &config.Config{
		Routers: []config.Router{{ID: "router1", Name: "Garden router", IP: "192.168.1.2"}},
		Cameras: []config.Camera{
			{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio, Router: "router1"},
			{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: macCabin, Router: "router1"},
			{ID: "cam3", Name: "Garage", IP: "192.168.1.47", MAC: macGarage},
			{ID: "cam4", Name: "Fixed", IP: "192.168.1.50"},
		},
	}
	w := &world{
		found:    map[string]string{macPatio: "192.168.1.203", macCabin: "192.168.1.204", macGarage: "192.168.1.47", "ip:192.168.1.50": "192.168.1.50"},
		routerUp: true,
		clock:    time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC),
	}
	track, err := cameras.NewTracker(cameras.Options{
		Config: cfg, Home: home(true), Logf: func(string, ...any) {}, Start: noVideo,
		Locate: func(context.Context) (map[string]string, error) {
			out := map[string]string{}
			for k, v := range w.found {
				out[k] = v
			}
			return out, nil
		},
		Reach:    func(_ context.Context, ip string) bool { w.reachAsked = append(w.reachAsked, ip); return w.routerUp },
		Now:      func() time.Time { return w.clock },
		OnChange: func(c cameras.Change) { w.changes = append(w.changes, c) },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.track = track
	return w
}

func (w *world) round() []cameras.Change {
	w.changes = nil
	w.track.Update(context.Background())
	w.clock = w.clock.Add(2 * time.Minute)
	return w.changes
}

func kinds(changes []cameras.Change) string {
	var out []string
	for _, c := range changes {
		who := c.Camera.ID
		if c.Router.ID != "" {
			who = fmt.Sprintf("%s/%d", c.Router.ID, len(c.Cameras))
		}
		out = append(out, string(c.Kind)+":"+who)
	}
	return fmt.Sprint(out)
}

func status(w *world, id string) cameras.Status {
	for _, s := range w.track.Statuses() {
		if s.ID == id {
			return s
		}
	}
	return cameras.Status{}
}

func TestStatusFollowsAnswers(t *testing.T) {
	w := newWorld(t)
	if s := status(w, "cam1"); s.State != cameras.StateStarting || !s.AddressKnown || s.Router != "router1" {
		t.Errorf("before any round: %+v, want starting with a known address and router1", s)
	}
	first := w.clock
	w.round()
	if s := status(w, "cam1"); s.State != cameras.StateLive || !s.LastSeen.Equal(first) || !s.OfflineSince.IsZero() {
		t.Errorf("after answering: %+v", s)
	}
	if s := status(w, "cam4"); s.State != cameras.StateLive {
		t.Errorf("a camera without a hardware address that answers at its fixed address is %q, want live", s.State)
	}

	delete(w.found, macGarage)
	missed := w.clock
	w.round()
	if s := status(w, "cam3"); s.State != cameras.StateLive {
		t.Errorf("one missed round is forgiven, but the state is %q", s.State)
	}
	w.round()
	s := status(w, "cam3")
	if s.State != cameras.StateOffline || !s.OfflineSince.Equal(missed) || !s.LastSeen.Equal(first) {
		t.Errorf("after two misses: %+v, want offline since the first miss %v and last seen %v", s, missed, first)
	}
	w.found[macGarage] = "192.168.1.47"
	w.round()
	if s := status(w, "cam3"); s.State != cameras.StateLive || !s.OfflineSince.IsZero() {
		t.Errorf("after coming back: %+v", s)
	}
}

func TestOneRouterEventInsteadOfOnePerCamera(t *testing.T) {
	w := newWorld(t)
	w.round()
	delete(w.found, macPatio)
	delete(w.found, macCabin)
	w.routerUp = false
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("first missed round: %s, want nothing yet", got)
	}
	if got := kinds(w.round()); got != "[router_down:router1/2]" {
		t.Errorf("both cameras quiet and the router silent: %s, want one router event", got)
	}
	if len(w.reachAsked) != 1 || w.reachAsked[0] != "192.168.1.2" {
		t.Errorf("router checks = %v, want one, at the router's address", w.reachAsked)
	}
	if !w.track.RouterDown("router1") {
		t.Error("the router is not reported as down")
	}
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("staying down: %s, want nothing repeated", got)
	}

	w.found[macPatio] = "192.168.1.203"
	w.found[macCabin] = "192.168.1.204"
	w.routerUp = true
	if got := kinds(w.round()); got != "[router_up:router1/2]" {
		t.Errorf("coming back: %s, want one router event", got)
	}
	if w.track.RouterDown("router1") {
		t.Error("the router is still reported as down")
	}
}

func TestRouterThatAnswersMeansCameraEvents(t *testing.T) {
	w := newWorld(t)
	w.round()
	delete(w.found, macPatio)
	delete(w.found, macCabin)
	w.round()
	if got := kinds(w.round()); got != "[quiet:cam1 quiet:cam2]" {
		t.Errorf("router answers: %s, want one event per camera", got)
	}
}

func TestRouterIsOnlyCheckedWhenAllItsCamerasAreQuiet(t *testing.T) {
	w := newWorld(t)
	w.routerUp = false
	w.round()
	delete(w.found, macPatio)
	w.round()
	if got := kinds(w.round()); got != "[quiet:cam1]" {
		t.Errorf("one of two cameras quiet: %s", got)
	}
	if len(w.reachAsked) != 0 {
		t.Errorf("the router was checked %v while one of its cameras still answered", w.reachAsked)
	}

	delete(w.found, macCabin)
	w.round()
	if got := kinds(w.round()); got != "[router_down:router1/2]" {
		t.Errorf("the second camera going quiet with the router silent: %s", got)
	}

	w.found[macCabin] = "192.168.1.204"
	if got := kinds(w.round()); got != "[router_up:router1/1 quiet:cam1]" {
		t.Errorf("one camera back: %s, want the router back and the other camera reported quiet", got)
	}
	w.found[macPatio] = "192.168.1.203"
	if got := kinds(w.round()); got != "[back:cam1]" {
		t.Errorf("the other camera back later: %s", got)
	}
}

func TestNoRouterChecksAwayFromHome(t *testing.T) {
	asked := 0
	cfg := &config.Config{
		Routers: []config.Router{{ID: "router1", Name: "R", IP: "192.168.1.2"}},
		Cameras: []config.Camera{{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio, Router: "router1"}},
	}
	track, err := cameras.NewTracker(cameras.Options{
		Config: cfg, Home: home(false), Logf: func(string, ...any) {}, Start: noVideo,
		Locate: func(context.Context) (map[string]string, error) { return nil, nil },
		Reach:  func(context.Context, string) bool { asked++; return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		track.Update(context.Background())
	}
	if asked != 0 {
		t.Errorf("the router was checked %d times away from home", asked)
	}
	if s := track.Statuses()[0]; s.State != cameras.StateStarting {
		t.Errorf("away from home before any search the state became %q, want starting", s.State)
	}
}

func TestAnswers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	open := ln.Addr().(*net.TCPAddr).Port
	var d net.Dialer
	if !cameras.Answers(context.Background(), d.DialContext, "127.0.0.1", []int{open}) {
		t.Error("an open port did not count as an answer")
	}

	var tried []string
	silent := func(_ context.Context, network, address string) (net.Conn, error) {
		tried = append(tried, network+" "+address)
		return nil, errors.New("timed out")
	}
	if cameras.Answers(context.Background(), silent, "192.0.2.1", cameras.RouterPorts) {
		t.Error("no answer on any port counted as an answer")
	}
	want := fmt.Sprint([]string{"tcp 192.0.2.1:80", "tcp 192.0.2.1:443", "tcp 192.0.2.1:53"})
	if fmt.Sprint(tried) != want {
		t.Errorf("tried %v, want exactly %s", tried, want)
	}

	refused := func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}
	if !cameras.Answers(context.Background(), refused, "192.0.2.1", []int{80}) {
		t.Error("a refused connection proves the router is there, but it was not counted")
	}
}

type switchable struct{ at *bool }

func (s switchable) AtHome() bool { return *s.at }

type stage struct {
	found     map[string]string
	routers   map[string]bool
	atHome    bool
	locateErr error
	asked     []string
	changes   []cameras.Change
	logs      []string
	clock     time.Time
	track     *cameras.Tracker
}

func newStage(t *testing.T, cfg *config.Config) *stage {
	t.Helper()
	s := &stage{found: map[string]string{}, routers: map[string]bool{}, atHome: true, clock: time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)}
	for _, c := range cfg.Cameras {
		s.found[cameras.Key(c)] = c.IP
	}
	for _, r := range cfg.Routers {
		s.routers[r.IP] = true
	}
	track, err := cameras.NewTracker(cameras.Options{
		Config: cfg, Home: switchable{&s.atHome}, Start: noVideo,
		Logf: func(format string, args ...any) { s.logs = append(s.logs, fmt.Sprintf(format, args...)) },
		Locate: func(context.Context) (map[string]string, error) {
			if s.locateErr != nil {
				return nil, s.locateErr
			}
			out := map[string]string{}
			for k, v := range s.found {
				out[k] = v
			}
			return out, nil
		},
		Reach:    func(_ context.Context, ip string) bool { s.asked = append(s.asked, ip); return s.routers[ip] },
		Now:      func() time.Time { return s.clock },
		OnChange: func(c cameras.Change) { s.changes = append(s.changes, c) },
	})
	if err != nil {
		t.Fatal(err)
	}
	s.track = track
	return s
}

func (s *stage) round() string {
	s.changes = nil
	s.track.Update(context.Background())
	s.clock = s.clock.Add(2 * time.Minute)
	return kinds(s.changes)
}

func (s *stage) state(id string) cameras.Status {
	for _, st := range s.track.Statuses() {
		if st.ID == id {
			return st
		}
	}
	return cameras.Status{}
}

func twoRouters() *config.Config {
	return &config.Config{
		Routers: []config.Router{
			{ID: "router1", Name: "Garden router", IP: "192.168.1.2"},
			{ID: "router2", Name: "Hall router", IP: "192.168.1.3"},
			{ID: "router3", Name: "Spare router", IP: "192.168.1.4"},
		},
		Cameras: []config.Camera{
			{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio, Router: "router1"},
			{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: macCabin, Router: "router1"},
			{ID: "cam3", Name: "Garage", IP: "192.168.1.47", MAC: macGarage, Router: "router2"},
			{ID: "cam4", Name: "Shed", IP: "192.168.1.48", Router: "router3"},
		},
	}
}

func TestOfflineSinceIsTheFirstMissOfEachOutage(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	delete(s.found, macGarage)
	s.round()
	s.found[macGarage] = "192.168.1.47"
	s.round()
	delete(s.found, macGarage)
	secondOutage := s.clock
	s.round()
	s.round()
	st := s.state("cam3")
	if st.State != cameras.StateOffline || !st.OfflineSince.Equal(secondOutage) {
		t.Errorf("after a forgiven miss, an answer and two misses: %+v, want offline since %v", st, secondOutage)
	}
	lastSeen := st.LastSeen
	s.round()
	if st := s.state("cam3"); !st.OfflineSince.Equal(secondOutage) || !st.LastSeen.Equal(lastSeen) {
		t.Errorf("staying offline moved the times: %+v", st)
	}
}

func TestCameraNeverSeenGoesOfflineFromTheFirstRound(t *testing.T) {
	cfg := twoRouters()
	s := newStage(t, cfg)
	delete(s.found, macGarage)
	s.routers["192.168.1.3"] = false
	first := s.clock
	s.round()
	if st := s.state("cam3"); st.State != cameras.StateOffline || !st.OfflineSince.Equal(first) {
		t.Errorf("not found in the first search: %+v, want offline at once", st)
	}
	if got := s.round(); got != "[router_down:router2/1]" {
		t.Errorf("a router with one camera that never answered, router silent: %s", got)
	}
	st := s.state("cam3")
	if st.State != cameras.StateOffline || !st.OfflineSince.Equal(first) || !st.LastSeen.IsZero() {
		t.Errorf("never seen: %+v, want offline since the first round and never seen", st)
	}
}

func TestCamerasWithoutAHardwareAddressAreCheckedAtTheirAddress(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	if st := s.state("cam4"); st.State != cameras.StateLive || !st.AddressKnown {
		t.Errorf("a camera with no hardware address answering at its address: %+v, want live", st)
	}
	delete(s.found, "ip:192.168.1.48")
	s.routers["192.168.1.4"] = true
	s.round()
	if got := s.round(); got != "[quiet:cam4]" {
		t.Errorf("a camera with no hardware address that stopped answering: %s", got)
	}
	if st := s.state("cam4"); st.State != cameras.StateOffline || st.LastSeen.IsZero() {
		t.Errorf("after two missed rounds: %+v, want offline", st)
	}
}

func TestRouterRuleWhenRouterIsSilent(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	delete(s.found, macPatio)
	delete(s.found, macCabin)
	delete(s.found, macGarage)
	s.routers["192.168.1.2"] = false
	s.round()
	got := s.round()
	if got != "[router_down:router1/2 quiet:cam3]" {
		t.Errorf("two routers' cameras quiet, one router silent: %s, want one router event and the other camera's own", got)
	}
	if fmt.Sprint(s.asked) != "[192.168.1.2 192.168.1.3]" {
		t.Errorf("routers checked = %v, want each suspect once", s.asked)
	}
	if !s.track.RouterDown("router1") || s.track.RouterDown("router2") {
		t.Error("router state is wrong after one silent and one answering router")
	}
	for range 3 {
		if got := s.round(); got != "[]" {
			t.Errorf("staying down repeated: %s", got)
		}
	}
	if len(s.asked) != 2 {
		t.Errorf("routers already reported were checked again: %v", s.asked)
	}
}

func TestRouterRuleWhenEverythingReturnsTogether(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	delete(s.found, macPatio)
	delete(s.found, macCabin)
	s.routers["192.168.1.2"] = false
	s.round()
	s.round()
	s.found[macPatio] = "192.168.1.203"
	s.found[macCabin] = "192.168.1.204"
	if got := s.round(); got != "[router_up:router1/2]" {
		t.Errorf("both cameras back at once: %s, want one router-up and no camera events", got)
	}
	for _, id := range []string{"cam1", "cam2"} {
		if st := s.state(id); st.State != cameras.StateLive || !st.OfflineSince.IsZero() {
			t.Errorf("%s after the router came back: %+v", id, st)
		}
	}
}

func TestRouterThatFlaps(t *testing.T) {
	s := newStage(t, twoRouters())
	s.routers["192.168.1.2"] = false
	s.round()
	var got []string
	for cycle := range 3 {
		delete(s.found, macPatio)
		delete(s.found, macCabin)
		s.round()
		got = append(got, s.round())
		s.found[macPatio] = "192.168.1.203"
		s.found[macCabin] = "192.168.1.204"
		got = append(got, s.round())
		if s.track.RouterDown("router1") {
			t.Errorf("cycle %d: router still reported down after its cameras came back", cycle)
		}
	}
	want := "[[router_down:router1/2] [router_up:router1/2] [router_down:router1/2] [router_up:router1/2] [router_down:router1/2] [router_up:router1/2]]"
	if fmt.Sprint(got) != want {
		t.Errorf("a flapping router gave %v, want one down and one up per cycle", got)
	}

	asked := len(s.asked)
	delete(s.found, macPatio)
	s.round()
	if got := s.round(); got != "[quiet:cam1]" {
		t.Errorf("one of the two cameras quiet after the flapping: %s, want only its own event", got)
	}
	if len(s.asked) != asked {
		t.Error("the router was checked while one of its cameras still answered")
	}
}

func TestNoChangesOrChecksAwayFromHomeOrWhenSearchFails(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	before := s.track.Statuses()
	delete(s.found, macPatio)
	delete(s.found, macCabin)
	s.routers["192.168.1.2"] = false

	s.atHome = false
	for range 3 {
		if got := s.round(); got != "[]" {
			t.Errorf("away from home: %s", got)
		}
	}
	s.atHome = true
	s.locateErr = errors.New("no network")
	for range 3 {
		if got := s.round(); got != "[]" {
			t.Errorf("search failing: %s", got)
		}
	}
	if len(s.asked) != 0 {
		t.Errorf("routers were checked %v while away or unable to search", s.asked)
	}
	after := s.track.Statuses()
	for i := range after {
		if after[i].State != before[i].State {
			t.Errorf("%s while away or unable to search: state %q, want the last decided %q", after[i].ID, after[i].State, before[i].State)
		}
		if !after[i].LastSeen.Equal(before[i].LastSeen) || !after[i].CheckedAt.Equal(before[i].CheckedAt) {
			t.Errorf("%s: last seen or checked time moved while away or unable to search", after[i].ID)
		}
	}

	s.locateErr = nil
	s.round()
	if got := s.round(); got != "[router_down:router1/2]" {
		t.Errorf("back home with the search working: %s", got)
	}
}

func TestRouterRuleLogsInPlainWords(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	delete(s.found, macPatio)
	delete(s.found, macCabin)
	s.routers["192.168.1.2"] = false
	s.round()
	s.round()
	s.found[macPatio] = "192.168.1.203"
	s.round()
	logs := strings.Join(s.logs, "\n")
	for _, want := range []string{
		"Garden router is not answering, so the cameras behind it are offline (its Wi-Fi is down)",
		"Garden router is answering again",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log is missing %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "Patio is offline") {
		t.Error("a camera behind a silent router was also logged on its own")
	}
}

func TestCameraStillDeadAfterItsRouterRecovers(t *testing.T) {
	w := newWorld(t)
	w.round()
	delete(w.found, macPatio)
	delete(w.found, macCabin)
	w.routerUp = false
	missed := w.clock
	w.round()
	w.round()
	w.found[macCabin] = "192.168.1.204"
	w.routerUp = true
	changes := w.round()
	if got := kinds(changes); got != "[router_up:router1/1 quiet:cam1]" {
		t.Fatalf("router back with one camera still dead: %s", got)
	}
	up, quiet := changes[0], changes[1]
	if len(up.StillOffline) != 1 || up.StillOffline[0].ID != "cam1" {
		t.Errorf("router up still-offline list = %+v, want cam1", up.StillOffline)
	}
	if !quiet.Since.Equal(missed) {
		t.Errorf("cam1 reported quiet since %v, want its first missed round %v", quiet.Since, missed)
	}
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("next round: %s, want nothing repeated", got)
	}
	w.found[macPatio] = "192.168.1.203"
	if got := kinds(w.round()); got != "[back:cam1]" {
		t.Errorf("cam1 finally back: %s", got)
	}
}

func TestStatusHasACheckTime(t *testing.T) {
	w := newWorld(t)
	first := w.clock
	w.round()
	if s := status(w, "cam1"); s.State != cameras.StateLive || !s.CheckedAt.Equal(first) {
		t.Errorf("at home: %+v", s)
	}
	if s := status(w, "cam4"); !s.CheckedAt.Equal(first) {
		t.Errorf("a camera without a hardware address has check time %v, want %v", s.CheckedAt, first)
	}
}

func TestRouterThatNeverAnswersIsNotUsedForGrouping(t *testing.T) {
	w := newWorld(t)
	w.routerUp = false
	silent := w.track.CheckRouters(context.Background())
	if len(silent) != 1 || silent[0].ID != "router1" {
		t.Fatalf("start-up check = %+v, want router1 reported", silent)
	}
	w.round()
	delete(w.found, macPatio)
	delete(w.found, macCabin)
	w.round()
	w.reachAsked = nil
	if got := kinds(w.round()); got != "[quiet:cam1 quiet:cam2]" {
		t.Errorf("with a router that never answered: %s, want one event per camera", got)
	}
	if len(w.reachAsked) != 0 {
		t.Errorf("the unusable router was checked again: %v", w.reachAsked)
	}
}

func TestReportedAwayAndBackHome(t *testing.T) {
	s := newStage(t, twoRouters())
	s.round()
	delete(s.found, macCabin)
	s.round()
	s.round()
	home := s.track.Statuses()
	var live, offline int
	for _, st := range home {
		if got := st.Reported(true); got != st {
			t.Errorf("%s at home: reported %+v, want it unchanged %+v", st.ID, got, st)
		}
		switch st.State {
		case cameras.StateLive:
			live++
		case cameras.StateOffline:
			offline++
		}
	}
	if live == 0 || offline == 0 {
		t.Fatalf("the stage needs a live and an offline camera, got %+v", home)
	}

	s.atHome = false
	if got := s.round(); got != "[]" {
		t.Errorf("going away raised %s, want nothing", got)
	}
	for i, st := range s.track.Statuses() {
		got := st.Reported(false)
		if got.State != cameras.StateAway || !got.OfflineSince.IsZero() {
			t.Errorf("%s away: reported %q since %v, want away and no offline time", st.ID, got.State, got.OfflineSince)
		}
		if !got.LastSeen.Equal(home[i].LastSeen) || !got.CheckedAt.Equal(home[i].CheckedAt) || got.ID != st.ID || got.Router != st.Router || got.AddressKnown != st.AddressKnown {
			t.Errorf("%s away: what is still true changed: %+v, was %+v", st.ID, got, home[i])
		}
		if st.State != home[i].State {
			t.Errorf("%s: the remembered state became %q while away, want %q kept", st.ID, st.State, home[i].State)
		}
	}

	s.atHome = true
	if got := s.round(); got != "[]" {
		t.Errorf("coming home raised %s, want nothing", got)
	}
	for i, st := range s.track.Statuses() {
		if got := st.Reported(true); got.State != home[i].State || !got.OfflineSince.Equal(home[i].OfflineSince) {
			t.Errorf("%s back home: reported %q since %v, want %q since %v", st.ID, got.State, got.OfflineSince, home[i].State, home[i].OfflineSince)
		}
	}
}
