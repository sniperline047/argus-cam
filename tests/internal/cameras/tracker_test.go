package cameras_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/cameras"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/netguard"
	"argus/internal/server"
	"argus/internal/streams"
)

func TestRestartSwitchesVideoEngine(t *testing.T) {
	bin, err := engine.FindBinary("")
	if err != nil {
		t.Skip("go2rtc is not installed")
	}
	quiet := func(string, ...any) {}
	cams := []config.Camera{{ID: "cam1", Name: "Nowhere"}}
	cfg := &config.Config{
		Cameras: cams, Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd",
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	var latest *engine.Engine
	start := func(cams []config.Camera) (*engine.Engine, error) {
		eng, err := engine.Start(t.Context(), engine.Options{Bin: bin, Streams: streams.Sources(cfg, cams), Logf: quiet})
		latest = eng
		return eng, err
	}

	first, err := start(cams)
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	t.Cleanup(vid.Stop)
	srv := server.New(cfg, first, guard, store, quiet)
	page := srv.Handler(server.Site{
		Scheme:   "http",
		Hosts:    []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
	})
	player := func() int {
		req := httptest.NewRequest("GET", "/rtc/video-rtc.js", nil)
		req.Host = "127.0.0.1:8080"
		rec := httptest.NewRecorder()
		page.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := player(); got != 200 {
		t.Fatalf("player from the first engine: HTTP %d, want 200", got)
	}

	track, err := cameras.NewTracker(cameras.Options{Config: cfg, Home: guard, Logf: quiet, Start: start})
	if err != nil {
		t.Fatal(err)
	}
	track.Attach(srv, vid)
	if err := track.Restart(); err != nil {
		t.Fatalf("restart did not complete: %v", err)
	}
	select {
	case <-first.Done():
	default:
		t.Fatal("the replaced engine is still running")
	}
	if got := player(); got != 200 {
		t.Fatalf("player from the replacement engine: HTTP %d, want 200", got)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case <-vid.Died():
		t.Fatal("replacing the engine was reported as a crash")
	default:
	}

	latest.Stop()
	select {
	case <-vid.Died():
	case <-time.After(2 * time.Second):
		t.Fatal("an engine that stopped on its own was not reported")
	}
}

type fakeServer struct {
	addresses map[string]string
	lists     [][]config.Camera
}

func (f *fakeServer) SetAddress(id, ip string) { f.addresses[id] = ip }
func (f *fakeServer) UseEngine(*engine.Engine) {}
func (f *fakeServer) SetCameras(cams []config.Camera) {
	f.lists = append(f.lists, slices.Clone(cams))
	for _, c := range cams {
		f.addresses[c.ID] = c.IP
	}
}

type home bool

func (h home) AtHome() bool { return bool(h) }

func followed() *config.Config {
	return &config.Config{Cameras: []config.Camera{
		{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: "02:00:00:00:01:01"},
		{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: "02:00:00:00:01:02"},
	}}
}

func noVideo([]config.Camera) (*engine.Engine, error) {
	return nil, errors.New("no video in this test")
}

func TestNewTrackerNeedsItsParts(t *testing.T) {
	quiet := func(string, ...any) {}
	full := cameras.Options{Config: followed(), Home: home(true), Logf: quiet, Start: noVideo}
	if _, err := cameras.NewTracker(full); err != nil {
		t.Fatalf("complete options refused: %v", err)
	}
	for name, opt := range map[string]cameras.Options{
		"settings":   {Home: home(true), Logf: quiet, Start: noVideo},
		"home check": {Config: followed(), Logf: quiet, Start: noVideo},
		"log":        {Config: followed(), Home: home(true), Start: noVideo},
		"video":      {Config: followed(), Home: home(true), Logf: quiet},
	} {
		if _, err := cameras.NewTracker(opt); err == nil {
			t.Errorf("options without %s were accepted", name)
		}
	}
}

func TestRestartWithoutServerOrFailingStart(t *testing.T) {
	quiet := func(string, ...any) {}
	track, err := cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: quiet, Start: noVideo})
	if err != nil {
		t.Fatal(err)
	}
	if err := track.Restart(); !errors.Is(err, cameras.ErrNotAttached) {
		t.Errorf("restart before attach: got %v, want ErrNotAttached", err)
	}
	vid := engine.NewHolder()
	track.Attach(&fakeServer{addresses: map[string]string{}}, vid)
	if err := track.Restart(); err == nil {
		t.Error("a failed video start was reported as success")
	}
}

func TestUpdateStaysQuietAwayFromHome(t *testing.T) {
	asked := 0
	track, err := cameras.NewTracker(cameras.Options{
		Config: followed(), Home: home(false), Logf: func(string, ...any) {}, Start: noVideo,
		Locate: func(context.Context) (map[string]string, error) { asked++; return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if track.Update(t.Context()) {
		t.Error("an address changed while away from home")
	}
	if asked != 0 {
		t.Errorf("the cameras were searched for %d times away from home, want never", asked)
	}
}

func TestUpdateReportsChanges(t *testing.T) {
	answers := map[string]string{"02:00:00:00:01:01": "192.168.1.203", "02:00:00:00:01:02": "192.168.1.99"}
	var changes []cameras.Change
	srv := &fakeServer{addresses: map[string]string{}}
	track, err := cameras.NewTracker(cameras.Options{
		Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: noVideo,
		Locate:   func(context.Context) (map[string]string, error) { return answers, nil },
		OnChange: func(c cameras.Change) { changes = append(changes, c) },
	})
	if err != nil {
		t.Fatal(err)
	}
	track.Attach(srv, engine.NewHolder())

	if !track.Update(t.Context()) {
		t.Fatal("a new address was not reported")
	}
	if srv.addresses["cam2"] != "192.168.1.99" || len(srv.addresses) != 1 {
		t.Errorf("server was told %v, want only cam2 at 192.168.1.99", srv.addresses)
	}
	if len(changes) != 1 || changes[0].Kind != cameras.NewAddress || changes[0].Camera.ID != "cam2" || changes[0].Camera.IP != "192.168.1.99" {
		t.Errorf("changes = %+v, want cam2's new address", changes)
	}
	cams := track.Cameras()
	if cams[1].IP != "192.168.1.99" {
		t.Errorf("tracker cameras = %+v", cams)
	}
	cams[1].IP = "changed by the caller"
	if track.Cameras()[1].IP != "192.168.1.99" {
		t.Error("Cameras gave out the tracker's own list instead of a copy")
	}

	changes = nil
	answers = map[string]string{"02:00:00:00:01:01": "192.168.1.203"}
	track.Update(t.Context())
	track.Update(t.Context())
	if !slices.ContainsFunc(changes, func(c cameras.Change) bool { return c.Kind == cameras.WentQuiet && c.Camera.ID == "cam2" }) {
		t.Errorf("changes = %+v, want cam2 gone quiet", changes)
	}

	changes = nil
	answers = map[string]string{"02:00:00:00:01:01": "192.168.1.203", "02:00:00:00:01:02": "192.168.1.99"}
	track.Update(t.Context())
	if len(changes) != 1 || changes[0].Kind != cameras.CameBack || changes[0].Camera.ID != "cam2" {
		t.Errorf("changes = %+v, want cam2 back", changes)
	}
}

// network fakes the home network for the full search: which addresses answer the network-wide search and the
// direct search, what the neighbour table holds, and what each address claims when asked with the camera login.
type network struct {
	mu        sync.Mutex
	multicast []string
	direct    map[string]bool
	table     map[string]string
	claims    map[string]string
	probed    []string
	loggedIn  []string
}

func (n *network) options(cfg *config.Config, follow bool, logf func(string, ...any)) cameras.Options {
	return cameras.Options{
		Config: cfg, Home: home(true), Logf: logf, Start: noVideo, Follow: follow,
		Reach:    func(context.Context, string) bool { return true },
		Discover: func(context.Context) ([]string, error) { return slices.Clone(n.multicast), nil },
		Probe: func(_ context.Context, ip string) bool {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.probed = append(n.probed, ip)
			return n.direct[ip]
		},
		Neighbour: func(ip string) (string, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			if mac, ok := n.table[ip]; ok {
				return mac, nil
			}
			return "", errors.New("no entry")
		},
		Identify: func(_ context.Context, ip string) (string, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.loggedIn = append(n.loggedIn, ip)
			if mac, ok := n.claims[ip]; ok {
				return mac, nil
			}
			return "", errors.New("no answer")
		},
	}
}

func stateOf(track *cameras.Tracker, id string) string {
	for _, s := range track.Statuses() {
		if s.ID == id {
			return s.State
		}
	}
	return ""
}

func TestACameraDeafToTheNetworkSearchIsFoundAtItsAddress(t *testing.T) {
	n := &network{
		multicast: []string{"192.168.1.203"},
		direct:    map[string]bool{"192.168.1.204": true},
		table:     map[string]string{"192.168.1.203": "02:00:00:00:01:01", "192.168.1.204": "02:00:00:00:01:02"},
		claims:    map[string]string{"192.168.1.203": "02:00:00:00:01:01", "192.168.1.204": "02:00:00:00:01:02"},
	}
	var changes []cameras.Change
	var logs []string
	opt := n.options(followed(), true, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
	opt.OnChange = func(c cameras.Change) { changes = append(changes, c) }
	track, err := cameras.NewTracker(opt)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		track.Update(t.Context())
	}
	for _, id := range []string{"cam1", "cam2"} {
		if got := stateOf(track, id); got != cameras.StateLive {
			t.Errorf("%s is %q, want live", id, got)
		}
	}
	if len(changes) != 0 {
		t.Errorf("changes = %+v, want none for cameras that answer", changes)
	}
	if slices.Contains(n.probed, "192.168.1.203") {
		t.Error("a camera that answered the network-wide search was also searched for directly")
	}
	if !slices.Contains(n.probed, "192.168.1.204") {
		t.Error("the camera missing from the network-wide search was not searched for at its address")
	}
	said := func(part string) int {
		k := 0
		for _, l := range logs {
			if strings.Contains(l, part) {
				k++
			}
		}
		return k
	}
	if k := said("Cabin did not answer the search of the home network"); k != 1 {
		t.Errorf("the direct find was logged %d times over three rounds, want once: %q", k, logs)
	}
	n.multicast = append(n.multicast, "192.168.1.204")
	track.Update(t.Context())
	if k := said("Cabin answers the search of the home network again"); k != 1 {
		t.Errorf("answering the network-wide search again was logged %d times, want once: %q", k, logs)
	}
}

func TestTheCameraLoginGoesOnlyToConfiguredHardware(t *testing.T) {
	var logs []string
	n := &network{
		multicast: []string{"192.168.1.203", "192.168.1.66", "192.168.1.67", "192.168.1.68"},
		direct:    map[string]bool{},
		table: map[string]string{
			"192.168.1.203": "02:00:00:00:01:01",
			"192.168.1.66":  "02:00:5e:10:00:09",
			"192.168.1.68":  "02:00:00:00:01:02",
		},
		claims: map[string]string{
			"192.168.1.203": "02:00:00:00:01:01",
			"192.168.1.66":  "02:00:00:00:01:02",
			"192.168.1.67":  "02:00:00:00:01:02",
			"192.168.1.68":  "02:00:00:00:01:01",
		},
	}
	srv := &fakeServer{addresses: map[string]string{}}
	track, err := cameras.NewTracker(n.options(followed(), true, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }))
	if err != nil {
		t.Fatal(err)
	}
	track.Attach(srv, engine.NewHolder())
	track.Update(t.Context())
	slices.Sort(n.loggedIn)
	if want := []string{"192.168.1.203", "192.168.1.68"}; !slices.Equal(n.loggedIn, want) {
		t.Errorf("the camera login went to %v, want only %v (addresses the neighbour table shows as cameras)", n.loggedIn, want)
	}
	if got := stateOf(track, "cam2"); got == cameras.StateLive {
		t.Error("a device claiming the Cabin camera's hardware address was taken for it")
	}
	if ip := srv.addresses["cam2"]; ip != "" {
		t.Errorf("the Cabin camera was moved to %s, a device that only claimed to be it", ip)
	}
	if c := track.Cameras()[1]; c.IP != "192.168.1.204" {
		t.Errorf("the Cabin camera's address became %q", c.IP)
	}
	if !slices.ContainsFunc(logs, func(l string) bool {
		return strings.Contains(l, "192.168.1.68") && strings.Contains(l, "does not match")
	}) {
		t.Errorf("a device whose claim did not match the neighbour table was not logged: %q", logs)
	}
}

func TestWithoutFollowingNoLoginIsSent(t *testing.T) {
	n := &network{
		multicast: []string{"192.168.1.203"},
		direct:    map[string]bool{"192.168.1.204": true},
		table:     map[string]string{},
		claims:    map[string]string{},
	}
	track, err := cameras.NewTracker(n.options(followed(), false, func(string, ...any) {}))
	if err != nil {
		t.Fatal(err)
	}
	track.Update(t.Context())
	if len(n.loggedIn) != 0 {
		t.Errorf("the camera login was sent to %v without following", n.loggedIn)
	}
	for _, id := range []string{"cam1", "cam2"} {
		if got := stateOf(track, id); got != cameras.StateLive {
			t.Errorf("%s answering at its fixed address is %q, want live", id, got)
		}
	}
}

func TestOneSearchAtATimeIsShared(t *testing.T) {
	release := make(chan struct{})
	var searches atomic.Int32
	track, err := cameras.NewTracker(cameras.Options{
		Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: noVideo,
		Locate: func(context.Context) (map[string]string, error) {
			searches.Add(1)
			<-release
			return map[string]string{"02:00:00:00:01:01": "192.168.1.203"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() { defer wg.Done(); track.Search(t.Context()) }()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := searches.Load(); n != 1 {
		t.Errorf("five callers at once ran %d searches, want 1", n)
	}
	if got := stateOf(track, "cam1"); got != cameras.StateLive {
		t.Errorf("after the shared search cam1 is %q, want live", got)
	}
	track.Search(t.Context())
	if n := searches.Load(); n != 2 {
		t.Errorf("a search asked for after the first ended ran %d searches in all, want 2", n)
	}
}

func TestACameraOfflineBeforeARestartIsNotReportedAgain(t *testing.T) {
	found := map[string]string{"02:00:00:00:01:01": "192.168.1.203"}
	var changes []cameras.Change
	track, err := cameras.NewTracker(cameras.Options{
		Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: noVideo,
		Locate:   func(context.Context) (map[string]string, error) { return found, nil },
		OnChange: func(c cameras.Change) { changes = append(changes, c) },
	})
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC)
	track.Seed(map[string]time.Time{"cam2": since}, nil)
	for range 4 {
		track.Update(t.Context())
	}
	if len(changes) != 0 {
		t.Errorf("changes = %+v, want nothing for a camera already reported offline", changes)
	}
	st := track.Statuses()[1]
	if st.State != cameras.StateOffline || !st.OfflineSince.Equal(since) {
		t.Errorf("seeded camera: %+v, want offline since %v", st, since)
	}
	found["02:00:00:00:01:02"] = "192.168.1.204"
	track.Update(t.Context())
	if len(changes) != 1 || changes[0].Kind != cameras.CameBack || changes[0].Camera.ID != "cam2" {
		t.Errorf("changes = %+v, want the seeded camera reported back once", changes)
	}
}

const fakeModeEnv = "ARGUS_FAKE_ENGINE"

// TestFakeEngineProcess is not a test: it is the fake video engine that fakeEngine's script runs.
func TestFakeEngineProcess(t *testing.T) {
	if os.Getenv(fakeModeEnv) == "" {
		t.Skip("only runs as the fake video engine")
	}
	confPath := ""
	for i, arg := range os.Args {
		if arg == "-c" && i+1 < len(os.Args) {
			confPath = os.Args[i+1]
		}
	}
	data, err := os.ReadFile(confPath)
	if err != nil {
		os.Exit(2)
	}
	var conf struct {
		API struct {
			UnixListen string `json:"unix_listen"`
		} `json:"api"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		os.Exit(2)
	}
	ln, err := net.Listen("unix", conf.API.UnixListen)
	if err != nil {
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-stop
		os.Exit(0)
	}()
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

// engines starts fake video engines and remembers them and the camera lists they were started for.
type engines struct {
	t   *testing.T
	bin string
	dir string

	mu      sync.Mutex
	all     []*engine.Engine
	lists   [][]config.Camera
	fail    bool
	pidFile string
	inside  atomic.Int32
	overlap atomic.Bool
}

func newEngines(t *testing.T) *engines {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "fake-go2rtc")
	body := fmt.Sprintf("#!/bin/sh\n%s=serve exec '%s' -test.run='^TestFakeEngineProcess$' -- \"$@\"\n", fakeModeEnv, self)
	if err := os.WriteFile(bin, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "hct")
	if err != nil {
		t.Fatal(err)
	}
	e := &engines{t: t, bin: bin, dir: dir}
	t.Cleanup(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, eng := range e.all {
			eng.Stop()
		}
		_ = os.RemoveAll(dir)
	})
	return e
}

func (e *engines) start(cams []config.Camera) (*engine.Engine, error) {
	if e.inside.Add(1) > 1 {
		e.overlap.Store(true)
	}
	defer e.inside.Add(-1)
	e.mu.Lock()
	fail := e.fail
	e.mu.Unlock()
	if fail {
		return nil, errors.New("the video engine would not start in this test")
	}
	cfg := &config.Config{Username: "u", Password: "p", RTSPPort: 554, RTSPPathHD: "/hd", RTSPPathSD: "/sd"}
	eng, err := engine.Start(context.Background(), engine.Options{Bin: e.bin, Dir: e.dir, Streams: streams.Sources(cfg, cams), Logf: func(string, ...any) {},
		PIDFile: e.pidFile})
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.all = append(e.all, eng)
	e.lists = append(e.lists, slices.Clone(cams))
	e.mu.Unlock()
	return eng, nil
}

func (e *engines) running() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, eng := range e.all {
		select {
		case <-eng.Done():
		default:
			n++
		}
	}
	return n
}

func (e *engines) started() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.all)
}

func idsOf(cams []config.Camera) string {
	var out []string
	for _, c := range cams {
		out = append(out, c.ID+"@"+c.IP)
	}
	return strings.Join(out, " ")
}

var shed = config.Camera{ID: "cam3", Name: "Shed", IP: "192.168.1.210", MAC: "02:00:00:00:01:03"}

func adding(c config.Camera) func([]config.Camera) ([]config.Camera, error) {
	return func(cams []config.Camera) ([]config.Camera, error) { return append(slices.Clone(cams), c), nil }
}

func removing(id string) func([]config.Camera) ([]config.Camera, error) {
	return func(cams []config.Camera) ([]config.Camera, error) {
		return slices.DeleteFunc(slices.Clone(cams), func(c config.Camera) bool { return c.ID == id }), nil
	}
}

// everyone answers for every camera in the tracker's list, at the address it has.
func everyone(track **cameras.Tracker) func(context.Context) (map[string]string, error) {
	return func(context.Context) (map[string]string, error) {
		found := map[string]string{}
		for _, c := range (*track).Cameras() {
			found[cameras.Key(c)] = c.IP
		}
		return found, nil
	}
}

func TestChangeSwapsTheListAndTheVideoEngineTogether(t *testing.T) {
	e := newEngines(t)
	srv := &fakeServer{addresses: map[string]string{}}
	var track *cameras.Tracker
	var err error
	track, err = cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: e.start,
		Follow: true, Locate: everyone(&track)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := track.Change(adding(shed), nil); !errors.Is(err, cameras.ErrNotAttached) {
		t.Fatalf("a change before the tracker has a server and video: %v", err)
	}
	first, err := e.start(track.Cameras())
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	track.Attach(srv, vid)
	track.Search(t.Context())

	var saved []config.Camera
	next, err := track.Change(adding(shed), func(list []config.Camera) error {
		saved = list
		if e.running() != 2 {
			t.Errorf("when the list is saved %d engines run, want the old one still serving and the fresh one ready", e.running())
		}
		if got := idsOf(track.Cameras()); got != "cam1@192.168.1.203 cam2@192.168.1.204" {
			t.Errorf("the tracker already uses the new list before it is saved: %s", got)
		}
		return nil
	})
	want := "cam1@192.168.1.203 cam2@192.168.1.204 cam3@192.168.1.210"
	if err != nil || idsOf(next) != want || idsOf(saved) != want || idsOf(track.Cameras()) != want {
		t.Fatalf("change: %v; returned %s, saved %s, tracker %s; want %s", err, idsOf(next), idsOf(saved), idsOf(track.Cameras()), want)
	}
	if len(srv.lists) != 1 || idsOf(srv.lists[0]) != want {
		t.Errorf("the server was given %v", srv.lists)
	}
	if e.running() != 1 || vid.Current() == first {
		t.Errorf("%d engines run and the old one is still in use: %v", e.running(), vid.Current() == first)
	}
	select {
	case <-first.Done():
	default:
		t.Error("the replaced engine is still running")
	}
	if got := idsOf(e.lists[len(e.lists)-1]); got != want {
		t.Errorf("the engine now in use was started for %s", got)
	}
	if got := stateOf(track, "cam3"); got != cameras.StateStarting {
		t.Errorf("a camera just added is %q before it was looked for, want starting", got)
	}
	if got := stateOf(track, "cam1"); got != cameras.StateLive {
		t.Errorf("a camera that was live is %q after the change", got)
	}
	track.Search(t.Context())
	if got := stateOf(track, "cam3"); got != cameras.StateLive {
		t.Errorf("after the next look the new camera is %q, want live", got)
	}

	if _, err := track.Change(removing("cam1"), nil); err != nil {
		t.Fatal(err)
	}
	if got := idsOf(track.Cameras()); got != "cam2@192.168.1.204 cam3@192.168.1.210" {
		t.Errorf("after removing cam1 the tracker has %s", got)
	}
	for _, st := range track.Statuses() {
		if st.ID == "cam1" {
			t.Error("a removed camera still has a status")
		}
	}
	if e.running() != 1 {
		t.Errorf("%d engines run after the second change, want 1", e.running())
	}
	select {
	case <-vid.Died():
		t.Error("replacing the engine was reported as a crash")
	default:
	}
}

func TestAChangeThatFailsChangesNothing(t *testing.T) {
	e := newEngines(t)
	srv := &fakeServer{addresses: map[string]string{}}
	track, err := cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: e.start, Follow: true,
		Locate: func(context.Context) (map[string]string, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.start(track.Cameras())
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	track.Attach(srv, vid)
	same := func(what string, engines int) {
		t.Helper()
		if got := idsOf(track.Cameras()); got != "cam1@192.168.1.203 cam2@192.168.1.204" {
			t.Errorf("%s: the tracker has %s", what, got)
		}
		if len(srv.lists) != 0 {
			t.Errorf("%s: the server was given a new list: %v", what, srv.lists)
		}
		if vid.Current() != first || e.running() != 1 || e.started() != engines {
			t.Errorf("%s: %d engines run of %d started, old one in use: %v", what, e.running(), e.started(), vid.Current() == first)
		}
	}

	saves := 0
	e.fail = true
	if _, err := track.Change(adding(shed), func([]config.Camera) error { saves++; return nil }); err == nil {
		t.Error("a change was reported done though the engine did not start")
	}
	e.fail = false
	if saves != 0 {
		t.Error("the list was saved though the engine did not start")
	}
	same("the engine not starting", 1)

	if _, err := track.Change(adding(shed), func([]config.Camera) error { return errors.New("the drive is full") }); err == nil || !strings.Contains(err.Error(), "the drive is full") {
		t.Errorf("a change that could not be saved: %v", err)
	}
	same("the list not saving", 2)

	if _, err := track.Change(func([]config.Camera) ([]config.Camera, error) { return nil, errors.New("no such camera") }, nil); err == nil {
		t.Error("a change that could not be worked out was reported done")
	}
	same("the change not working out", 2)
}

func TestAFailedChangeKeepsTheRecordOfTheEngineStillRunning(t *testing.T) {
	e := newEngines(t)
	e.pidFile = filepath.Join(e.dir, "engine.pid")
	track, err := cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: e.start, Follow: true,
		Locate: func(context.Context) (map[string]string, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.start(track.Cameras())
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	track.Attach(&fakeServer{addresses: map[string]string{}}, vid)
	record := func() string {
		data, err := os.ReadFile(e.pidFile)
		if err != nil {
			return "no record: " + err.Error()
		}
		return string(data)
	}
	running := record()
	if !strings.Contains(running, `"pid"`) {
		t.Fatalf("the first engine left %s", running)
	}

	if _, err := track.Change(adding(shed), func([]config.Camera) error { return errors.New("the drive is full") }); err == nil {
		t.Fatal("a change that could not be saved was reported done")
	}
	if got := record(); got != running {
		t.Errorf("after a change that could not be saved the record is %s, want the running engine's, %s", got, running)
	}

	if err := os.Remove(e.pidFile); err != nil {
		t.Fatal(err)
	}
	e.fail = true
	if _, err := track.Change(adding(shed), nil); err == nil {
		t.Fatal("a change was reported done though the engine did not start")
	}
	if got := record(); got != running {
		t.Errorf("after a change whose engine did not start the record is %s, want the running engine's, %s", got, running)
	}
	if err := os.Remove(e.pidFile); err != nil {
		t.Fatal(err)
	}
	if err := track.Restart(); err == nil {
		t.Fatal("a restart was reported done though the engine did not start")
	}
	if got := record(); got != running {
		t.Errorf("after a restart whose engine did not start the record is %s, want the running engine's, %s", got, running)
	}
	e.fail = false

	if _, err := track.Change(adding(shed), nil); err != nil {
		t.Fatal(err)
	}
	if got := record(); got == running || !strings.Contains(got, `"pid"`) {
		t.Errorf("after a change that worked the record is %s, want the new engine's", got)
	}
	if e.running() != 1 {
		t.Errorf("%d engines are running, want 1", e.running())
	}
}

func TestASearchBegunUnderAnOlderListIsThrownAway(t *testing.T) {
	e := newEngines(t)
	srv := &fakeServer{addresses: map[string]string{}}
	var changes []cameras.Change
	var mu sync.Mutex
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var searches atomic.Int32
	track, err := cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: e.start, Follow: true,
		Locate: func(context.Context) (map[string]string, error) {
			if searches.Add(1) == 1 {
				entered <- struct{}{}
				<-release
				return map[string]string{"02:00:00:00:01:01": "192.168.1.250", "02:00:00:00:01:02": "192.168.1.204"}, nil
			}
			return map[string]string{"02:00:00:00:01:01": "192.168.1.77", "02:00:00:00:01:02": "192.168.1.204", "02:00:00:00:01:03": "192.168.1.210"}, nil
		},
		OnChange: func(c cameras.Change) { mu.Lock(); changes = append(changes, c); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.start(track.Cameras())
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	track.Attach(srv, vid)

	done := make(chan struct{})
	go func() { defer close(done); track.Search(t.Context()) }()
	<-entered
	move := func(cams []config.Camera) ([]config.Camera, error) {
		out := append(slices.Clone(cams), shed)
		for i := range out {
			if out[i].ID == "cam1" {
				out[i].IP = "192.168.1.77"
			}
		}
		return out, nil
	}
	if _, err := track.Change(move, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done

	if n := searches.Load(); n != 2 {
		t.Errorf("%d searches ran, want a second one after the list changed during the first", n)
	}
	if got := idsOf(track.Cameras()); got != "cam1@192.168.1.77 cam2@192.168.1.204 cam3@192.168.1.210" {
		t.Errorf("the tracker has %s; the address set by hand must not be undone by the older search", got)
	}
	if got := srv.addresses["cam1"]; got != "192.168.1.77" {
		t.Errorf("the server has cam1 at %s", got)
	}
	for _, id := range []string{"cam1", "cam2", "cam3"} {
		if got := stateOf(track, id); got != cameras.StateLive {
			t.Errorf("%s is %q, want live", id, got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changes) != 0 {
		t.Errorf("changes reported: %+v, want none", changes)
	}
	if e.running() != 1 {
		t.Errorf("%d engines run, want 1", e.running())
	}
}

func TestEngineSwapsNeverOverlap(t *testing.T) {
	e := newEngines(t)
	srv := &fakeServer{addresses: map[string]string{}}
	var track *cameras.Tracker
	var err error
	track, err = cameras.NewTracker(cameras.Options{Config: followed(), Home: home(true), Logf: func(string, ...any) {}, Start: e.start, Follow: true,
		Locate: everyone(&track)})
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.start(track.Cameras())
	if err != nil {
		t.Fatal(err)
	}
	vid := engine.NewHolder()
	vid.Use(first)
	track.Attach(&lockedServer{inner: srv}, vid)

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(3)
		cam := config.Camera{ID: fmt.Sprintf("cam%d", 10+i), Name: "Extra", IP: fmt.Sprintf("192.168.1.%d", 60+i)}
		go func() {
			defer wg.Done()
			if _, err := track.Change(adding(cam), nil); err != nil {
				t.Error(err)
			}
			if _, err := track.Change(removing(cam.ID), nil); err != nil {
				t.Error(err)
			}
		}()
		go func() { defer wg.Done(); _ = track.Restart() }()
		go func() { defer wg.Done(); track.Search(t.Context()) }()
	}
	wg.Wait()
	if e.overlap.Load() {
		t.Error("two video engines were being started at the same time")
	}
	if e.running() != 1 {
		t.Errorf("%d engines run after changes and restarts at once, want exactly 1", e.running())
	}
	if got := idsOf(track.Cameras()); got != "cam1@192.168.1.203 cam2@192.168.1.204" {
		t.Errorf("the tracker ends with %s", got)
	}
	var last []config.Camera
	e.mu.Lock()
	last = e.lists[len(e.lists)-1]
	e.mu.Unlock()
	if got := idsOf(last); got != "cam1@192.168.1.203 cam2@192.168.1.204" {
		t.Errorf("the engine left running was started for %s", got)
	}
}

// lockedServer lets the fake server be told things from several goroutines.
type lockedServer struct {
	mu    sync.Mutex
	inner *fakeServer
}

func (l *lockedServer) SetAddress(id, ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inner.SetAddress(id, ip)
}

func (l *lockedServer) SetCameras(cams []config.Camera) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inner.SetCameras(cams)
}

func (l *lockedServer) UseEngine(*engine.Engine) {}
