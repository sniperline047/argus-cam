package camadmin_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/camadmin"
	"argus/internal/camcheck"
	"argus/internal/cameras"
	"argus/internal/cloud"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/events"
	"argus/internal/netguard"
	"argus/internal/onvif"
	"argus/internal/recorder"
	"argus/internal/roster"
	"argus/internal/server"
	"argus/internal/settings"
	"argus/internal/streams"
)

const (
	password    = "p4ss-w0rd-Secret"
	fakeModeEnv = "ARGUS_FAKE_ENGINE"
)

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
	mux.HandleFunc("/api/ws", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	})
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-stop
		os.Exit(0)
	}()
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func fakeEngine(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fake-go2rtc")
	body := fmt.Sprintf("#!/bin/sh\n%s=serve exec '%s' -test.run='^TestFakeEngineProcess$' -- \"$@\"\n", fakeModeEnv, self)
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

type uploader struct{}

func (uploader) Upload(context.Context, string, *os.File) error {
	return errors.New("not in this test")
}

// rig is the app's camera-dependent parts, wired as the app wires them, around a fake video engine and a fake home
// network 192.168.1.0/24 with the hub at .50 and the router at .1.
type rig struct {
	t       *testing.T
	state   string
	cfg     *config.Config
	list    *roster.Store
	choices *settings.Store
	track   *cameras.Tracker
	rec     *recorder.Recorder
	srv     *server.Server
	page    http.Handler
	history *events.Store
	uploads *cloud.Queue
	mgr     *camadmin.Manager
	vid     *engine.Holder
	log     logs

	home      atomic.Bool
	failStart atomic.Bool

	mu        sync.Mutex
	engines   []*engine.Engine
	started   [][]config.Camera
	fetched   []string
	tested    []string
	result    func(ip, expect string) camcheck.Result
	found     []onvif.Found
	searchErr error
	direct    []netip.Addr
}

func passing(ip, mac string) camcheck.Result {
	return camcheck.Result{Address: ip, OK: true, HardwareID: mac, Sharp: "H265", Small: "H264", Checks: []camcheck.Check{
		{Step: "reach", OK: true, Detail: camcheck.ReachOK},
		{Step: "signin", OK: true, Detail: camcheck.SignInOK},
		{Step: "video", OK: true, Detail: camcheck.VideoOK},
	}}
}

func failing(ip string) camcheck.Result {
	return camcheck.Result{Address: ip, Checks: []camcheck.Check{
		{Step: "reach", OK: true, Detail: camcheck.ReachOK},
		{Step: "signin", Detail: camcheck.SignInRefused},
		{Step: "video", Detail: camcheck.VideoSkipped},
	}}
}

var listedCameras = []config.Camera{
	{ID: "cam1", Name: "Patio", IP: "192.168.1.21", MAC: "02:00:5e:10:00:01"},
	{ID: "cam2", Name: "Cabin", IP: "192.168.1.22"},
	{ID: "cam3", Name: "Landing", IP: "192.168.1.23", MAC: "02:00:5e:10:00:03"},
}

func newRig(t *testing.T, listed []config.Camera) *rig {
	t.Helper()
	state, err := os.MkdirTemp("", "hca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(state, 0o700)
		_ = os.RemoveAll(state)
	})
	r := &rig{t: t, state: state}
	r.home.Store(true)
	r.result = func(ip, _ string) camcheck.Result { return passing(ip, "") }
	r.cfg = &config.Config{
		Cameras: slices.Clone(listed), Username: "viewer", Password: password, RTSPPort: 554, ONVIFPort: 80,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd", HomeGatewayIP: "192.168.1.1", Location: time.UTC,
	}
	recordings := filepath.Join(state, "recordings")
	seed, err := roster.Open(roster.Options{Path: filepath.Join(state, "cameras.json")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range listed {
		if err := seed.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	if r.list, err = roster.Open(roster.Options{Path: filepath.Join(state, "cameras.json"), Logf: r.log.logf,
		Taken: func(id string) bool {
			_, err := os.Lstat(filepath.Join(recordings, id))
			return err == nil
		}}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range listed {
		ids = append(ids, c.ID)
	}
	if r.choices, err = settings.Open(filepath.Join(state, "settings.json"), ids, []string{"log"}); err != nil {
		t.Fatal(err)
	}
	if r.history, err = events.Open(filepath.Join(state, "events.jsonl"), 1<<20, time.UTC); err != nil {
		t.Fatal(err)
	}
	if r.uploads, err = cloud.OpenQueueIn(filepath.Join(state, "cloud-queue.json"), recordings, uploader{}, r.log.logf); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	bin := fakeEngine(t)
	engineDir := filepath.Join(state, "e")
	if err := os.Mkdir(engineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	start := func(cams []config.Camera) (*engine.Engine, error) {
		if r.failStart.Load() {
			return nil, errors.New("the video engine would not start in this test")
		}
		eng, err := engine.Start(ctx, engine.Options{Bin: bin, Dir: engineDir, Streams: streams.Sources(r.cfg, cams),
			Secrets: []string{password}, Logf: r.log.logf})
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		r.engines = append(r.engines, eng)
		r.started = append(r.started, slices.Clone(cams))
		r.mu.Unlock()
		return eng, nil
	}
	guard := home{&r.home}
	r.track, err = cameras.NewTracker(cameras.Options{Config: r.cfg, Home: guard, Logf: r.log.logf, Start: start, Follow: true,
		Locate: func(context.Context) (map[string]string, error) {
			found := map[string]string{}
			for _, c := range r.track.Cameras() {
				found[cameras.Key(c)] = c.IP
			}
			return found, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := start(r.cfg.Cameras)
	if err != nil {
		t.Fatal(err)
	}
	r.vid = engine.NewHolder()
	r.vid.Use(first)

	r.rec, err = recorder.New(recorder.Options{Root: recordings, Cameras: r.cfg.Cameras, Location: time.UTC, Stream: "sd",
		Settings: r.choices.Get, AtHome: r.home.Load, Live: func(string) bool { return true },
		Fetch: func(_ context.Context, _ string, q url.Values) (io.ReadCloser, error) {
			r.mu.Lock()
			r.fetched = append(r.fetched, q.Get("src"))
			r.mu.Unlock()
			return nil, errors.New("no video in this test")
		},
		Logf: r.log.logf, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	recording := make(chan struct{})
	go func() {
		defer close(recording)
		r.rec.Run(ctx)
	}()

	none, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	devices, err := access.Open(filepath.Join(state, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.srv = server.New(r.cfg, first, none, devices, r.log.logf)
	r.track.Attach(r.srv, r.vid)
	r.mgr, err = camadmin.New(camadmin.Options{
		List: r.list,
		Home: r.home.Load,
		Rule: netguard.HomeRule{Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{{Prefix: netip.MustParsePrefix("192.168.1.0/24"), Self: netip.MustParseAddr("192.168.1.50")}}, nil
		}},
		Search: func(_ context.Context, local netip.Addr, direct []netip.Addr) ([]onvif.Found, error) {
			if local.String() != "192.168.1.50" {
				t.Errorf("the search went out from %s, not from the hub's own address on the home network", local)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.direct = slices.Clone(direct)
			return slices.Clone(r.found), r.searchErr
		},
		Test: func(_ context.Context, ip, expect string) camcheck.Result {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.tested = append(r.tested, ip+" "+expect)
			return r.result(ip, expect)
		},
		Tracker:  r.track,
		Settings: r.choices,
		Recorder: r.rec,
		Uploads:  r.uploads,
		Record: func(ev events.Event) {
			if _, err := r.history.Add(ev); err != nil {
				t.Error(err)
			}
		},
		Name: func(id string) string {
			for _, n := range settings.Effective(r.choices.Get(), r.track.Cameras()) {
				if n.ID == id {
					return n.Name
				}
			}
			return ""
		},
		Logf: r.log.logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.srv.Use(server.Parts{Statuses: r.track.Statuses, Settings: r.choices, Recorder: r.rec, Events: r.history, Cameras: r.mgr})
	r.page = r.srv.Handler(server.Site{Scheme: "http", Hosts: []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil }})
	t.Cleanup(func() {
		cancel()
		<-recording
		r.rec.Close()
		r.vid.Stop()
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, eng := range r.engines {
			<-eng.Done()
		}
	})
	return r
}

type home struct{ at *atomic.Bool }

func (h home) AtHome() bool { return h.at.Load() }

// runningEngines counts the fake engine processes that have not exited.
func (r *rig) runningEngines() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, eng := range r.engines {
		select {
		case <-eng.Done():
		default:
			n++
		}
	}
	return n
}

func (r *rig) starts() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.started)
}

func (r *rig) lastStarted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for _, c := range r.started[len(r.started)-1] {
		ids = append(ids, c.ID+"@"+c.IP)
	}
	return ids
}

func (r *rig) tests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.tested)
}

func (r *rig) asked(src string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, s := range r.fetched {
		if s == src {
			n++
		}
	}
	return n
}

func ids(cams []config.Camera) []string {
	var out []string
	for _, c := range cams {
		out = append(out, c.ID)
	}
	return out
}

// get asks the page, as an admin on this computer, and returns the status and the body.
func (r *rig) get(method, path string) (int, string) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	rec := httptest.NewRecorder()
	r.page.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (r *rig) served() []string {
	r.t.Helper()
	_, body := r.get("GET", "/api/cameras")
	var out struct {
		Cameras []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Address string `json:"address"`
			State   string `json:"state"`
		} `json:"cameras"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		r.t.Fatalf("GET /api/cameras: %v: %s", err, body)
	}
	var list []string
	for _, c := range out.Cameras {
		list = append(list, c.ID+" "+c.Name+" "+c.Address)
	}
	return list
}

func (r *rig) file() string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.state, "cameras.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *rig) kinds() []string {
	r.t.Helper()
	list, err := r.history.Query(events.Query{})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for i := len(list) - 1; i >= 0; i-- {
		out = append(out, string(list[i].Kind)+" "+list[i].Camera+" ("+list[i].CameraName+"): "+list[i].Detail)
	}
	return out
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// unchanged checks that a refused change left everything as it was: the file, the list in use, the engine.
func (r *rig) unchanged(what, file string, starts int) {
	r.t.Helper()
	if got := r.file(); got != file {
		r.t.Errorf("%s: the camera list file changed:\n%s", what, got)
	}
	if got := ids(r.track.Cameras()); !slices.Equal(got, ids(r.list.Cameras())) {
		r.t.Errorf("%s: the tracker has %v but the list has %v", what, got, ids(r.list.Cameras()))
	}
	if got := r.starts(); got != starts {
		r.t.Errorf("%s: %d engines were started, want %d", what, got, starts)
	}
	if n := r.runningEngines(); n != 1 {
		r.t.Errorf("%s: %d video engines are running, want exactly 1", what, n)
	}
}

func TestAddingACameraReachesEveryRunningPart(t *testing.T) {
	r := newRig(t, listedCameras)
	if _, err := r.choices.Apply([]byte(`{"recording":{"mode":"always"}}`)); err != nil {
		t.Fatal(err)
	}
	r.rec.Reconsider()
	waitFor(t, "the listed cameras to be recorded", func() bool { return r.asked("cam1_sd") > 0 && r.asked("cam3_sd") > 0 })
	r.result = func(ip, _ string) camcheck.Result { return passing(ip, "02:00:5e:10:00:09") }

	cam, res, err := r.mgr.Add(context.Background(), "192.168.1.30", "  Garage ", "Dad's phone")
	if err != nil {
		t.Fatal(err)
	}
	want := config.Camera{ID: "cam4", Name: "Garage", IP: "192.168.1.30", MAC: "02:00:5e:10:00:09"}
	if cam != want || !res.OK {
		t.Fatalf("added %+v (test %+v), want %+v", cam, res, want)
	}
	if got := r.tests(); !slices.Equal(got, []string{"192.168.1.30 "}) {
		t.Errorf("tests run: %q, want one of the new address with no camera expected", got)
	}
	if got := r.list.Cameras(); len(got) != 4 || got[3] != want {
		t.Errorf("the list holds %+v", got)
	}
	var saved struct {
		Next    int `json:"next"`
		Cameras []struct {
			ID, Name, Address, HardwareID string
		} `json:"cameras"`
	}
	if err := json.Unmarshal([]byte(r.file()), &saved); err != nil || saved.Next != 5 || len(saved.Cameras) != 4 ||
		saved.Cameras[3].ID != "cam4" || saved.Cameras[3].Address != "192.168.1.30" || saved.Cameras[3].HardwareID != "02:00:5e:10:00:09" {
		t.Errorf("the saved file: %v: %s", err, r.file())
	}
	if got := ids(r.track.Cameras()); !slices.Equal(got, []string{"cam1", "cam2", "cam3", "cam4"}) {
		t.Errorf("the tracker follows %v", got)
	}
	if got := r.lastStarted(); !slices.Equal(got, []string{"cam1@192.168.1.21", "cam2@192.168.1.22", "cam3@192.168.1.23", "cam4@192.168.1.30"}) {
		t.Errorf("the video engine now running was started for %v", got)
	}
	if n := r.runningEngines(); n != 1 {
		t.Errorf("%d video engines are running after the add, want exactly 1", n)
	}
	if r.vid.Current() == nil {
		t.Error("no video engine is in use")
	}
	select {
	case <-r.vid.Died():
		t.Error("swapping the video engine was reported as a crash")
	default:
	}
	if got := r.served(); len(got) != 4 || got[3] != "cam4 Garage 192.168.1.30" {
		t.Errorf("GET /api/cameras lists %q", got)
	}
	for _, st := range r.track.Statuses() {
		if st.ID == "cam4" && st.State != cameras.StateLive {
			t.Errorf("the new camera is %q once the add has answered, want live", st.State)
		}
	}
	if code, _ := r.get("GET", "/rtc/api/ws?src=cam4_hd"); code != 400 {
		t.Errorf("the new camera's stream: HTTP %d, want it known (400, a websocket is required)", code)
	}
	if got := r.choices.Get().Cameras["cam4"]; !got.Recording || got.MotionAlerts {
		t.Errorf("the new camera's switches: %+v, want the defaults", got)
	}
	if _, err := r.choices.Apply([]byte(`{"cameras":{"cam4":{"motionAlerts":true}}}`)); err != nil {
		t.Errorf("the new camera's switches cannot be changed: %v", err)
	}
	waitFor(t, "the new camera to be recorded", func() bool { return r.asked("cam4_sd") > 0 })
	if got := r.kinds(); len(got) != 1 || got[0] != "camera_added cam4 (Garage): Garage was added by Dad's phone" {
		t.Errorf("events: %q", got)
	}
	if !strings.Contains(r.log.all(), "camera Garage added at 192.168.1.30 by Dad's phone") {
		t.Errorf("the log does not say who added the camera:\n%s", r.log.all())
	}
	if strings.Contains(r.log.all(), password) || strings.Contains(r.file(), password) {
		t.Error("the camera password is in the log or the camera list file")
	}
}

func TestRemovingACameraDeletesOnlyItsOwnThings(t *testing.T) {
	r := newRig(t, listedCameras)
	recordings := filepath.Join(r.state, "recordings")
	write := func(rel string, size int) string {
		p := filepath.Join(recordings, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("cam3/2026-11-30/20261130T100000Z-60.mp4", 1000)
	write("cam3/2026-12-01/20261201T100000.000Z-60000ms.mp4", 2000)
	write("cam3/2026-12-01/.20261201T100100.000Z.mp4.part", 300)
	write("cam3/notes.txt", 40)
	kept := []string{
		write("cam1/2026-12-01/20261201T100000Z-60.mp4", 500),
		write("cam33/2026-12-01/20261201T100000Z-60.mp4", 600),
	}
	outside := filepath.Join(r.state, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	precious := filepath.Join(outside, "precious.txt")
	if err := os.WriteFile(precious, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, precious, filepath.Join(r.state, "settings.json"), filepath.Join(r.state, "cameras.json"))
	if err := os.Symlink(outside, filepath.Join(recordings, "cam3", "way-out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(precious, filepath.Join(recordings, "cam3", "2026-12-01", "linked.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.choices.Apply([]byte(`{"cameras":{"cam3":{"name":"Back door","motionAlerts":true}}}`)); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"cam3/2026-12-01/20261201T100000.000Z-60000ms.mp4", "cam3/2026-11-30/20261130T100000Z-60.mp4", "cam1/2026-12-01/20261201T100000Z-60.mp4"} {
		if err := r.uploads.Add(filepath.Join(recordings, rel), rel); err != nil {
			t.Fatal(err)
		}
	}
	r.home.Store(false)

	deleted, err := r.mgr.Remove(context.Background(), "cam3", "this computer")
	if err != nil {
		t.Fatalf("removing a camera while away from home: %v", err)
	}
	if deleted != 3340 {
		t.Errorf("deleted bytes = %d, want 3340 (the camera's own files, not what links point at)", deleted)
	}
	if _, err := os.Lstat(filepath.Join(recordings, "cam3")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the camera's recordings folder is still there: %v", err)
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was touched: %v", p, err)
		}
	}
	if data, _ := os.ReadFile(precious); string(data) != "keep me" {
		t.Errorf("a file outside the recordings, linked from the camera's folder, was changed: %q", data)
	}
	if got := ids(r.list.Cameras()); !slices.Equal(got, []string{"cam1", "cam2"}) {
		t.Errorf("the list holds %v", got)
	}
	if got := ids(r.track.Cameras()); !slices.Equal(got, []string{"cam1", "cam2"}) {
		t.Errorf("the tracker follows %v", got)
	}
	if got := r.lastStarted(); !slices.Equal(got, []string{"cam1@192.168.1.21", "cam2@192.168.1.22"}) {
		t.Errorf("the video engine now running was started for %v", got)
	}
	if n := r.runningEngines(); n != 1 {
		t.Errorf("%d video engines are running after the removal, want exactly 1", n)
	}
	if got := r.served(); len(got) != 2 {
		t.Errorf("GET /api/cameras still lists %q", got)
	}
	if code, _ := r.get("GET", "/rtc/api/ws?src=cam3_sd"); code != 404 {
		t.Errorf("the removed camera's stream: HTTP %d, want 404", code)
	}
	if _, ok := r.choices.Get().Cameras["cam3"]; ok {
		t.Error("the removed camera's switches are still in the settings")
	}
	if data, _ := os.ReadFile(filepath.Join(r.state, "settings.json")); strings.Contains(string(data), "cam3") || strings.Contains(string(data), "Back door") {
		t.Errorf("the saved settings still hold the removed camera: %s", data)
	}
	if n := r.uploads.Len(); n != 1 {
		t.Errorf("%d files wait for upload, want only the other camera's one", n)
	}
	if got := r.rec.UsedBytes("cam3"); got != 0 {
		t.Errorf("the recorder still counts %d bytes for the removed camera", got)
	}
	if st := r.rec.Status(); len(st.Cameras) != 2 {
		t.Errorf("the recorder still reports %d cameras", len(st.Cameras))
	}
	if got := r.kinds(); len(got) != 1 || got[0] != "camera_removed cam3 (Back door): Back door was removed by this computer" {
		t.Errorf("events: %q", got)
	}
	if got := r.list.NextID(); got != "cam4" {
		t.Errorf("the next camera would be %s, want cam4", got)
	}
	if len(r.tests()) != 0 {
		t.Errorf("removing a camera contacted one: %q", r.tests())
	}

	if _, err := r.mgr.Remove(context.Background(), "cam3", "this computer"); !errors.Is(err, camadmin.ErrUnknown) {
		t.Errorf("removing it again: %v, want unknown camera", err)
	}
	for _, id := range []string{"", "cam9", "../cam1", "cam1/../cam2", "outside", "..", "cam33"} {
		if _, err := r.mgr.Remove(context.Background(), id, "this computer"); !errors.Is(err, camadmin.ErrUnknown) {
			t.Errorf("removing %q: %v, want unknown camera", id, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("after refused removals %s was touched: %v", p, err)
		}
	}
}

func TestACameraThatFailsItsTestIsNotSaved(t *testing.T) {
	r := newRig(t, listedCameras)
	file, starts := r.file(), r.starts()
	r.result = func(ip, _ string) camcheck.Result { return failing(ip) }
	_, res, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer")
	var failed *camadmin.Failed
	if !errors.As(err, &failed) || failed.Error() != camcheck.SignInRefused || len(failed.Result.Checks) != 3 || res.OK {
		t.Fatalf("got %v (%+v), want the failed test with its three checks", err, res)
	}
	r.unchanged("a failed test", file, starts)
	if len(r.kinds()) != 0 {
		t.Errorf("events after a failed add: %q", r.kinds())
	}
	if _, ok := r.choices.Get().Cameras["cam4"]; ok {
		t.Error("the settings gained a camera that was not saved")
	}

	got, err := r.mgr.Test(context.Background(), "192.168.1.30")
	if err != nil || got.OK || len(got.Checks) != 3 {
		t.Errorf("a test that fails is still an answer: %+v, %v", got, err)
	}
	r.result = func(ip, _ string) camcheck.Result { return passing(ip, "") }
	if got, err := r.mgr.Test(context.Background(), "192.168.1.30"); err != nil || !got.OK {
		t.Errorf("test: %+v, %v", got, err)
	}
	r.unchanged("a test that passes", file, starts)
}

func TestAFailedChangeLeavesTheOldListRunning(t *testing.T) {
	r := newRig(t, listedCameras)
	file, starts := r.file(), r.starts()
	current := r.vid.Current()

	r.failStart.Store(true)
	if _, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer"); err == nil {
		t.Fatal("an add was reported done though the video engine did not start")
	}
	if _, err := r.mgr.Remove(context.Background(), "cam2", "this computer"); err == nil {
		t.Fatal("a removal was reported done though the video engine did not start")
	}
	if _, err := r.mgr.Move(context.Background(), "cam2", "192.168.1.40", "this computer"); err == nil {
		t.Fatal("an address change was reported done though the video engine did not start")
	}
	r.failStart.Store(false)
	r.unchanged("the engine not starting", file, starts)

	if os.Getuid() != 0 {
		if err := os.Chmod(r.state, 0o500); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer"); err == nil {
			t.Error("an add was reported done though the list could not be saved")
		}
		if _, err := r.mgr.Remove(context.Background(), "cam2", "this computer"); err == nil {
			t.Error("a removal was reported done though the list could not be saved")
		}
		if _, err := r.mgr.Move(context.Background(), "cam2", "192.168.1.40", "this computer"); err == nil {
			t.Error("an address change was reported done though the list could not be saved")
		}
		if err := os.Chmod(r.state, 0o700); err != nil {
			t.Fatal(err)
		}
		r.unchanged("the list not saving", file, starts+3)
	}

	if r.vid.Current() != current {
		t.Error("the video engine in use was replaced by a change that failed")
	}
	select {
	case <-current.Done():
		t.Error("the video engine in use was stopped by a change that failed")
	default:
	}
	if got := r.served(); len(got) != 3 || got[1] != "cam2 Cabin 192.168.1.22" {
		t.Errorf("GET /api/cameras after failed changes: %q", got)
	}
	if len(r.kinds()) != 0 {
		t.Errorf("events after failed changes: %q", r.kinds())
	}
	if got := ids(r.list.Cameras()); !slices.Equal(got, []string{"cam1", "cam2", "cam3"}) {
		t.Errorf("the list after failed changes: %v", got)
	}
	if _, err := os.Stat(filepath.Join(r.state, "recordings", "cam2")); err == nil {
		t.Error("a recordings folder appeared")
	}

	if _, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer"); err != nil {
		t.Errorf("after the trouble passed, adding does not work: %v", err)
	}
}

func TestRequestsRefusedBeforeAnyCameraIsContacted(t *testing.T) {
	r := newRig(t, listedCameras)
	file, starts := r.file(), r.starts()
	for name, tc := range map[string]struct {
		address, name string
		conflict      bool
	}{
		"the router":               {"192.168.1.1", "Garage", false},
		"the hub":                  {"192.168.1.50", "Garage", false},
		"broadcast":                {"192.168.1.255", "Garage", false},
		"another subnet":           {"192.168.2.30", "Garage", false},
		"a public address":         {"8.8.8.8", "Garage", false},
		"IPv6":                     {"2001:db8::30", "Garage", false},
		"a name":                   {"camera.local", "Garage", false},
		"a port":                   {"192.168.1.30:554", "Garage", false},
		"leading zeros":            {"192.168.01.30", "Garage", false},
		"spaces":                   {" 192.168.1.30", "Garage", false},
		"another camera's address": {"192.168.1.22", "Garage", true},
		"no name":                  {"192.168.1.30", "   ", false},
		"a name too long":          {"192.168.1.30", "A name of twenty-one!", false},
		"a name with a line break": {"192.168.1.30", "Gar\nage", false},
	} {
		_, _, err := r.mgr.Add(context.Background(), tc.address, tc.name, "this computer")
		var refused *camadmin.Refused
		if !errors.As(err, &refused) || refused.Conflict != tc.conflict || refused.Reason == "" {
			t.Errorf("%s: adding gave %v, want a refusal (conflict %v)", name, err, tc.conflict)
		}
		if tc.name != "Garage" {
			continue
		}
		if _, err := r.mgr.Test(context.Background(), tc.address); !errors.As(err, &refused) || refused.Conflict != tc.conflict {
			t.Errorf("%s: testing gave %v, want a refusal (conflict %v)", name, err, tc.conflict)
		}
		if _, err := r.mgr.Move(context.Background(), "cam1", tc.address, "this computer"); !errors.As(err, &refused) || refused.Conflict != tc.conflict {
			t.Errorf("%s: changing an address gave %v, want a refusal (conflict %v)", name, err, tc.conflict)
		}
	}
	if _, err := r.mgr.Move(context.Background(), "cam9", "192.168.1.30", "this computer"); !errors.Is(err, camadmin.ErrUnknown) {
		t.Errorf("changing the address of an unknown camera: %v", err)
	}
	if got := r.tests(); len(got) != 0 {
		t.Errorf("a camera was contacted for a refused request: %q", got)
	}
	r.unchanged("refused requests", file, starts)
}

func TestAwayFromHomeNothingIsSentToACamera(t *testing.T) {
	r := newRig(t, listedCameras)
	file, starts := r.file(), r.starts()
	r.found = []onvif.Found{{Address: "192.168.1.30", Label: "Cam"}}
	r.home.Store(false)
	if _, err := r.mgr.Search(context.Background()); !errors.Is(err, camadmin.ErrAway) {
		t.Errorf("search while away: %v", err)
	}
	if _, err := r.mgr.Test(context.Background(), "192.168.1.30"); !errors.Is(err, camadmin.ErrAway) {
		t.Errorf("test while away: %v", err)
	}
	if _, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer"); !errors.Is(err, camadmin.ErrAway) {
		t.Errorf("add while away: %v", err)
	}
	if _, err := r.mgr.Move(context.Background(), "cam1", "192.168.1.30", "this computer"); !errors.Is(err, camadmin.ErrAway) {
		t.Errorf("address change while away: %v", err)
	}
	if camadmin.ErrAway.Error() != "Argus is away from home, so it cannot reach the cameras" {
		t.Errorf("the away sentence is %q", camadmin.ErrAway)
	}
	if got := r.tests(); len(got) != 0 {
		t.Errorf("a camera was contacted while away: %q", got)
	}
	r.unchanged("requests while away", file, starts)

	r.home.Store(true)
	r.result = func(ip, _ string) camcheck.Result {
		r.home.Store(false)
		return passing(ip, "")
	}
	if _, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer"); !errors.Is(err, camadmin.ErrAway) {
		t.Errorf("leaving home during the test: %v, want the add refused", err)
	}
	r.unchanged("leaving home during the test", file, starts)
}

func TestSearchLeavesOutWhatACameraMayNotBe(t *testing.T) {
	r := newRig(t, listedCameras)
	r.found = []onvif.Found{
		{Address: "192.168.1.200", Label: "Zeta"},
		{Address: "192.168.1.30", Label: "IPC-2000"},
		{Address: "192.168.1.9", Label: ""},
		{Address: "192.168.1.30", Label: "again"},
		{Address: "192.168.1.22", Label: "already listed"},
		{Address: "192.168.1.1", Label: "the router"},
		{Address: "192.168.1.50", Label: "the hub"},
		{Address: "192.168.2.30", Label: "another network"},
		{Address: "8.8.8.8", Label: "outside"},
		{Address: "camera.local", Label: "a name"},
	}
	got, err := r.mgr.Search(context.Background())
	want := []camadmin.Found{{Address: "192.168.1.9", Label: ""}, {Address: "192.168.1.30", Label: "IPC-2000"}, {Address: "192.168.1.200", Label: "Zeta"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("found %+v, %v; want %+v, sorted by address", got, err, want)
	}
	data, _ := json.Marshal(got)
	if string(data) != `[{"address":"192.168.1.9","label":""},{"address":"192.168.1.30","label":"IPC-2000"},{"address":"192.168.1.200","label":"Zeta"}]` {
		t.Errorf("as JSON: %s", data)
	}
	asked := map[string]bool{}
	for _, addr := range r.direct {
		asked[addr.String()] = true
	}
	if len(r.direct) != 249 || len(asked) != 249 {
		t.Errorf("%d addresses were asked directly (%d different), want the 249 a new camera could have", len(r.direct), len(asked))
	}
	for _, addr := range []string{"192.168.1.2", "192.168.1.30", "192.168.1.254"} {
		if !asked[addr] {
			t.Errorf("%s was not asked directly, though a camera that no longer hears the network-wide search could be there", addr)
		}
	}
	for what, addr := range map[string]string{"the router": "192.168.1.1", "the hub": "192.168.1.50", "the network's own address": "192.168.1.0",
		"the broadcast address": "192.168.1.255", "a listed camera": "192.168.1.21", "another listed camera": "192.168.1.23", "another network": "192.168.2.30"} {
		if asked[addr] {
			t.Errorf("%s (%s) was asked directly", what, addr)
		}
	}

	r.found = nil
	if got, err := r.mgr.Search(context.Background()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("nothing found: %#v, %v; want an empty list", got, err)
	}
	if len(r.tests()) != 0 {
		t.Errorf("a search sent the sign-in: %q", r.tests())
	}

	r.searchErr = errors.New("sendto: network is unreachable, password " + password)
	if got, err := r.mgr.Search(context.Background()); !errors.Is(err, camadmin.ErrSearch) || got != nil {
		t.Errorf("a search that could not be sent: %#v, %v; want it said plainly", got, err)
	}
	if code, body := r.get("POST", "/api/cameras/search"); code != 502 || strings.Contains(body, "sendto") || strings.Contains(body, password) {
		t.Errorf("a search that could not be sent, through the page: HTTP %d %s", code, body)
	}
}

func TestTheLimitAndCamerasAlreadyListed(t *testing.T) {
	var many []config.Camera
	for i := 1; i <= roster.MaxCameras; i++ {
		many = append(many, config.Camera{ID: fmt.Sprintf("cam%d", i), Name: fmt.Sprintf("Camera %d", i), IP: fmt.Sprintf("192.168.1.%d", 100+i)})
	}
	full := newRig(t, many)
	file, starts := full.file(), full.starts()
	_, _, err := full.mgr.Add(context.Background(), "192.168.1.30", "One more", "this computer")
	if !errors.Is(err, camadmin.ErrFull) || err.Error() != "there are already 16 cameras" {
		t.Errorf("a seventeenth camera: %v", err)
	}
	if len(full.tests()) != 0 {
		t.Error("a camera was tested though the list is full")
	}
	full.unchanged("a full list", file, starts)

	r := newRig(t, listedCameras)
	file, starts = r.file(), r.starts()
	r.result = func(ip, _ string) camcheck.Result { return passing(ip, "02:00:5e:10:00:03") }
	_, _, err = r.mgr.Add(context.Background(), "192.168.1.30", "Landing again", "this computer")
	var refused *camadmin.Refused
	if !errors.As(err, &refused) || !refused.Conflict || !strings.Contains(refused.Reason, "already in the list, as Landing") {
		t.Errorf("a camera already listed, found at a new address: %v", err)
	}
	r.unchanged("a camera already listed", file, starts)
}

func TestChangingAnAddressByHand(t *testing.T) {
	r := newRig(t, listedCameras)
	r.result = func(ip, expect string) camcheck.Result { return passing(ip, expect) }
	res, err := r.mgr.Move(context.Background(), "cam1", "192.168.1.41", "Mum's tablet")
	if err != nil || !res.OK {
		t.Fatalf("move: %+v, %v", res, err)
	}
	if got := r.tests(); !slices.Equal(got, []string{"192.168.1.41 02:00:5e:10:00:01"}) {
		t.Errorf("tests run: %q, want the new address tested as that same camera", got)
	}
	if got := r.list.Cameras()[0]; got.IP != "192.168.1.41" || got.MAC != "02:00:5e:10:00:01" || got.Name != "Patio" {
		t.Errorf("the list holds %+v", got)
	}
	if got := r.lastStarted(); got[0] != "cam1@192.168.1.41" || len(got) != 3 {
		t.Errorf("the video engine now running was started for %v", got)
	}
	if got := r.served(); got[0] != "cam1 Patio 192.168.1.41" {
		t.Errorf("GET /api/cameras: %q", got)
	}
	if n := r.runningEngines(); n != 1 {
		t.Errorf("%d video engines are running, want exactly 1", n)
	}
	if got := r.kinds(); len(got) != 1 || got[0] != "camera_changed cam1 (Patio): the address of Patio was changed by Mum's tablet" {
		t.Errorf("events: %q", got)
	}

	file, starts := r.file(), r.starts()
	r.result = func(ip, _ string) camcheck.Result {
		res := failing(ip)
		res.Checks[1].Detail = camcheck.WrongCamera
		return res
	}
	_, err = r.mgr.Move(context.Background(), "cam3", "192.168.1.42", "this computer")
	var failed *camadmin.Failed
	if !errors.As(err, &failed) || failed.Error() != camcheck.WrongCamera {
		t.Errorf("another camera at the new address: %v", err)
	}
	r.unchanged("another camera at the new address", file, starts)

	r.result = func(ip, expect string) camcheck.Result { return passing(ip, expect) }
	if _, err := r.mgr.Move(context.Background(), "cam1", "192.168.1.41", "this computer"); err != nil {
		t.Errorf("the address it already has: %v", err)
	}
	r.unchanged("the address it already has", file, starts)
	if got := r.kinds(); len(got) != 1 {
		t.Errorf("events after a change that changed nothing: %q", got)
	}

	if _, err := r.mgr.Move(context.Background(), "cam2", "192.168.1.43", "this computer"); err != nil {
		t.Fatal(err)
	}
	if got := r.tests(); got[len(got)-1] != "192.168.1.43 " {
		t.Errorf("a camera with no hardware ID was tested as %q", got[len(got)-1])
	}
	if got := r.list.Cameras()[1]; got.IP != "192.168.1.43" || got.MAC != "" {
		t.Errorf("the list holds %+v", got)
	}
}

func TestZeroCamerasThenTheFirstOne(t *testing.T) {
	r := newRig(t, nil)
	if got := r.served(); len(got) != 0 {
		t.Fatalf("GET /api/cameras with no cameras: %q", got)
	}
	if _, body := r.get("GET", "/api/cameras"); !strings.Contains(body, `"cameras":[]`) {
		t.Errorf("the empty list is not an empty array: %s", body)
	}
	cam, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "First", "this computer")
	if err != nil || cam.ID != "cam1" {
		t.Fatalf("the first camera: %+v, %v", cam, err)
	}
	if got := r.served(); !slices.Equal(got, []string{"cam1 First 192.168.1.30"}) {
		t.Errorf("GET /api/cameras: %q", got)
	}
	if _, err := r.mgr.Remove(context.Background(), "cam1", "this computer"); err != nil {
		t.Fatal(err)
	}
	if got := r.served(); len(got) != 0 || r.runningEngines() != 1 {
		t.Errorf("after removing the only camera: %q, %d engines", got, r.runningEngines())
	}
	cam, _, err = r.mgr.Add(context.Background(), "192.168.1.30", "Second", "this computer")
	if err != nil || cam.ID != "cam2" {
		t.Errorf("the next camera: %+v, %v; want cam2, an id is never used twice", cam, err)
	}
}

func TestManyChangesLeaveOneEngineAndNoStrayWork(t *testing.T) {
	r := newRig(t, listedCameras)
	runtime.GC()
	before := runtime.NumGoroutine()
	for i := 0; i < 6; i++ {
		cam, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer")
		if err != nil {
			t.Fatal(err)
		}
		if n := r.runningEngines(); n != 1 {
			t.Fatalf("round %d: %d video engines running after an add", i, n)
		}
		if _, err := r.mgr.Remove(context.Background(), cam.ID, "this computer"); err != nil {
			t.Fatal(err)
		}
		if n := r.runningEngines(); n != 1 {
			t.Fatalf("round %d: %d video engines running after a removal", i, n)
		}
	}
	if got := r.list.NextID(); got != "cam10" {
		t.Errorf("after six cameras came and went the next would be %s, want cam10", got)
	}
	var after int
	waitFor(t, "work started by the changes to finish", func() bool {
		runtime.GC()
		after = runtime.NumGoroutine()
		return after <= before+2
	})
	if left, _ := os.ReadDir(filepath.Join(r.state, "e")); len(left) != 1 {
		t.Errorf("%d engine folders are left, want only the running engine's", len(left))
	}
	if strings.Contains(r.log.all(), password) {
		t.Error("the camera password is in the log")
	}
}

func TestChangesFromSeveralDevicesAtOnce(t *testing.T) {
	r := newRig(t, listedCameras)
	var wg sync.WaitGroup
	results := make([]error, 6)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, results[i] = r.mgr.Add(context.Background(), fmt.Sprintf("192.168.1.%d", 30+i%2), fmt.Sprintf("Cam %d", i), "a device")
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			r.track.Search(context.Background())
		}
	}()
	wg.Wait()
	added := 0
	for _, err := range results {
		var refused *camadmin.Refused
		switch {
		case err == nil:
			added++
		case errors.As(err, &refused) && refused.Conflict:
		default:
			t.Errorf("an add at the same time as others: %v", err)
		}
	}
	if added != 2 {
		t.Errorf("%d cameras were added at two addresses, want 2", added)
	}
	list := r.list.Cameras()
	if len(list) != 5 || list[3].ID != "cam4" || list[4].ID != "cam5" || list[3].IP == list[4].IP {
		t.Errorf("the list holds %+v", list)
	}
	if got := ids(r.track.Cameras()); !slices.Equal(got, ids(list)) {
		t.Errorf("the tracker follows %v, the list holds %v", got, ids(list))
	}
	if n := r.runningEngines(); n != 1 {
		t.Errorf("%d video engines are running, want exactly 1", n)
	}
	if got := r.served(); len(got) != 5 {
		t.Errorf("GET /api/cameras lists %q", got)
	}
}

// liveWriter is the far end of one live video request: it reports the status the page was answered with.
type liveWriter struct {
	header http.Header
	status chan int
	once   sync.Once
}

func (w *liveWriter) Header() http.Header { return w.header }

func (w *liveWriter) WriteHeader(code int) { w.once.Do(func() { w.status <- code }) }

func (w *liveWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return len(p), nil
}

func (w *liveWriter) Flush() {}

// watch opens live video of src from this computer and returns the status it was answered with. A video that
// opened (200) stays open until stop is called.
func (r *rig) watch(src string) (status int, stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/rtc/api/ws?src="+src, nil).WithContext(ctx)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	w := &liveWriter{header: http.Header{}, status: make(chan int, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.page.ServeHTTP(w, req)
		w.WriteHeader(http.StatusOK)
	}()
	stop = func() {
		cancel()
		<-done
	}
	select {
	case status = <-w.status:
	case <-time.After(10 * time.Second):
		stop()
		r.t.Fatalf("live video of %s was not answered", src)
	}
	return status, stop
}

// liveRoom opens live videos from this computer until one is refused, closes them all again, and returns how
// many opened.
func (r *rig) liveRoom() int {
	r.t.Helper()
	list := r.track.Cameras()
	var open []func()
	defer func() {
		for _, c := range open {
			c()
		}
	}()
	for len(open) < 40 {
		status, stop := r.watch(streams.SD(list[len(open)%len(list)].ID))
		switch status {
		case http.StatusOK:
			open = append(open, stop)
		case http.StatusTooManyRequests:
			stop()
			return len(open)
		default:
			stop()
			r.t.Fatalf("live video number %d: HTTP %d", len(open)+1, status)
		}
	}
	r.t.Fatal("40 live videos opened on one device and none was refused")
	return 0
}

func TestTheLivePictureLimitFollowsTheCameraList(t *testing.T) {
	for cams, want := range map[int]int{3: 8, 9: 13, 16: 20} {
		var listed []config.Camera
		for i := 1; i <= cams; i++ {
			listed = append(listed, config.Camera{ID: fmt.Sprintf("cam%d", i), Name: fmt.Sprintf("Camera %d", i), IP: fmt.Sprintf("192.168.1.%d", 100+i)})
		}
		r := newRig(t, listed)
		go r.srv.Watch(t.Context())
		waitFor(t, "the server to see that it is at home", func() bool {
			status, stop := r.watch("cam1_sd")
			stop()
			return status == http.StatusOK
		})
		if got := r.liveRoom(); got != want {
			t.Errorf("with %d cameras one device could open %d live videos, want %d", cams, got, want)
		}
		if got := server.LiveLimit(cams); got != want {
			t.Errorf("LiveLimit(%d) = %d, want %d", cams, got, want)
		}
		if cams != 9 {
			continue
		}

		starts := r.starts()
		added, _, err := r.mgr.Add(context.Background(), "192.168.1.30", "Garage", "this computer")
		if err != nil {
			t.Fatal(err)
		}
		if got := r.liveRoom(); got != 14 {
			t.Errorf("after a tenth camera was added one device could open %d live videos, want 14", got)
		}
		if status, stop := r.watch(streams.HD(added.ID)); status != http.StatusOK {
			t.Errorf("live video of the camera just added: HTTP %d", status)
		} else {
			stop()
		}
		if _, err := r.mgr.Remove(context.Background(), added.ID, "this computer"); err != nil {
			t.Fatal(err)
		}
		if got := r.liveRoom(); got != 13 {
			t.Errorf("after that camera was removed one device could open %d live videos, want 13", got)
		}
		if got := r.starts(); got != starts+2 {
			t.Errorf("%d video engines were started for one add and one removal, want 2", got-starts)
		}
		if n := r.runningEngines(); n != 1 {
			t.Errorf("%d video engines are running, want exactly 1", n)
		}
	}
}

func TestNewNeedsItsParts(t *testing.T) {
	r := newRig(t, nil)
	full := camadmin.Options{List: r.list, Home: r.home.Load, Tracker: r.track, Logf: r.log.logf,
		Test: func(context.Context, string, string) camcheck.Result { return camcheck.Result{} }}
	if _, err := camadmin.New(full); err != nil {
		t.Fatalf("complete options refused: %v", err)
	}
	for name, strip := range map[string]func(*camadmin.Options){
		"the list":    func(o *camadmin.Options) { o.List = nil },
		"home":        func(o *camadmin.Options) { o.Home = nil },
		"the test":    func(o *camadmin.Options) { o.Test = nil },
		"the tracker": func(o *camadmin.Options) { o.Tracker = nil },
		"the log":     func(o *camadmin.Options) { o.Logf = nil },
	} {
		opt := full
		strip(&opt)
		if _, err := camadmin.New(opt); err == nil {
			t.Errorf("options without %s were accepted", name)
		}
	}
}
