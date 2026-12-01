package server_test

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"argus/internal/access"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/netguard"
	"argus/internal/server"
)

const remoteHost = "argus.example.ts.net"

type harness struct {
	t      *testing.T
	local  http.Handler
	remote http.Handler
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAt(t, filepath.Join(t.TempDir(), "devices.json"))
}

func newHarnessAt(t *testing.T, devicesPath string) *harness {
	t.Helper()
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Test", IP: "192.0.2.1"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd",
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(devicesPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(cfg, &engine.Engine{}, guard, store, func(string, ...any) {})
	return &harness{
		t: t,
		local: srv.Handler(server.Site{
			Scheme:   "http",
			Hosts:    []string{"127.0.0.1:8080"},
			Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
		}),
		remote: srv.Handler(server.Site{
			Scheme: "https",
			Hosts:  []string{remoteHost},
			Identify: func(r *http.Request) (server.Caller, error) {
				id := r.Header.Get("X-Test-Device")
				return server.Caller{DeviceID: id, DeviceName: id + "-name", User: "owner@example.com"}, nil
			},
		}),
	}
}

func (h *harness) do(handler http.Handler, method, host, origin, device, path, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if device != "" {
		req.Header.Set("X-Test-Device", device)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func (h *harness) asDevice(device, method, path, body string) int {
	return h.do(h.remote, method, remoteHost, "https://"+remoteHost, device, path, body).Code
}

func (h *harness) asLocal(method, path, body string) int {
	return h.do(h.local, method, "127.0.0.1:8080", "http://127.0.0.1:8080", "", path, body).Code
}

func (h *harness) role(device string) string {
	rec := h.do(h.remote, "GET", remoteHost, "", device, "/api/me", "")
	var out struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Role
}

func (h *harness) want(got, want int, what string) {
	h.t.Helper()
	if got != want {
		h.t.Errorf("%s: got HTTP %d, want %d", what, got, want)
	}
}

func TestUnknownDeviceWaitsForApproval(t *testing.T) {
	h := newHarness(t)
	if got := h.role("phone"); got != "pending" {
		t.Fatalf("new device role = %q, want pending", got)
	}
	h.want(h.asDevice("phone", "GET", "/api/cameras", ""), 403, "pending device lists cameras")
	h.want(h.asDevice("phone", "GET", "/rtc/video-rtc.js", ""), 403, "pending device loads the player")
	h.want(h.asDevice("phone", "GET", "/rtc/api/ws?src=cam1_sd", ""), 403, "pending device opens video")
	h.want(h.asDevice("phone", "POST", "/api/cameras/cam1/ptz", `{"direction":"left"}`), 403, "pending device moves a camera")
	h.want(h.asDevice("phone", "GET", "/api/devices", ""), 403, "pending device lists devices")
	h.want(h.asDevice("phone", "POST", "/api/devices/phone/role", `{"role":"admin"}`), 403, "pending device promotes itself")
	h.want(h.asDevice("phone", "GET", "/", ""), 200, "pending device loads the waiting page")
}

func TestViewerCanWatchButNotManage(t *testing.T) {
	h := newHarness(t)
	h.role("phone")
	h.want(h.asLocal("POST", "/api/devices/phone/role", `{"role":"viewer"}`), 200, "local admin approves viewer")

	if got := h.role("phone"); got != "viewer" {
		t.Fatalf("role = %q, want viewer", got)
	}
	h.want(h.asDevice("phone", "GET", "/api/cameras", ""), 200, "viewer lists cameras")
	h.want(h.asDevice("phone", "GET", "/api/devices", ""), 403, "viewer lists devices")
	h.want(h.asDevice("phone", "POST", "/api/devices/phone/role", `{"role":"admin"}`), 403, "viewer promotes itself")
	h.want(h.asDevice("phone", "POST", "/api/devices/tv/role", `{"role":"viewer"}`), 403, "viewer approves another device")
	h.want(h.asDevice("phone", "DELETE", "/api/devices/phone", ""), 403, "viewer removes a device")
}

func TestAdminDeviceManagesOthersButNotItself(t *testing.T) {
	h := newHarness(t)
	h.role("owner")
	h.role("tv")
	h.want(h.asLocal("POST", "/api/devices/owner/role", `{"role":"admin"}`), 200, "local admin promotes owner device")

	h.want(h.asDevice("owner", "GET", "/api/devices", ""), 200, "admin lists devices")
	h.want(h.asDevice("owner", "POST", "/api/devices/tv/role", `{"role":"viewer"}`), 200, "admin approves tv")
	h.want(h.asDevice("owner", "POST", "/api/devices/owner/role", `{"role":"viewer"}`), 400, "admin changes its own role")
	h.want(h.asDevice("owner", "DELETE", "/api/devices/owner", ""), 400, "admin removes itself")
	h.want(h.asDevice("owner", "POST", "/api/devices/tv/role", `{"role":"owner"}`), 400, "admin sets an unknown role")
	h.want(h.asDevice("owner", "POST", "/api/devices/nobody/role", `{"role":"viewer"}`), 404, "admin approves an unknown device")
}

func (h *harness) refused(device, method, path, body, what string) {
	h.t.Helper()
	rec := h.do(h.remote, method, remoteHost, "https://"+remoteHost, device, path, body)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "only be changed on the hub") {
		h.t.Errorf("%s: %d %s, want 403 saying it can only be changed on the hub", what, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
}

func (h *harness) listed() map[string]map[string]any {
	h.t.Helper()
	rec := h.do(h.local, "GET", "127.0.0.1:8080", "", "", "/api/devices", "")
	var out struct {
		Devices []map[string]any `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("device list: %d %s", rec.Code, rec.Body.String())
	}
	byID := map[string]map[string]any{}
	for _, d := range out.Devices {
		byID[fmt.Sprint(d["id"])] = d
	}
	return byID
}

func TestAdminsCannotLowerBlockOrForgetAdminsFromBeforeThem(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"owner", "aunt", "cousin", "tv"} {
		h.role(id)
	}
	h.want(h.asLocal("POST", "/api/devices/owner/role", `{"role":"admin"}`), 200, "the hub makes owner an admin")
	h.want(h.asDevice("owner", "POST", "/api/devices/aunt/role", `{"role":"admin"}`), 200, "owner makes aunt an admin")
	h.want(h.asDevice("aunt", "POST", "/api/devices/cousin/role", `{"role":"admin"}`), 200, "aunt makes cousin an admin")
	h.want(h.asDevice("cousin", "POST", "/api/devices/tv/role", `{"role":"viewer"}`), 200, "the newest admin approves a viewer")

	for _, role := range []string{"viewer", "blocked", "pending"} {
		h.refused("aunt", "POST", "/api/devices/owner/role", `{"role":"`+role+`"}`, "aunt sets owner to "+role)
		h.refused("cousin", "POST", "/api/devices/owner/role", `{"role":"`+role+`"}`, "cousin sets owner to "+role)
		h.refused("cousin", "POST", "/api/devices/aunt/role", `{"role":"`+role+`"}`, "cousin sets aunt to "+role)
	}
	h.refused("aunt", "DELETE", "/api/devices/owner", "", "aunt forgets owner")
	h.refused("cousin", "DELETE", "/api/devices/aunt", "", "cousin forgets aunt")
	list := h.listed()
	for _, id := range []string{"owner", "aunt", "cousin"} {
		if list[id]["role"] != "admin" || list[id]["adminSince"] == nil {
			t.Fatalf("%s after the refused requests: %v, want an admin with the time it became one", id, list[id])
		}
	}
	if list["tv"]["adminSince"] != nil {
		t.Errorf("a viewer is listed with an admin time: %v", list["tv"])
	}
	if got := h.role("owner"); got != "admin" {
		t.Fatalf("owner is now %q", got)
	}

	h.want(h.asDevice("cousin", "POST", "/api/devices/tv/role", `{"role":"blocked"}`), 200, "the newest admin blocks a viewer")
	h.want(h.asDevice("cousin", "DELETE", "/api/devices/tv", ""), 200, "the newest admin forgets a blocked device")
	h.want(h.asDevice("owner", "POST", "/api/devices/aunt/role", `{"role":"viewer"}`), 200, "owner lowers aunt")
	h.want(h.asDevice("aunt", "POST", "/api/devices/cousin/role", `{"role":"viewer"}`), 403, "aunt, now a viewer, lowers cousin")
	h.want(h.asDevice("owner", "DELETE", "/api/devices/cousin", ""), 200, "owner forgets cousin")

	h.want(h.asLocal("POST", "/api/devices/owner/role", `{"role":"viewer"}`), 200, "the hub's own page lowers the first admin")
	h.want(h.asLocal("POST", "/api/devices/owner/role", `{"role":"admin"}`), 200, "and makes it an admin again")
	h.want(h.asLocal("DELETE", "/api/devices/owner", ""), 200, "the hub's own page forgets the first admin")
}

func TestAdminsInAnOldDeviceListAreProtectedFromNewerOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	old := `[
	{"id":"owner","name":"owner-name","user":"owner@example.com","role":"admin","firstSeen":"2026-01-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"},
	{"id":"papa","name":"papa-name","user":"owner@example.com","role":"admin","firstSeen":"2026-02-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"},
	{"id":"tv","name":"tv-name","user":"owner@example.com","role":"viewer","firstSeen":"2026-03-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"}]`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarnessAt(t, path)
	if list := h.listed(); list["owner"]["role"] != "admin" || list["owner"]["adminSince"] != nil || list["papa"]["adminSince"] != nil {
		t.Fatalf("the old list as read: %v", list)
	}
	h.refused("owner", "POST", "/api/devices/papa/role", `{"role":"viewer"}`, "one old admin lowers another")
	h.refused("papa", "DELETE", "/api/devices/owner", "", "one old admin forgets another")
	h.want(h.asDevice("papa", "POST", "/api/devices/tv/role", `{"role":"admin"}`), 200, "an old admin makes a new one")
	h.refused("tv", "POST", "/api/devices/owner/role", `{"role":"blocked"}`, "the new admin blocks an old one")
	h.refused("tv", "POST", "/api/devices/papa/role", `{"role":"viewer"}`, "the new admin lowers an old one")
	h.refused("tv", "DELETE", "/api/devices/papa", "", "the new admin forgets an old one")
	h.want(h.asDevice("owner", "POST", "/api/devices/tv/role", `{"role":"viewer"}`), 200, "an old admin lowers the new one")
	list := h.listed()
	if list["owner"]["role"] != "admin" || list["papa"]["role"] != "admin" || list["tv"]["role"] != "viewer" || list["tv"]["adminSince"] != nil {
		t.Errorf("the list afterwards: %v", list)
	}
	h.want(h.asLocal("POST", "/api/devices/papa/role", `{"role":"viewer"}`), 200, "the hub's own page lowers an old admin")
}

func TestBlockedAndForgottenDevices(t *testing.T) {
	h := newHarness(t)
	h.role("tv")
	h.want(h.asLocal("POST", "/api/devices/tv/role", `{"role":"viewer"}`), 200, "approve tv")
	h.want(h.asLocal("POST", "/api/devices/tv/role", `{"role":"blocked"}`), 200, "block tv")
	h.want(h.asDevice("tv", "GET", "/api/me", ""), 200, "blocked device asks who it is")
	if got := h.role("tv"); got != "blocked" {
		t.Errorf("blocked device's own role = %q", got)
	}
	h.want(h.asDevice("tv", "GET", "/", ""), 200, "blocked device loads the page shell")
	h.want(h.asDevice("tv", "GET", "/rtc/video-rtc.js", ""), 403, "blocked device loads the player")
	h.want(h.asDevice("tv", "POST", "/api/me", "{}"), 403, "blocked device posts")
	h.want(h.asDevice("tv", "GET", "/api/events", ""), 403, "blocked device reads events")
	h.want(h.asDevice("tv", "GET", "/api/cameras", ""), 403, "blocked device lists cameras")

	h.want(h.asLocal("DELETE", "/api/devices/tv", ""), 200, "forget tv")
	if got := h.role("tv"); got != "pending" {
		t.Fatalf("forgotten device came back as %q, want pending", got)
	}
}

func TestRequestChecks(t *testing.T) {
	h := newHarness(t)
	h.role("owner")
	h.want(h.asLocal("POST", "/api/devices/owner/role", `{"role":"admin"}`), 200, "promote owner")

	wrongHost := h.do(h.remote, "GET", "evil.example", "", "owner", "/api/cameras", "")
	h.want(wrongHost.Code, 421, "request with a foreign host name")

	byAddress := h.do(h.remote, "GET", "198.51.100.1", "", "owner", "/api/cameras", "")
	h.want(byAddress.Code, 421, "request by raw address")

	crossSite := h.do(h.remote, "POST", remoteHost, "https://evil.example", "owner", "/api/devices/tv/role", `{"role":"admin"}`)
	h.want(crossSite.Code, 403, "cross-site change request")

	noOrigin := h.do(h.remote, "POST", remoteHost, "", "owner", "/api/devices/tv/role", `{"role":"admin"}`)
	h.want(noOrigin.Code, 403, "change request with no origin")

	localOnRemoteName := h.do(h.local, "GET", remoteHost, "", "", "/api/devices", "")
	h.want(localOnRemoteName.Code, 421, "local console reached under the remote name")

	for _, path := range []string{"/rtc/api/streams", "/rtc/api/config", "/rtc/api/exit", "/rtc/", "/rtc/stream.html", "/rtc/links.html"} {
		h.want(h.asDevice("owner", "GET", path, ""), 404, "engine admin path "+path)
	}
}

func TestDeviceListSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	store, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Seen("tv", "Living room TV", "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}

	again, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	dev, isNew, err := again.Seen("tv", "Living room TV", "owner@example.com")
	if err != nil || isNew || dev.Role != access.Viewer {
		t.Fatalf("after reopen: role=%q new=%v err=%v, want viewer/false/nil", dev.Role, isNew, err)
	}
}

func fakePTZCamera(t *testing.T) (host string, port int, calls *atomic.Int32) {
	t.Helper()
	calls = &atomic.Int32{}
	cam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/onvif/media_service" {
			_, _ = w.Write([]byte(`<trt:GetProfilesResponse><trt:Profiles token="main"/></trt:GetProfilesResponse>`))
			return
		}
		_, _ = w.Write([]byte(`<ok/>`))
	}))
	t.Cleanup(cam.Close)
	h, p, err := net.SplitHostPort(strings.TrimPrefix(cam.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return h, n, calls
}

func ptzPage(t *testing.T, enabled bool) (http.Handler, *atomic.Int32) {
	t.Helper()
	host, port, calls := fakePTZCamera(t)
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Test", IP: host}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: port,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd", PTZEnabled: enabled,
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(cfg, &engine.Engine{}, guard, store, func(string, ...any) {})
	go srv.Watch(t.Context())
	page := srv.Handler(server.Site{
		Scheme:   "http",
		Hosts:    []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
	})
	deadline := time.Now().Add(2 * time.Second)
	for !listCameras(t, page).AtHome {
		if time.Now().After(deadline) {
			t.Fatal("the server never reported being on the home network")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return page, calls
}

type cameraList struct {
	AtHome     bool `json:"atHome"`
	PTZEnabled bool `json:"ptzEnabled"`
}

func listCameras(t *testing.T, page http.Handler) cameraList {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/cameras", nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, req)
	var out cameraList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("camera list: %v", err)
	}
	return out
}

func move(page http.Handler, direction string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/cameras/cam1/ptz", strings.NewReader(`{"direction":"`+direction+`"}`))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, req)
	return rec
}

func TestMovingSwitchedOff(t *testing.T) {
	page, calls := ptzPage(t, false)
	if listCameras(t, page).PTZEnabled {
		t.Error("camera list says moving is on while PTZ_ENABLED is false")
	}
	for _, direction := range []string{"left", "up", "nowhere"} {
		rec := move(page, direction)
		if rec.Code != http.StatusForbidden {
			t.Errorf("move %s: got HTTP %d, want 403", direction, rec.Code)
		}
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Error != server.PTZSwitchedOff {
			t.Errorf("move %s: error %q, want %q", direction, out.Error, server.PTZSwitchedOff)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the camera was contacted %d times while moving is switched off", n)
	}
}

func TestMovingSwitchedOn(t *testing.T) {
	page, calls := ptzPage(t, true)
	if !listCameras(t, page).PTZEnabled {
		t.Error("camera list says moving is off while PTZ_ENABLED is true")
	}
	if rec := move(page, "left"); rec.Code != http.StatusOK {
		t.Fatalf("move left: got HTTP %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("the fake camera got %d calls, want 3 (profile, move, stop)", n)
	}
}

func TestOutsideDeviceListChangeIsObeyed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	store, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Test", IP: "192.0.2.1"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd",
	}
	var mu sync.Mutex
	var logged []string
	logf := func(format string, args ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	srv := server.New(cfg, &engine.Engine{}, guard, store, logf)
	go srv.Watch(t.Context())
	page := srv.Handler(server.Site{
		Scheme: "https",
		Hosts:  []string{remoteHost},
		Identify: func(r *http.Request) (server.Caller, error) {
			return server.Caller{DeviceID: "tv", DeviceName: "TV", User: "owner@example.com"}, nil
		},
	})
	cameras := func() int {
		req := httptest.NewRequest("GET", "/api/cameras", nil)
		req.Host = remoteHost
		rec := httptest.NewRecorder()
		page.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := cameras(); got != 403 {
		t.Fatalf("new device: HTTP %d, want 403", got)
	}

	outside, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := outside.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 200*time.Millisecond)
	if got := cameras(); got != 200 {
		t.Fatalf("after approval from outside: HTTP %d, want 200", got)
	}

	if err := outside.SetRole("tv", access.Blocked); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 200*time.Millisecond)
	if got := cameras(); got != 403 {
		t.Fatalf("after blocking from outside: HTTP %d, want 403", got)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		found := slices.ContainsFunc(logged, func(s string) bool { return strings.Contains(s, "changed outside the app") })
		mu.Unlock()
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never noticed the outside change to drop live video")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func movingServer(t *testing.T, camHost string, camPort int, watch bool) (*server.Server, http.Handler) {
	t.Helper()
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Test", IP: camHost}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: camPort,
		RTSPPathHD: "/hd", RTSPPathSD: "/sd", PTZEnabled: true,
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(cfg, &engine.Engine{}, guard, store, func(string, ...any) {})
	page := srv.Handler(server.Site{
		Scheme:   "http",
		Hosts:    []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
	})
	if watch {
		go srv.Watch(t.Context())
		deadline := time.Now().Add(2 * time.Second)
		for !listCameras(t, page).AtHome {
			if time.Now().After(deadline) {
				t.Fatal("the server never reported being on the home network")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return srv, page
}

func moveRaw(page http.Handler, camera, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/cameras/"+camera+"/ptz", strings.NewReader(body))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, req)
	return rec
}

func TestMovingRefusesBadRequests(t *testing.T) {
	page, calls := ptzPage(t, true)
	for _, tc := range []struct {
		what, camera, body string
		want               int
	}{
		{"unknown camera", "cam9", `{"direction":"left"}`, http.StatusNotFound},
		{"unknown direction", "cam1", `{"direction":"sideways"}`, http.StatusBadRequest},
		{"no direction", "cam1", `{}`, http.StatusBadRequest},
		{"not json", "cam1", `left`, http.StatusBadRequest},
		{"oversized request", "cam1", `{"direction":"left","x":"` + strings.Repeat("a", 2048) + `"}`, http.StatusBadRequest},
	} {
		if rec := moveRaw(page, tc.camera, tc.body); rec.Code != tc.want {
			t.Errorf("%s: got HTTP %d (%s), want %d", tc.what, rec.Code, rec.Body.String(), tc.want)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the camera was contacted %d times for refused requests", n)
	}
}

func TestMovingWhileStillMoving(t *testing.T) {
	page, calls := ptzPage(t, true)
	first := make(chan int, 1)
	go func() { first <- move(page, "left").Code }()
	deadline := time.Now().Add(3 * time.Second)
	for calls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the first move never reached the camera")
		}
		time.Sleep(time.Millisecond)
	}
	if rec := move(page, "right"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("a second move during the first: got HTTP %d, want 429", rec.Code)
	}
	if code := <-first; code != http.StatusOK {
		t.Errorf("the first move: got HTTP %d, want 200", code)
	}
	if rec := move(page, "right"); rec.Code != http.StatusOK {
		t.Errorf("a move after the first finished: got HTTP %d, want 200", rec.Code)
	}
}

func TestMovingAwayFromHome(t *testing.T) {
	host, port, calls := fakePTZCamera(t)
	_, page := movingServer(t, host, port, false)
	if rec := move(page, "left"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("move before the home network check: got HTTP %d, want 503", rec.Code)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the camera was contacted %d times away from home", n)
	}
}

func TestMovingACameraThatIsNotOnTheNetwork(t *testing.T) {
	host, port, calls := fakePTZCamera(t)
	srv, page := movingServer(t, host, port, true)
	srv.SetAddress("cam1", "")
	if rec := move(page, "left"); rec.Code != http.StatusBadGateway {
		t.Errorf("move a camera with no address: got HTTP %d, want 502", rec.Code)
	}
	srv.SetAddress("cam1", host)
	if rec := move(page, "left"); rec.Code != http.StatusOK {
		t.Errorf("move after the camera came back: got HTTP %d (%s), want 200", rec.Code, rec.Body.String())
	}
	srv.SetAddress("cam9", host)
	if n := calls.Load(); n != 3 {
		t.Errorf("the fake camera got %d calls, want 3", n)
	}
}

func TestMovingACameraThatFails(t *testing.T) {
	cam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(cam.Close)
	h, p, err := net.SplitHostPort(strings.TrimPrefix(cam.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(p)
	_, page := movingServer(t, h, port, true)
	if rec := move(page, "up"); rec.Code != http.StatusBadGateway {
		t.Errorf("move a camera that answers with an error: got HTTP %d, want 502", rec.Code)
	}
}

func TestLiveLimitIsOnePerCameraAndFourMoreButNeverUnderEight(t *testing.T) {
	for cams, want := range map[int]int{0: 8, 1: 8, 3: 8, 4: 8, 5: 9, 9: 13, 15: 19, 16: 20} {
		if got := server.LiveLimit(cams); got != want {
			t.Errorf("LiveLimit(%d) = %d, want %d", cams, got, want)
		}
	}
	if server.MinLive != 8 || server.LiveSpare != 4 {
		t.Errorf("the least is %d and the spare %d, want 8 and 4", server.MinLive, server.LiveSpare)
	}
}

func TestStreamNamesAreAllowlisted(t *testing.T) {
	h := newHarness(t)
	h.role("tv")
	h.want(h.asLocal("POST", "/api/devices/tv/role", `{"role":"viewer"}`), 200, "approve tv")

	stream := func(src string, upgrade bool) int {
		req := httptest.NewRequest("GET", "/rtc/api/ws?src="+src, nil)
		req.Host = remoteHost
		req.Header.Set("X-Test-Device", "tv")
		if upgrade {
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Origin", "https://"+remoteHost)
		}
		rec := httptest.NewRecorder()
		h.remote.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, src := range []string{"", "cam9_sd", "cam1", "cam1_sd%2F..", "CAM1_SD", "rtsp%3A%2F%2Fevil.example%2F"} {
		h.want(stream(src, true), 404, "stream "+src)
	}
	h.want(stream("cam1_hd", false), 400, "stream without a websocket")
	h.want(stream("cam1_sd", true), 503, "stream before the home network check")

	noOrigin := httptest.NewRequest("GET", "/rtc/api/ws?src=cam1_sd", nil)
	noOrigin.Host = remoteHost
	noOrigin.Header.Set("X-Test-Device", "tv")
	noOrigin.Header.Set("Upgrade", "websocket")
	rec := httptest.NewRecorder()
	h.remote.ServeHTTP(rec, noOrigin)
	h.want(rec.Code, 403, "websocket with no origin")
}

func TestSecurityHeaders(t *testing.T) {
	h := newHarness(t)
	remote := h.do(h.remote, "GET", remoteHost, "", "phone", "/api/me", "")
	csp := remote.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "connect-src 'self' wss://" + remoteHost, "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("content security policy %q is missing %q", csp, want)
		}
	}
	for _, bad := range []string{"unsafe-eval", "*", "http:"} {
		if strings.Contains(csp, bad) {
			t.Errorf("content security policy %q allows %q", csp, bad)
		}
	}
	if remote.Header().Get("Strict-Transport-Security") == "" {
		t.Error("the remote site sent no Strict-Transport-Security header")
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := remote.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	local := h.do(h.local, "GET", "127.0.0.1:8080", "", "", "/api/me", "")
	if local.Header().Get("Strict-Transport-Security") != "" {
		t.Error("the plain local site sent a Strict-Transport-Security header")
	}
	if csp := local.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "ws://127.0.0.1:8080") {
		t.Errorf("local content security policy %q does not allow its own websocket", csp)
	}
}

func TestMovingChecksTheRoleBeforeTheSwitch(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"pending", "blocked", "viewer", "admin"} {
		h.role(id)
	}
	h.want(h.asLocal("POST", "/api/devices/blocked/role", `{"role":"blocked"}`), 200, "block a device")
	h.want(h.asLocal("POST", "/api/devices/viewer/role", `{"role":"viewer"}`), 200, "approve a viewer")
	h.want(h.asLocal("POST", "/api/devices/admin/role", `{"role":"admin"}`), 200, "promote an admin")

	errorText := func(rec *httptest.ResponseRecorder) string {
		var out struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			return strings.TrimSpace(rec.Body.String())
		}
		return out.Error
	}
	for _, tc := range []struct{ device, camera, want string }{
		{"pending", "cam1", "this device is not allowed to do that"},
		{"pending", "cam9", "this device is not allowed to do that"},
		{"blocked", "cam1", "this device is blocked"},
		{"blocked", "cam9", "this device is blocked"},
		{"viewer", "cam1", "this device is not allowed to do that"},
		{"admin", "cam1", server.PTZSwitchedOff},
	} {
		rec := h.do(h.remote, "POST", remoteHost, "https://"+remoteHost, tc.device, "/api/cameras/"+tc.camera+"/ptz", `{"direction":"left"}`)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s device moves %s: got HTTP %d, want 403", tc.device, tc.camera, rec.Code)
		}
		if got := errorText(rec); got != tc.want {
			t.Errorf("%s device moves %s: answer %q, want %q", tc.device, tc.camera, got, tc.want)
		}
	}
	rec := h.do(h.local, "POST", "127.0.0.1:8080", "http://127.0.0.1:8080", "", "/api/cameras/cam1/ptz", `{"direction":"left"}`)
	if got := errorText(rec); rec.Code != http.StatusForbidden || got != server.PTZSwitchedOff {
		t.Errorf("this computer moves cam1: got HTTP %d %q, want 403 %q", rec.Code, got, server.PTZSwitchedOff)
	}
}

func TestStrictStylePolicyAndNoStreamScript(t *testing.T) {
	h := newHarness(t)
	rec := h.do(h.local, "GET", "127.0.0.1:8080", "", "", "/api/me", "")
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self';") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("policy %q, want style-src exactly 'self'", csp)
	}
	for _, want := range []string{"media-src 'self' blob:", "connect-src 'self' ws://127.0.0.1:8080"} {
		if !strings.Contains(csp, want) {
			t.Errorf("policy %q lacks %q", csp, want)
		}
	}
	if code := h.asLocal("GET", "/rtc/video-stream.js", ""); code != 404 {
		t.Errorf("/rtc/video-stream.js: HTTP %d, want 404 now that nothing loads it", code)
	}
}

func localSite(t *testing.T, role access.Role, code string) http.Handler {
	t.Helper()
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Test", IP: "192.0.2.1"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80, RTSPPathHD: "/hd", RTSPPathSD: "/sd",
		ZoneName: "Europe/London",
	}
	guard, _ := netguard.New("", "")
	store, err := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(cfg, &engine.Engine{}, guard, store, func(string, ...any) {})
	return srv.Handler(server.Site{Scheme: "http", Hosts: []string{"127.0.0.1:8080"},
		Identify:  func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
		LocalRole: role, LocalCode: code})
}

func localCall(page http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, req)
	return rec
}

func TestLocalRoleOnlyLowersRights(t *testing.T) {
	for _, tc := range []struct {
		role             access.Role
		cameras, devices int
	}{
		{"", 200, 200},
		{access.Admin, 200, 200},
		{access.Viewer, 200, 403},
		{access.Pending, 403, 403},
	} {
		page := localSite(t, tc.role, "4321")
		var me map[string]any
		_ = json.Unmarshal(localCall(page, "GET", "/api/me", "").Body.Bytes(), &me)
		want := string(tc.role)
		if want == "" {
			want = "admin"
		}
		if me["role"] != want || (me["local"] == true) != (tc.role != access.Pending) {
			t.Errorf("LOCAL_ROLE=%q: /api/me = %v", tc.role, me)
		}
		if _, hasCode := me["code"]; hasCode != (tc.role == access.Pending) {
			t.Errorf("LOCAL_ROLE=%q: code present = %v", tc.role, hasCode)
		}
		if tc.role == access.Pending && me["code"] != "4321" {
			t.Errorf("pending local page shows code %v, want the one made at start", me["code"])
		}
		if got := localCall(page, "GET", "/api/cameras", "").Code; got != tc.cameras {
			t.Errorf("LOCAL_ROLE=%q: cameras HTTP %d, want %d", tc.role, got, tc.cameras)
		}
		if got := localCall(page, "GET", "/api/devices", "").Code; got != tc.devices {
			t.Errorf("LOCAL_ROLE=%q: devices HTTP %d, want %d", tc.role, got, tc.devices)
		}
		if got := localCall(page, "GET", "/", "").Code; got != 200 {
			t.Errorf("LOCAL_ROLE=%q: the page itself HTTP %d", tc.role, got)
		}
	}
}

func TestMeReportsIDZoneAndTime(t *testing.T) {
	h := newHarness(t)
	h.role("phone-7")
	h.want(h.asLocal("POST", "/api/devices/phone-7/role", `{"role":"viewer"}`), 200, "approve phone-7")
	rec := h.do(h.remote, "GET", remoteHost, "", "phone-7", "/api/me", "")
	var me map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me["id"] != "phone-7" {
		t.Errorf("id = %v, want the device id as in the device list", me["id"])
	}
	now, err := time.Parse(time.RFC3339, fmt.Sprint(me["now"]))
	if err != nil || time.Since(now) > 5*time.Second || now.Nanosecond() != 0 || !strings.HasSuffix(fmt.Sprint(me["now"]), "Z") {
		t.Errorf("now = %v (%v), want the current UTC time in whole seconds", me["now"], err)
	}
	if me["timeZone"] == "" || me["timeZone"] == nil {
		t.Errorf("timeZone = %v", me["timeZone"])
	}
	var local map[string]any
	_ = json.Unmarshal(localCall(localSite(t, "", ""), "GET", "/api/me", "").Body.Bytes(), &local)
	if local["id"] != "" || local["timeZone"] != "Europe/London" {
		t.Errorf("local /api/me = %v, want an empty id and the configured zone", local)
	}
}

func TestWaitingAndBlockedDevicesLearnNothingAboutTheHome(t *testing.T) {
	h := newHarness(t)
	body := func(device string) (map[string]any, string) {
		rec := h.do(h.remote, "GET", remoteHost, "", device, "/api/me", "")
		var me map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			t.Fatalf("%s: /api/me = %d %s", device, rec.Code, rec.Body.String())
		}
		return me, rec.Body.String()
	}
	me, raw := body("tablet")
	code, _ := me["code"].(string)
	if len(me) != 3 || me["role"] != "pending" || me["device"] != "tablet-name" || len(code) != 4 {
		t.Errorf("a waiting device's /api/me = %s, want only its role, its own name and its code", raw)
	}
	for _, key := range []string{"timeZone", "now", "id", "local"} {
		if _, ok := me[key]; ok {
			t.Errorf("a waiting device was given %s: %s", key, raw)
		}
	}

	var local map[string]any
	rec := localCall(localSite(t, access.Pending, "4321"), "GET", "/api/me", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &local)
	if len(local) != 3 || local["role"] != "pending" || local["code"] != "4321" || strings.Contains(rec.Body.String(), "London") {
		t.Errorf("a waiting local page's /api/me = %s, want only role, name and code", rec.Body.String())
	}

	h.want(h.asLocal("POST", "/api/devices/tablet/role", `{"role":"blocked"}`), 200, "block tablet")
	me, raw = body("tablet")
	if len(me) != 1 || me["role"] != "blocked" {
		t.Errorf("a blocked device's /api/me = %s, want only its role", raw)
	}

	h.want(h.asLocal("POST", "/api/devices/tablet/role", `{"role":"viewer"}`), 200, "approve tablet")
	me, raw = body("tablet")
	if me["role"] != "viewer" || me["id"] != "tablet" || me["timeZone"] == nil || me["now"] == nil || me["local"] != false {
		t.Errorf("an approved device's /api/me = %s, want its id, the zone and the clock", raw)
	}
	if _, ok := me["code"]; ok {
		t.Errorf("an approved device still has a code: %s", raw)
	}
}

func TestPagesComeFromTheGivenFiles(t *testing.T) {
	cfg := &config.Config{Cameras: []config.Camera{{ID: "cam1", Name: "Test", IP: "192.0.2.1"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80, RTSPPathHD: "/hd", RTSPPathSD: "/sd"}
	guard, _ := netguard.New("", "")
	store, _ := access.Open(filepath.Join(t.TempDir(), "devices.json"))
	srv := server.New(cfg, &engine.Engine{}, guard, store, func(string, ...any) {})
	srv.Use(server.Parts{Pages: fstest.MapFS{"index.html": {Data: []byte("dev page")}}})
	page := srv.Handler(server.Site{Scheme: "http", Hosts: []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil }})
	rec := localCall(page, "GET", "/", "")
	if rec.Code != 200 || rec.Body.String() != "dev page" {
		t.Errorf("page = %d %q, want the files given in Parts", rec.Code, rec.Body.String())
	}
}

func TestIconsAndManifestServedWithTypesAndTheSamePolicy(t *testing.T) {
	h := newHarness(t)
	want := "default-src 'self'; media-src 'self' blob:; style-src 'self'; connect-src 'self' ws://127.0.0.1:8080; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	for path, ctype := range map[string]string{
		"/":                   "text/html; charset=utf-8",
		"/manifest.json":      "application/json",
		"/icons/icon.svg":     "image/svg+xml",
		"/icons/mark.svg":     "image/svg+xml",
		"/icons/icon-32.png":  "image/png",
		"/icons/icon-180.png": "image/png",
		"/icons/icon-192.png": "image/png",
		"/icons/icon-512.png": "image/png",
	} {
		rec := h.do(h.local, "GET", "127.0.0.1:8080", "", "", path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("%s: HTTP %d", path, rec.Code)
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != ctype {
			t.Errorf("%s: content type %q, want %q", path, got, ctype)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("%s: policy %q, want %q", path, got, want)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, got)
		}
	}
}

func TestOtherSitesCanOnlyOpenThePage(t *testing.T) {
	h := newHarness(t)
	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1:8080"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.local.ServeHTTP(rec, req)
		return rec
	}
	cross := map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"}
	for _, p := range []string{"/api/cameras", "/api/me", "/api/recordings/status", "/rtc/video-rtc.js"} {
		if rec := get(p, cross); rec.Code != 403 {
			t.Errorf("another site reading %s: HTTP %d, want 403", p, rec.Code)
		}
	}
	if rec := get("/api/me", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}); rec.Code != 403 {
		t.Errorf("another site opening /api/me as a page: HTTP %d, want 403", rec.Code)
	}
	page := get("/", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"})
	if page.Code == 403 {
		t.Error("a link from another site to the page was refused")
	}
	if rec := get("/api/me", map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != 200 || rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Errorf("the page reading /api/me: HTTP %d, policy %q", rec.Code, rec.Header().Get("Cross-Origin-Resource-Policy"))
	}
	if rec := get("/api/me", nil); rec.Code != 200 {
		t.Errorf("a browser that sends no fetch headers: HTTP %d, want 200", rec.Code)
	}
}
