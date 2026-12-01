package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/cameras"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/events"
	"argus/internal/netguard"
	"argus/internal/server"
	"argus/internal/settings"
)

type apiSite struct {
	t      *testing.T
	srv    *server.Server
	local  http.Handler
	remote http.Handler
	events *events.Store
}

var lastSeen = time.Date(2026, 11, 30, 9, 28, 0, 0, time.FixedZone("UTC+5:30", 5*3600+1800))

func newAPISite(t *testing.T, withParts bool) *apiSite {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Cameras: []config.Camera{
			{ID: "cam1", Name: "Patio", IP: "192.0.2.1"},
			{ID: "cam2", Name: "Cabin", IP: ""},
		},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80, RTSPPathHD: "/hd", RTSPPathSD: "/sd",
	}
	guard, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	devices, err := access.Open(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(cfg, &engine.Engine{}, guard, devices, func(string, ...any) {})
	a := &apiSite{t: t, srv: srv}
	if withParts {
		if a.events, err = events.Open(filepath.Join(dir, "events.jsonl"), 1<<20, time.UTC); err != nil {
			t.Fatal(err)
		}
		choices, err := settings.Open(filepath.Join(dir, "settings.json"), []string{"cam1", "cam2"}, []string{"log"})
		if err != nil {
			t.Fatal(err)
		}
		srv.Use(server.Parts{
			Statuses: func() []cameras.Status {
				return []cameras.Status{
					{ID: "cam1", State: cameras.StateLive, LastSeen: lastSeen, AddressKnown: true},
					{ID: "cam2", State: cameras.StateOffline, OfflineSince: lastSeen, LastSeen: lastSeen.Add(-time.Hour)},
				}
			},
			Events:   a.events,
			Settings: choices,
			System: func() server.SystemInfo {
				return server.SystemInfo{Version: "test", UptimeSeconds: 42, StateFreeBytes: 1000, LogFile: "/x.log", AlertSender: "log"}
			},
		})
	}
	a.local = srv.Handler(server.Site{
		Scheme: "http", Hosts: []string{"127.0.0.1:8080"},
		Identify: func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
	})
	a.remote = srv.Handler(server.Site{
		Scheme: "https", Hosts: []string{remoteHost},
		Identify: func(r *http.Request) (server.Caller, error) {
			id := r.Header.Get("X-Test-Device")
			return server.Caller{DeviceID: id, DeviceName: id + "-name"}, nil
		},
	})
	return a
}

func (a *apiSite) call(device, method, path, body string) (int, map[string]any) {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	handler := a.local
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	if method == "PUT" || method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	if device != "" {
		handler = a.remote
		req.Host = remoteHost
		req.Header.Set("Origin", "https://"+remoteHost)
		req.Header.Set("X-Test-Device", device)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (a *apiSite) makeViewer(device string) {
	a.t.Helper()
	a.call(device, "GET", "/api/me", "")
	if code, _ := a.call("", "POST", "/api/devices/"+device+"/role", `{"role":"viewer"}`); code != 200 {
		a.t.Fatalf("approving %s: HTTP %d", device, code)
	}
}

// home starts the home-network check (always passing here) and waits until the server reports being at home.
func (a *apiSite) home() {
	a.t.Helper()
	go a.srv.Watch(a.t.Context())
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, out := a.call("", "GET", "/api/cameras", ""); out["atHome"] == true {
			return
		}
		if time.Now().After(deadline) {
			a.t.Fatal("the server never reported being on the home network")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCameraListStatus(t *testing.T) {
	a := newAPISite(t, true)
	a.home()
	code, out := a.call("", "GET", "/api/cameras", "")
	if code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	list := out["cameras"].([]any)
	patio, cabin := list[0].(map[string]any), list[1].(map[string]any)
	if patio["state"] != "live" || patio["lastSeen"] != "2026-11-30T03:58:00Z" || patio["offlineSince"] != nil ||
		patio["addressKnown"] != true || patio["recording"] != false {
		t.Errorf("patio = %v", patio)
	}
	if cabin["state"] != "offline" || cabin["offlineSince"] != "2026-11-30T03:58:00Z" || cabin["addressKnown"] != false {
		t.Errorf("cabin = %v", cabin)
	}
	for _, cam := range []map[string]any{patio, cabin} {
		if _, has := cam["router"]; has {
			t.Errorf("%v still has a router field: %v", cam["id"], cam)
		}
	}

	bare := newAPISite(t, false)
	bare.home()
	_, out = bare.call("", "GET", "/api/cameras", "")
	first := out["cameras"].([]any)[0].(map[string]any)
	if first["state"] != "starting" || first["lastSeen"] != nil {
		t.Errorf("without a tracker: %v, want starting", first)
	}
}

func TestCameraListAwayFromHome(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	var searches atomic.Int32
	statuses := []cameras.Status{
		{ID: "cam1", State: cameras.StateLive, LastSeen: lastSeen, CheckedAt: lastSeen, AddressKnown: true},
		{ID: "cam2", State: cameras.StateOffline, OfflineSince: lastSeen, LastSeen: lastSeen.Add(-time.Hour), CheckedAt: lastSeen},
	}
	a.srv.Use(server.Parts{
		Statuses: func() []cameras.Status { return statuses },
		Events:   a.events,
		Check:    func(context.Context) { searches.Add(1) },
	})

	for _, device := range []string{"", "phone"} {
		code, out := a.call(device, "GET", "/api/cameras", "")
		if code != 200 || out["atHome"] != false {
			t.Fatalf("away, device %q: HTTP %d atHome %v, want 200 and false", device, code, out["atHome"])
		}
		for _, item := range out["cameras"].([]any) {
			cam := item.(map[string]any)
			if cam["state"] != "away" || cam["offlineSince"] != nil {
				t.Errorf("away, device %q: %s is reported %v since %v, want away and no offline time", device, cam["id"], cam["state"], cam["offlineSince"])
			}
			if _, ok := cam["address"]; ok != (device == "") {
				t.Errorf("away, device %q: address present = %v", device, ok)
			}
		}
		patio := out["cameras"].([]any)[0].(map[string]any)
		if patio["lastSeen"] != "2026-11-30T03:58:00Z" || patio["checkedAt"] != "2026-11-30T03:58:00Z" || patio["name"] != "Patio" {
			t.Errorf("away, device %q: what was last seen changed: %v", device, patio)
		}
	}
	if code, out := a.call("phone", "POST", "/api/cameras/cam1/check", ""); code != 200 || out["state"] != "away" {
		t.Errorf("check while away: HTTP %d state %v, want 200 and away", code, out["state"])
	}
	if code, _ := a.call("phone", "GET", "/api/system", ""); code != 403 {
		t.Errorf("a viewer reading system while away: HTTP %d, want 403", code)
	}
	if _, out := a.call("", "GET", "/api/events", ""); len(out["events"].([]any)) != 0 {
		t.Errorf("being away raised events: %v", out["events"])
	}

	a.home()
	_, out := a.call("phone", "GET", "/api/cameras", "")
	list := out["cameras"].([]any)
	patio, cabin := list[0].(map[string]any), list[1].(map[string]any)
	if patio["state"] != "live" || cabin["state"] != "offline" || cabin["offlineSince"] != "2026-11-30T03:58:00Z" {
		t.Errorf("back home: patio %v, cabin %v since %v; want the remembered live and offline", patio["state"], cabin["state"], cabin["offlineSince"])
	}
	if _, out := a.call("", "GET", "/api/events", ""); len(out["events"].([]any)) != 0 {
		t.Errorf("coming home raised events: %v", out["events"])
	}
}

func TestEventsEndpoint(t *testing.T) {
	a := newAPISite(t, true)
	day := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	for i, kind := range []events.Kind{events.Offline, events.Online, events.Offline, events.DiskLow} {
		cam := "cam1"
		if kind == events.DiskLow {
			cam = ""
		}
		if _, err := a.events.Add(events.Event{Time: day.Add(time.Duration(i) * time.Minute), Kind: kind, Camera: cam}); err != nil {
			t.Fatal(err)
		}
	}
	a.makeViewer("phone")

	code, out := a.call("phone", "GET", "/api/events?camera=cam1&limit=2", "")
	if code != 200 {
		t.Fatalf("viewer reading events: HTTP %d", code)
	}
	list := out["events"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["id"].(float64) != 3 || out["next"].(float64) != 2 {
		t.Fatalf("first page = %v", out)
	}
	_, out = a.call("phone", "GET", "/api/events?camera=cam1&limit=2&before=2", "")
	if list := out["events"].([]any); len(list) != 1 || out["next"] != nil {
		t.Errorf("second page = %v, want one event and no next", out)
	}
	_, out = a.call("phone", "GET", "/api/events?kind=disk_low&day=2026-11-30", "")
	if list := out["events"].([]any); len(list) != 1 {
		t.Errorf("storage events today = %v", out)
	}
	_, out = a.call("phone", "GET", "/api/events?day=2026-11-29", "")
	if list := out["events"].([]any); len(list) != 0 {
		t.Errorf("yesterday = %v, want an empty list", out)
	}

	for _, q := range []string{"kind=fire", "kind=router_down", "kind=router_up", "day=yesterday", "limit=0", "limit=5000", "limit=x", "before=0", "before=-1", "camera=cam9"} {
		if code, _ := a.call("phone", "GET", "/api/events?"+q, ""); code != 400 {
			t.Errorf("%s: HTTP %d, want 400", q, code)
		}
	}
	a.call("tv", "GET", "/api/me", "")
	if code, _ := a.call("tv", "GET", "/api/events", ""); code != 403 {
		t.Errorf("pending device reading events: HTTP %d, want 403", code)
	}
	if code, _ := newAPISite(t, false).call("", "GET", "/api/events", ""); code != 503 {
		t.Errorf("no event list: HTTP %d, want 503", code)
	}
}

func TestEventsFromAnEarlierVersionAreServed(t *testing.T) {
	a := newAPISite(t, true)
	path := filepath.Join(t.TempDir(), "events.jsonl")
	earlier := `{"id":1,"time":"2026-11-01T10:00:00Z","kind":"offline","camera":"cam1","router":"router1","detail":"Front door is offline"}
{"id":2,"time":"2026-11-01T10:01:00Z","kind":"online","camera":"cam1","router":"router1","detail":"Front door is back online"}
{"id":3,"time":"2026-11-01T10:02:00Z","kind":"router_down","router":"router1","detail":"Upstairs Wi-Fi is not answering, so its cameras are offline"}
{"id":4,"time":"2026-11-01T10:03:00Z","kind":"router_up","router":"router1","detail":"Upstairs Wi-Fi is answering again"}
`
	if err := os.WriteFile(path, []byte(earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	a.srv.Use(server.Parts{Events: store})
	a.makeViewer("phone")

	for device, detail := range map[string]any{"": "Upstairs Wi-Fi is not answering, so its cameras are offline", "phone": nil} {
		code, out := a.call(device, "GET", "/api/events?day=2026-11-01", "")
		if code != 200 {
			t.Fatalf("device %q reading events from an earlier version: HTTP %d", device, code)
		}
		list := out["events"].([]any)
		if len(list) != 4 {
			t.Fatalf("device %q got %d events, want all 4: %v", device, len(list), out)
		}
		up, down := list[0].(map[string]any), list[1].(map[string]any)
		if up["kind"] != "router_up" || down["kind"] != "router_down" || down["time"] != "2026-11-01T10:02:00Z" || down["id"].(float64) != 3 {
			t.Errorf("device %q: the two events of kinds that no longer exist = %v, %v", device, up, down)
		}
		if down["detail"] != detail {
			t.Errorf("device %q: detail = %v, want %v", device, down["detail"], detail)
		}
		for _, e := range list {
			if _, has := e.(map[string]any)["router"]; has {
				t.Errorf("device %q: an event still has a router field: %v", device, e)
			}
		}
	}
	for _, q := range []string{"kind=router_down", "kind=router_up"} {
		if code, _ := a.call("phone", "GET", "/api/events?"+q, ""); code != 400 {
			t.Errorf("%s: HTTP %d, want 400 like any kind that does not exist", q, code)
		}
	}
}

func TestSettingsEndpoint(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")

	code, out := a.call("phone", "GET", "/api/settings", "")
	if code != 200 {
		t.Fatalf("viewer reading settings: HTTP %d", code)
	}
	viewer := out["settings"].(map[string]any)
	if _, ok := viewer["alertSender"]; ok {
		t.Error("a viewer was shown which alert sender is used")
	}
	if _, ok := out["senders"]; ok {
		t.Error("a viewer was shown the list of senders")
	}
	if viewer["recording"].(map[string]any)["mode"] != "off" || viewer["cameras"].(map[string]any)["cam1"] == nil {
		t.Errorf("viewer view = %v, want the switches and the recording mode", viewer)
	}
	if _, ok := viewer["recording"].(map[string]any)["capGB"]; ok {
		t.Error("a viewer was shown the space for recordings")
	}
	for id, c := range viewer["cameras"].(map[string]any) {
		var keys []string
		for k := range c.(map[string]any) {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if fmt.Sprint(keys) != "[motionAlerts name order recording]" {
			t.Errorf("a viewer sees camera %s with fields %v, want only motionAlerts, name, order and recording", id, keys)
		}
	}

	code, out = a.call("", "GET", "/api/settings", "")
	full := out["settings"].(map[string]any)
	if code != 200 || full["alertSender"] != "log" || full["recording"].(map[string]any)["capGB"].(float64) != 20 {
		t.Errorf("admin view = %v", out)
	}

	if code, _ := a.call("phone", "PUT", "/api/settings", `{"recording":{"mode":"always","capGB":14}}`); code != 403 {
		t.Errorf("viewer changing settings: HTTP %d, want 403", code)
	}
	code, out = a.call("", "PUT", "/api/settings", `{"recording":{"mode":"always","capGB":7}}`)
	if code != 200 || out["settings"].(map[string]any)["recording"].(map[string]any)["mode"] != "always" {
		t.Errorf("admin change: HTTP %d %v", code, out)
	}
	code, out = a.call("", "PUT", "/api/settings", `{"recording":{"mode":"sometimes","capGB":7}}`)
	if code != 400 || !strings.Contains(out["error"].(string), "recording mode") {
		t.Errorf("bad change: HTTP %d %v", code, out)
	}
	if code, _ := a.call("", "PUT", "/api/settings", strings.Repeat(" ", 70*1024)+"{}"); code != 400 {
		t.Errorf("oversized change: HTTP %d, want 400", code)
	}

	req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	a.local.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("cross-site settings change: HTTP %d, want 403", rec.Code)
	}
}

func TestSystemEndpoint(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	if code, _ := a.call("phone", "GET", "/api/system", ""); code != 403 {
		t.Errorf("viewer reading system: HTTP %d, want 403", code)
	}
	code, out := a.call("", "GET", "/api/system", "")
	if code != 200 || out["version"] != "test" || out["uptimeSeconds"].(float64) != 42 || out["stateFreeBytes"].(float64) != 1000 ||
		out["logFile"] != "/x.log" || out["alertSender"] != "log" || out["remoteAccess"] != false {
		t.Errorf("system = HTTP %d %v", code, out)
	}
	if _, ok := out["atHome"]; !ok {
		t.Error("system does not say whether the app is at home")
	}
}

func TestApprovalCode(t *testing.T) {
	a := newAPISite(t, false)
	_, me := a.call("tv", "GET", "/api/me", "")
	code, _ := me["code"].(string)
	if me["role"] != "pending" || len(code) != 4 || strings.Trim(code, "0123456789") != "" {
		t.Fatalf("pending device /api/me = %v, want a 4-digit code", me)
	}
	_, again := a.call("tv", "GET", "/api/me", "")
	if again["code"] != code {
		t.Errorf("the code changed between requests: %v then %v", code, again["code"])
	}

	_, list := a.call("", "GET", "/api/devices", "")
	dev := list["devices"].([]any)[0].(map[string]any)
	if dev["code"] != code {
		t.Errorf("admin device list shows code %v, want %s", dev["code"], code)
	}
	_, local := a.call("", "GET", "/api/me", "")
	if _, ok := local["code"]; ok {
		t.Error("the local admin was given an approval code")
	}

	a.call("", "POST", "/api/devices/tv/role", `{"role":"viewer"}`)
	_, me = a.call("tv", "GET", "/api/me", "")
	if _, ok := me["code"]; ok {
		t.Errorf("an approved device still has a code: %v", me)
	}
	_, list = a.call("", "GET", "/api/devices", "")
	if _, ok := list["devices"].([]any)[0].(map[string]any)["code"]; ok {
		t.Error("the device list still shows a code after approval")
	}
}

func (a *apiSite) setRole(device, role string) {
	a.t.Helper()
	a.call(device, "GET", "/api/me", "")
	if code, _ := a.call("", "POST", "/api/devices/"+device+"/role", `{"role":"`+role+`"}`); code != 200 {
		a.t.Fatalf("setting %s to %s: HTTP %d", device, role, code)
	}
}

func (a *apiSite) raw(device, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	handler := a.local
	req.Host = "127.0.0.1:8080"
	if device != "" {
		handler = a.remote
		req.Host = remoteHost
		req.Header.Set("X-Test-Device", device)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestNewRoutesForEveryRole(t *testing.T) {
	a := newAPISite(t, true)
	a.call("pending", "GET", "/api/me", "")
	a.setRole("viewer", "viewer")
	a.setRole("admin", "admin")
	a.setRole("blocked", "blocked")

	routes := []struct {
		method, path, body string
		need               string
	}{
		{"GET", "/api/cameras", "", "viewer"},
		{"GET", "/api/events", "", "viewer"},
		{"GET", "/api/settings", "", "viewer"},
		{"PUT", "/api/settings", `{"recording":{"capGB":9}}`, "admin"},
		{"GET", "/api/system", "", "admin"},
	}
	rank := map[string]int{"blocked": 0, "pending": 1, "viewer": 2, "admin": 3, "": 3}
	for _, r := range routes {
		for _, who := range []string{"pending", "viewer", "admin", "blocked", ""} {
			code, _ := a.call(who, r.method, r.path, r.body)
			want := 403
			if rank[who] >= rank[r.need] {
				want = 200
			}
			name := who
			if name == "" {
				name = "this computer"
			}
			if code != want {
				t.Errorf("%s %s as %s: HTTP %d, want %d", r.method, r.path, name, code, want)
			}
		}
	}
}

func TestViewerSeesOnlyTheSwitches(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	rec := a.raw("phone", "GET", "/api/settings", "", nil)
	var out map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out["settings"] == nil {
		t.Errorf("viewer answer has keys %v, want only settings", out)
	}
	var keys []string
	for k := range out["settings"] {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if strings.Join(keys, ",") != "cameras,problems,quietHours,recording" {
		t.Errorf("viewer settings fields = %v, want cameras, problems, quietHours and recording only", keys)
	}
	rec2 := out["settings"]["recording"].(map[string]any)
	if len(rec2) != 1 || rec2["mode"] == nil {
		t.Errorf("viewer recording = %v, want the mode alone", rec2)
	}
	for _, hidden := range []string{"capGB", "alertSender", "senders", `"log"`} {
		if strings.Contains(rec.Body.String(), hidden) {
			t.Errorf("viewer answer mentions %s: %s", hidden, rec.Body.String())
		}
	}

	a.setRole("admin", "admin")
	_, full := a.call("admin", "GET", "/api/settings", "")
	if full["senders"] == nil || full["settings"].(map[string]any)["alertSender"] != "log" {
		t.Errorf("an admin device does not see the full settings: %v", full)
	}
}

func TestChangingSettingsChecks(t *testing.T) {
	a := newAPISite(t, true)
	_, before := a.call("", "GET", "/api/settings", "")

	for name, header := range map[string]map[string]string{
		"no origin":                      {},
		"foreign origin":                 {"Origin": "http://evil.example"},
		"origin of a lookalike":          {"Origin": "http://127.0.0.1:8080.evil.example"},
		"null origin":                    {"Origin": "null"},
		"https origin on the plain site": {"Origin": "https://127.0.0.1:8080"},
	} {
		if rec := a.raw("", "PUT", "/api/settings", `{"recording":{"capGB":3}}`, header); rec.Code != 403 {
			t.Errorf("%s: HTTP %d, want 403", name, rec.Code)
		}
	}
	for name, body := range map[string]string{
		"unknown field":        `{"recording":{"capGB":3},"theme":"dark"}`,
		"unknown nested field": `{"quietHours":{"start":"22:00"}}`,
		"empty body":           ``,
		"not json":             `capGB=3`,
		"just over the limit":  `{"recording":{"capGB":3}}` + strings.Repeat(" ", 64*1024),
	} {
		code, out := a.call("", "PUT", "/api/settings", body)
		if code != 400 {
			t.Errorf("%s: HTTP %d, want 400", name, code)
		}
		if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s: no plain error message: %v", name, out)
		}
	}
	if _, after := a.call("", "GET", "/api/settings", ""); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("refused changes altered the settings:\nbefore %v\nafter  %v", before, after)
	}

	pad := 64*1024 - len(`{"recording":{"capGB":3}}`)
	if code, out := a.call("", "PUT", "/api/settings", `{"recording":{"capGB":3}}`+strings.Repeat(" ", pad)); code != 200 {
		t.Errorf("a change exactly at the size limit: HTTP %d %v", code, out)
	}
	a.setRole("admin", "admin")
	if code, out := a.call("admin", "PUT", "/api/settings", `{"recording":{"capGB":4}}`); code != 200 ||
		out["settings"].(map[string]any)["recording"].(map[string]any)["capGB"].(float64) != 4 {
		t.Errorf("an admin device changing settings: HTTP %d %v", code, out)
	}
}

func TestChangingSettingsNeedsJSON(t *testing.T) {
	a := newAPISite(t, true)
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", ""} {
		rec := a.raw("", "PUT", "/api/settings", `{"recording":{"capGB":3}}`, map[string]string{"Origin": "http://127.0.0.1:8080", "Content-Type": ct})
		if rec.Code != 415 && rec.Code != 400 {
			t.Errorf("content type %q: HTTP %d, want a refusal", ct, rec.Code)
		}
	}
}

func TestEventsParameterEdges(t *testing.T) {
	a := newAPISite(t, true)
	for range 5 {
		if _, err := a.events.Add(events.Event{Kind: events.Motion, Camera: "cam2"}); err != nil {
			t.Fatal(err)
		}
	}
	ok := map[string]int{
		"limit=1":                     1,
		"limit=1000":                  5,
		"before=18446744073709551615": 5,
		"before=3":                    2,
		"camera=cam2":                 5,
		"camera=cam1":                 0,
		"kind=motion&day=" + time.Now().UTC().Format(time.DateOnly): 5,
		"limit=5":   5,
		"unknown=1": 5,
	}
	for q, want := range ok {
		code, out := a.call("", "GET", "/api/events?"+q, "")
		if code != 200 {
			t.Errorf("%s: HTTP %d %v", q, code, out)
			continue
		}
		if list := out["events"].([]any); len(list) != want {
			t.Errorf("%s: %d events, want %d", q, len(list), want)
		}
	}
	if _, out := a.call("", "GET", "/api/events?limit=4", ""); out["next"] == nil {
		t.Error("a full page with older events left gave no next cursor")
	}
	if _, out := a.call("", "GET", "/api/events?limit=5", ""); out["next"] != nil {
		t.Errorf("a page holding the very last events gave a next cursor: %v", out["next"])
	}
	if _, out := a.call("", "GET", "/api/events?limit=6", ""); out["next"] != nil {
		t.Errorf("a short page gave a next cursor: %v", out["next"])
	}
	for _, q := range []string{"limit=1001", "limit=-5", "limit=1.5", "limit=", "before=x", "before=18446744073709551616", "before=3.0", "camera=", "camera=CAM2", "kind=Motion", "day=2026-11-31"} {
		code, out := a.call("", "GET", "/api/events?"+q, "")
		empty := strings.HasSuffix(q, "=")
		if empty {
			if code != 200 {
				t.Errorf("%s (empty means unset): HTTP %d", q, code)
			}
			continue
		}
		if code != 400 {
			t.Errorf("%s: HTTP %d, want 400", q, code)
		} else if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s: no plain error message", q)
		}
	}
}

func TestEndpointsWithoutTheirParts(t *testing.T) {
	a := newAPISite(t, false)
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/settings", ""},
		{"PUT", "/api/settings", `{}`},
		{"GET", "/api/events", ""},
	} {
		if code, out := a.call("", r.method, r.path, r.body); code != 503 || out["error"] == nil {
			t.Errorf("%s %s without its part: HTTP %d %v, want 503 with a reason", r.method, r.path, code, out)
		}
	}
	code, out := a.call("", "GET", "/api/system", "")
	if code != 200 || out["atHome"] != false || out["version"] != "" {
		t.Errorf("system without its part: HTTP %d %v", code, out)
	}
}

func TestAnswersHoldNoCameraDetails(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	for _, path := range []string{"/api/cameras", "/api/settings", "/api/events", "/api/me"} {
		rec := a.raw("phone", "GET", path, "", nil)
		for _, secret := range []string{"192.0.2.1", "192.0.2.254", `"u"`, `"p"`, "rtsp", "/hd", "/sd\""} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("%s as a viewer shows %s: %s", path, secret, rec.Body.String())
			}
		}
	}
	rec := a.raw("", "GET", "/api/system", "", nil)
	if strings.Contains(rec.Body.String(), `"p"`) || strings.Contains(rec.Body.String(), "192.0.2") {
		t.Errorf("system shows camera details: %s", rec.Body.String())
	}
}

func TestApprovalCodeIsOnlyForItsOwnerAndAdmins(t *testing.T) {
	a := newAPISite(t, false)
	_, tv := a.call("tv", "GET", "/api/me", "")
	_, phone := a.call("phone", "GET", "/api/me", "")
	tvCode, phoneCode := tv["code"].(string), phone["code"].(string)
	if tvCode == "" || phoneCode == "" {
		t.Fatalf("pending devices got no code: %v %v", tv, phone)
	}

	rec := a.raw("phone", "GET", "/api/devices", "", nil)
	if rec.Code != 403 || strings.Contains(rec.Body.String(), tvCode) {
		t.Errorf("another pending device listing devices: HTTP %d %s", rec.Code, rec.Body.String())
	}
	_, me := a.call("phone", "GET", "/api/me", "")
	if me["code"] != phoneCode {
		t.Errorf("pending device sees code %v, want its own %s", me["code"], phoneCode)
	}

	a.makeViewer("viewer")
	for _, path := range []string{"/api/devices", "/api/me", "/api/cameras", "/api/settings"} {
		rec := a.raw("viewer", "GET", path, "", nil)
		if strings.Contains(rec.Body.String(), `"code"`) {
			t.Errorf("%s as a viewer shows an approval code: %s", path, rec.Body.String())
		}
	}

	a.setRole("admin", "admin")
	_, list := a.call("admin", "GET", "/api/devices", "")
	codes := map[string]string{}
	for _, d := range list["devices"].([]any) {
		dev := d.(map[string]any)
		if c, ok := dev["code"].(string); ok {
			codes[dev["id"].(string)] = c
		}
	}
	if codes["tv"] != tvCode || codes["phone"] != phoneCode || len(codes) != 2 {
		t.Errorf("admin device sees codes %v, want only the two pending devices' codes", codes)
	}

	a.setRole("tv", "blocked")
	if rec := a.raw("tv", "GET", "/api/me", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"blocked"`) || strings.Contains(rec.Body.String(), tvCode) {
		t.Errorf("a blocked device: HTTP %d %s, want its role and no code", rec.Code, rec.Body.String())
	}
	a.setRole("tv", "pending")
	_, again := a.call("tv", "GET", "/api/me", "")
	if c, _ := again["code"].(string); len(c) != 4 {
		t.Errorf("a device moved back to pending has code %v, want a fresh 4-digit one", again["code"])
	}
}

func TestPendingCodesAreDistinct(t *testing.T) {
	a := newAPISite(t, false)
	seen := map[string]string{}
	for i := range 150 {
		id := fmt.Sprintf("dev%03d", i)
		_, me := a.call(id, "GET", "/api/me", "")
		c := me["code"].(string)
		if other, dup := seen[c]; dup {
			t.Fatalf("%s and %s both have code %s, so an admin cannot tell them apart", other, id, c)
		}
		seen[c] = id
	}
}

func TestCameraAddressOnlyForAdmins(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	_, out := a.call("", "GET", "/api/cameras", "")
	first := out["cameras"].([]any)[0].(map[string]any)
	if first["address"] != "192.0.2.1" {
		t.Errorf("admin sees address %v, want 192.0.2.1", first["address"])
	}
	if second := out["cameras"].([]any)[1].(map[string]any); second["address"] != "" {
		t.Errorf("a camera with no address: %v, want an empty address", second["address"])
	}
	_, out = a.call("phone", "GET", "/api/cameras", "")
	for _, c := range out["cameras"].([]any) {
		if _, ok := c.(map[string]any)["address"]; ok {
			t.Errorf("a viewer got the address field: %v", c)
		}
	}
}

func TestCameraNamesAndOrderFromSettings(t *testing.T) {
	a := newAPISite(t, true)
	a.makeViewer("phone")
	code, out := a.call("", "PUT", "/api/settings", `{"cameras":{"cam1":{"name":"  Front door  ","order":2},"cam2":{"order":1}}}`)
	if code != 200 {
		t.Fatalf("PUT: %d %v", code, out)
	}
	_, list := a.call("phone", "GET", "/api/cameras", "")
	cams := list["cameras"].([]any)
	if cams[0].(map[string]any)["id"] != "cam2" || cams[1].(map[string]any)["name"] != "Front door" {
		t.Errorf("cameras = %v, want cam2 first and cam1 renamed", cams)
	}
	_, view := a.call("phone", "GET", "/api/settings", "")
	c2 := view["settings"].(map[string]any)["cameras"].(map[string]any)["cam2"].(map[string]any)
	if c2["name"] != "Cabin" || c2["order"].(float64) != 1 {
		t.Errorf("viewer settings for cam2 = %v, want the effective name Cabin and order 1", c2)
	}
	for body, want := range map[string]string{
		`{"cameras":{"cam1":{"name":"   "}}}`:                   "1 to 20 characters",
		`{"cameras":{"cam1":{"name":"abcdefghijklmnopqrstu"}}}`: "at most 20",
		`{"cameras":{"cam1":{"name":"a\u0007b"}}}`:              "control characters",
		`{"cameras":{"cam1":{"order":0}}}`:                      "from 1 to 99",
		`{"cameras":{"cam1":{"order":100}}}`:                    "from 1 to 99",
	} {
		code, out := a.call("", "PUT", "/api/settings", body)
		if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), want) {
			t.Errorf("%s: %d %v, want 400 mentioning %q", body, code, out, want)
		}
	}
}

func TestDeviceChangesTellTheMaintenanceDoor(t *testing.T) {
	a := newAPISite(t, false)
	var calls atomic.Int32
	a.srv.Use(server.Parts{OnAccessChanged: func() { calls.Add(1) }})
	a.makeViewer("tv")
	if n := calls.Load(); n != 1 {
		t.Errorf("after a role change the door was told %d times, want 1", n)
	}
	if code, _ := a.call("", "DELETE", "/api/devices/tv", ""); code != 200 && code != 204 {
		t.Fatalf("removing: HTTP %d", code)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("after removing a device the door was told %d times in all, want 2", n)
	}
}

func TestEventsSayWhetherTheyWereRecorded(t *testing.T) {
	recorded := func(site *recSite, device string) map[string]bool {
		t.Helper()
		out := decode(t, site.as(device, "/api/events?limit=10", nil))
		got := map[string]bool{}
		list, _ := out["events"].([]any)
		for _, x := range list {
			e := x.(map[string]any)
			v, ok := e["recorded"].(bool)
			if !ok {
				t.Errorf("event %v has no recorded field", e)
			}
			got[fmt.Sprint(e["kind"], " ", e["camera"], " ", e["time"])] = v
		}
		return got
	}
	site := buildRecSite(t, true, nil)
	want := map[string]bool{
		"motion cam1 2026-11-30T10:00:30Z":  true,
		"motion cam2 2026-11-30T10:00:30Z":  false,
		"offline cam1 2026-11-30T09:00:00Z": false,
		"online cam1 2026-11-30T09:30:00Z":  false,
		"offline cam1 2026-11-30T11:00:00Z": false,
	}
	if got := recorded(site, ""); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("admin: recorded = %v, want %v", got, want)
	}
	site.setRole("tv", "viewer")
	if got := recorded(site, "tv"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("viewer: recorded = %v, want %v", got, want)
	}
	for k, v := range recorded(buildRecSite(t, false, nil), "") {
		if v {
			t.Errorf("without a recorder %s says recorded", k)
		}
	}
}

func TestCheckLooksForTheCamerasNow(t *testing.T) {
	a := newAPISite(t, true)
	var searches atomic.Int32
	state := cameras.StateOffline
	a.srv.Use(server.Parts{
		Statuses: func() []cameras.Status {
			return []cameras.Status{{ID: "cam1", State: state, LastSeen: lastSeen, AddressKnown: true}}
		},
		Check: func(context.Context) { searches.Add(1); state = cameras.StateLive },
	})
	a.makeViewer("phone")
	a.home()
	code, out := a.call("phone", "POST", "/api/cameras/cam1/check", "")
	if code != 200 || out["id"] != "cam1" || out["state"] != "live" || out["name"] != "Patio" {
		t.Errorf("check as a viewer: HTTP %d %v, want cam1 live", code, out)
	}
	if _, ok := out["address"]; ok {
		t.Error("a viewer's check answer holds the camera's address")
	}
	if code, out := a.call("phone", "POST", "/api/cameras/cam1/check", ""); code != 429 || out["error"] == "" {
		t.Errorf("a second check within 5 seconds: HTTP %d %v, want 429", code, out)
	}
	if code, out := a.call("", "POST", "/api/cameras/cam2/check", ""); code != 200 || out["id"] != "cam2" || out["address"] == nil {
		t.Errorf("check from this computer: HTTP %d %v, want cam2 with its address", code, out)
	}
	if n := searches.Load(); n != 2 {
		t.Errorf("%d searches ran, want 2", n)
	}
	if code, _ := a.call("", "POST", "/api/cameras/cam9/check", ""); code != 404 {
		t.Errorf("unknown camera: HTTP %d, want 404", code)
	}
	a.call("tv", "GET", "/api/me", "")
	if code, _ := a.call("tv", "POST", "/api/cameras/cam1/check", ""); code != 403 {
		t.Errorf("pending device: HTTP %d, want 403", code)
	}
	req := httptest.NewRequest("POST", "/api/cameras/cam1/check", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	a.local.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("cross-site check: HTTP %d, want 403", rec.Code)
	}
}

func TestEventCameraNameIsForEveryone(t *testing.T) {
	a := newAPISite(t, true)
	if _, err := a.events.Add(events.Event{Kind: events.CameraRemoved, Camera: "cam9", CameraName: "Garage", Detail: "Garage was removed by Dad's phone"}); err != nil {
		t.Fatal(err)
	}
	a.makeViewer("phone")
	_, out := a.call("phone", "GET", "/api/events", "")
	if ev := out["events"].([]any)[0].(map[string]any); ev["cameraName"] != "Garage" || ev["detail"] != nil {
		t.Errorf("viewer sees %v, want the camera's name and no detail", ev)
	}
	_, out = a.call("", "GET", "/api/events", "")
	if ev := out["events"].([]any)[0].(map[string]any); ev["cameraName"] != "Garage" || ev["detail"] == nil {
		t.Errorf("admin sees %v, want the camera's name and the detail", ev)
	}
}

func TestEventDetailIsForAdminsOnly(t *testing.T) {
	a := newAPISite(t, true)
	if _, err := a.events.Add(events.Event{Kind: events.RecordingProblem, Camera: "cam1", Detail: "recording Patio keeps failing: no video arrived"}); err != nil {
		t.Fatal(err)
	}
	a.makeViewer("phone")
	_, out := a.call("phone", "GET", "/api/events", "")
	if ev := out["events"].([]any)[0].(map[string]any); ev["detail"] != nil || ev["kind"] != "recording_problem" {
		t.Errorf("viewer sees %v, want the kind without the detail", ev)
	}
	_, out = a.call("", "GET", "/api/events", "")
	if ev := out["events"].([]any)[0].(map[string]any); ev["detail"] == nil {
		t.Errorf("admin sees %v, want the detail", ev)
	}
}
