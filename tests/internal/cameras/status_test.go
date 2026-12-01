package cameras_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	found   map[string]string
	changes []cameras.Change
	clock   time.Time
	track   *cameras.Tracker
}

func newWorld(t *testing.T) *world {
	t.Helper()
	cfg := &config.Config{
		Cameras: []config.Camera{
			{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio},
			{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: macCabin},
			{ID: "cam3", Name: "Garage", IP: "192.168.1.47", MAC: macGarage},
			{ID: "cam4", Name: "Fixed", IP: "192.168.1.50"},
		},
	}
	w := &world{
		found: map[string]string{macPatio: "192.168.1.203", macCabin: "192.168.1.204", macGarage: "192.168.1.47", "ip:192.168.1.50": "192.168.1.50"},
		clock: time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC),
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
		out = append(out, string(c.Kind)+":"+c.Camera.ID)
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
	if s := status(w, "cam1"); s.State != cameras.StateStarting || !s.AddressKnown {
		t.Errorf("before any round: %+v, want starting with a known address", s)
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

func TestEveryCameraIsItsOwnEvent(t *testing.T) {
	w := newWorld(t)
	w.round()
	delete(w.found, macPatio)
	delete(w.found, macCabin)
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("first missed round: %s, want nothing yet", got)
	}
	if got := kinds(w.round()); got != "[quiet:cam1 quiet:cam2]" {
		t.Errorf("two cameras quiet in the same round: %s, want one event for each", got)
	}
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("staying offline: %s, want nothing repeated", got)
	}

	w.found[macPatio] = "192.168.1.203"
	w.found[macCabin] = "192.168.1.204"
	if got := kinds(w.round()); got != "[back:cam1 back:cam2]" {
		t.Errorf("both back in the same round: %s, want one event for each", got)
	}
	for _, id := range []string{"cam1", "cam2"} {
		if st := status(w, id); st.State != cameras.StateLive || !st.OfflineSince.IsZero() {
			t.Errorf("%s after coming back: %+v", id, st)
		}
	}
}

func TestCamerasGoingQuietAndComingBackAtDifferentTimes(t *testing.T) {
	w := newWorld(t)
	w.round()
	delete(w.found, macPatio)
	w.round()
	if got := kinds(w.round()); got != "[quiet:cam1]" {
		t.Errorf("one of two cameras quiet: %s", got)
	}
	delete(w.found, macCabin)
	w.round()
	if got := kinds(w.round()); got != "[quiet:cam2]" {
		t.Errorf("the second camera going quiet later: %s, want only its own event", got)
	}
	w.found[macCabin] = "192.168.1.204"
	if got := kinds(w.round()); got != "[back:cam2]" {
		t.Errorf("one camera back: %s, want only its own event", got)
	}
	if got := kinds(w.round()); got != "[]" {
		t.Errorf("next round: %s, want nothing repeated for the camera still offline", got)
	}
	w.found[macPatio] = "192.168.1.203"
	if got := kinds(w.round()); got != "[back:cam1]" {
		t.Errorf("the other camera back later: %s", got)
	}
}

func TestNothingIsDecidedAwayFromHome(t *testing.T) {
	cfg := &config.Config{
		Cameras: []config.Camera{{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio}},
	}
	searched := 0
	track, err := cameras.NewTracker(cameras.Options{
		Config: cfg, Home: home(false), Logf: func(string, ...any) {}, Start: noVideo,
		Locate: func(context.Context) (map[string]string, error) { searched++; return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		track.Update(context.Background())
	}
	if searched != 0 {
		t.Errorf("the cameras were looked for %d times away from home", searched)
	}
	if s := track.Statuses()[0]; s.State != cameras.StateStarting {
		t.Errorf("away from home before any search the state became %q, want starting", s.State)
	}
}

type switchable struct{ at *bool }

func (s switchable) AtHome() bool { return *s.at }

type stage struct {
	found     map[string]string
	atHome    bool
	locateErr error
	changes   []cameras.Change
	logs      []string
	clock     time.Time
	track     *cameras.Tracker
}

func newStage(t *testing.T, cfg *config.Config) *stage {
	t.Helper()
	s := &stage{found: map[string]string{}, atHome: true, clock: time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)}
	for _, c := range cfg.Cameras {
		s.found[cameras.Key(c)] = c.IP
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

func fourCameras() *config.Config {
	return &config.Config{
		Cameras: []config.Camera{
			{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: macPatio},
			{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: macCabin},
			{ID: "cam3", Name: "Garage", IP: "192.168.1.47", MAC: macGarage},
			{ID: "cam4", Name: "Shed", IP: "192.168.1.48"},
		},
	}
}

func TestOfflineSinceIsTheFirstMissOfEachOutage(t *testing.T) {
	s := newStage(t, fourCameras())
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
	cfg := fourCameras()
	s := newStage(t, cfg)
	delete(s.found, macGarage)
	first := s.clock
	s.round()
	if st := s.state("cam3"); st.State != cameras.StateOffline || !st.OfflineSince.Equal(first) {
		t.Errorf("not found in the first search: %+v, want offline at once", st)
	}
	if got := s.round(); got != "[quiet:cam3]" {
		t.Errorf("a camera that never answered: %s, want its own event", got)
	}
	st := s.state("cam3")
	if st.State != cameras.StateOffline || !st.OfflineSince.Equal(first) || !st.LastSeen.IsZero() {
		t.Errorf("never seen: %+v, want offline since the first round and never seen", st)
	}
}

func TestCamerasWithoutAHardwareAddressAreCheckedAtTheirAddress(t *testing.T) {
	s := newStage(t, fourCameras())
	s.round()
	if st := s.state("cam4"); st.State != cameras.StateLive || !st.AddressKnown {
		t.Errorf("a camera with no hardware address answering at its address: %+v, want live", st)
	}
	delete(s.found, "ip:192.168.1.48")
	s.round()
	if got := s.round(); got != "[quiet:cam4]" {
		t.Errorf("a camera with no hardware address that stopped answering: %s", got)
	}
	if st := s.state("cam4"); st.State != cameras.StateOffline || st.LastSeen.IsZero() {
		t.Errorf("after two missed rounds: %+v, want offline", st)
	}
}

func TestCamerasThatFlap(t *testing.T) {
	s := newStage(t, fourCameras())
	s.round()
	var got []string
	for range 3 {
		delete(s.found, macPatio)
		delete(s.found, macCabin)
		s.round()
		got = append(got, s.round())
		s.found[macPatio] = "192.168.1.203"
		s.found[macCabin] = "192.168.1.204"
		got = append(got, s.round())
	}
	want := "[[quiet:cam1 quiet:cam2] [back:cam1 back:cam2] [quiet:cam1 quiet:cam2] [back:cam1 back:cam2] [quiet:cam1 quiet:cam2] [back:cam1 back:cam2]]"
	if fmt.Sprint(got) != want {
		t.Errorf("cameras that flap gave %v, want each camera offline and back once per cycle", got)
	}
}

func TestNoChangesAwayFromHomeOrWhenSearchFails(t *testing.T) {
	s := newStage(t, fourCameras())
	s.round()
	before := s.track.Statuses()
	delete(s.found, macPatio)
	delete(s.found, macCabin)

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
	if got := s.round(); got != "[quiet:cam1 quiet:cam2]" {
		t.Errorf("back home with the search working: %s", got)
	}
}

func TestOfflineAndBackAreLoggedInPlainWords(t *testing.T) {
	s := newStage(t, fourCameras())
	s.round()
	delete(s.found, macPatio)
	delete(s.found, macCabin)
	s.round()
	s.round()
	s.found[macPatio] = "192.168.1.203"
	s.round()
	logs := strings.Join(s.logs, "\n")
	for line, want := range map[string]int{"Patio is offline": 1, "Cabin is offline": 1, "Patio is back online": 1, "Cabin is back online": 0} {
		if got := strings.Count(logs, line); got != want {
			t.Errorf("the log says %q %d times, want %d:\n%s", line, got, want, logs)
		}
	}
	if strings.Contains(logs, "Wi-Fi") || strings.Contains(strings.ToLower(logs), "router") {
		t.Errorf("the log still groups cameras by router:\n%s", logs)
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

func TestReportedAwayAndBackHome(t *testing.T) {
	s := newStage(t, fourCameras())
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
		if !got.LastSeen.Equal(home[i].LastSeen) || !got.CheckedAt.Equal(home[i].CheckedAt) || got.ID != st.ID || got.AddressKnown != st.AddressKnown {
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
