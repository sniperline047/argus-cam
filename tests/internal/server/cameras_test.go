package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/camadmin"
	"argus/internal/camcheck"
	"argus/internal/cameras"
	"argus/internal/config"
	"argus/internal/events"
	"argus/internal/recorder"
	"argus/internal/server"
	"argus/internal/settings"
)

const cameraPassword = "p"

// fakeAdmin stands in for the camera manager: it notes every call and answers as told.
type fakeAdmin struct {
	srv *server.Server

	mu     sync.Mutex
	calls  []string
	err    error
	found  []camadmin.Found
	result camcheck.Result
	bytes  int64
	block  chan struct{}
	inside chan struct{}
}

func (f *fakeAdmin) note(format string, args ...any) error {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	block, inside, err := f.block, f.inside, f.err
	f.mu.Unlock()
	if block != nil {
		inside <- struct{}{}
		<-block
	}
	return err
}

func (f *fakeAdmin) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeAdmin) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeAdmin) Search(context.Context) ([]camadmin.Found, error) {
	if err := f.note("search"); err != nil {
		return nil, err
	}
	return f.found, nil
}

func (f *fakeAdmin) Test(_ context.Context, address string) (camcheck.Result, error) {
	if err := f.note("test %s", address); err != nil {
		return camcheck.Result{}, err
	}
	return f.result, nil
}

func (f *fakeAdmin) Add(_ context.Context, address, name, by string) (config.Camera, camcheck.Result, error) {
	if err := f.note("add %s %q by %s", address, name, by); err != nil {
		return config.Camera{}, camcheck.Result{}, err
	}
	cam := config.Camera{ID: "cam3", Name: strings.TrimSpace(name), IP: address}
	f.srv.SetCameras(append(siteCameras(), cam))
	return cam, f.result, nil
}

func (f *fakeAdmin) Move(_ context.Context, id, address, by string) (camcheck.Result, error) {
	if err := f.note("move %s %s by %s", id, address, by); err != nil {
		return camcheck.Result{}, err
	}
	f.srv.SetAddress(id, address)
	return f.result, nil
}

func (f *fakeAdmin) Remove(_ context.Context, id, by string) (int64, error) {
	if err := f.note("remove %s by %s", id, by); err != nil {
		return 0, err
	}
	if id != "cam1" && id != "cam2" {
		return 0, camadmin.ErrUnknown
	}
	return f.bytes, nil
}

func siteCameras() []config.Camera {
	return []config.Camera{
		{ID: "cam1", Name: "Patio", IP: "192.0.2.1", Router: "router1"},
		{ID: "cam2", Name: "Cabin", IP: ""},
	}
}

func passed(address string) camcheck.Result {
	return camcheck.Result{Address: address, OK: true, HardwareID: "02:00:00:00:01:09", Sharp: "H265", Small: "H264", Checks: []camcheck.Check{
		{Step: "reach", OK: true, Detail: camcheck.ReachOK},
		{Step: "signin", OK: true, Detail: camcheck.SignInOK},
		{Step: "video", OK: true, Detail: camcheck.VideoOK},
	}}
}

// newCameraSite is the API site with a fake camera manager behind the camera routes, and devices in every role.
func newCameraSite(t *testing.T) (*apiSite, *fakeAdmin) {
	t.Helper()
	a := newAPISite(t, false)
	admin := &fakeAdmin{srv: a.srv, result: passed("192.0.2.20"), inside: make(chan struct{}, 8)}
	choices, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), []string{"cam1", "cam2"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	a.srv.Use(server.Parts{
		Statuses: func() []cameras.Status {
			return []cameras.Status{{ID: "cam1", State: cameras.StateLive, AddressKnown: true}}
		},
		Settings: choices,
		Cameras:  admin,
	})
	a.call("pending", "GET", "/api/me", "")
	a.setRole("viewer", "viewer")
	a.setRole("admin", "admin")
	a.setRole("blocked", "blocked")
	return a, admin
}

var cameraRoutes = []struct{ method, path, body string }{
	{"POST", "/api/cameras/search", ""},
	{"POST", "/api/cameras/test", `{"address":"192.0.2.20"}`},
	{"POST", "/api/cameras", `{"address":"192.0.2.20","name":"Garage"}`},
	{"PATCH", "/api/cameras/cam1", `{"address":"192.0.2.21"}`},
	{"DELETE", "/api/cameras/cam1", ""},
}

func TestCameraRoutesAreForAdminsOnly(t *testing.T) {
	a, admin := newCameraSite(t)
	for _, r := range cameraRoutes {
		for _, who := range []string{"viewer", "pending", "blocked"} {
			rec := a.raw(who, r.method, r.path, r.body, map[string]string{"Origin": "https://" + remoteHost, "Content-Type": "application/json"})
			if rec.Code != 403 {
				t.Errorf("%s %s as a %s device: HTTP %d, want 403", r.method, r.path, who, rec.Code)
			}
			for _, leak := range []string{"192.0.2", "Patio", "Garage", "checks", "found"} {
				if strings.Contains(rec.Body.String(), leak) {
					t.Errorf("%s %s as a %s device: the refusal says %q", r.method, r.path, who, rec.Body.String())
				}
			}
		}
	}
	if got := admin.seen(); len(got) != 0 {
		t.Fatalf("a device that is not an admin reached the camera manager: %q", got)
	}

	want := map[string]int{"POST /api/cameras": 201}
	for _, who := range []string{"admin", ""} {
		for _, r := range cameraRoutes {
			a.srv.SetCameras(siteCameras())
			code, _ := a.call(who, r.method, r.path, r.body)
			status := 200
			if w, ok := want[r.method+" "+r.path]; ok {
				status = w
			}
			if code != status {
				t.Errorf("%s %s as admin %q: HTTP %d, want %d", r.method, r.path, who, code, status)
			}
		}
	}
	got := admin.seen()
	wantCalls := []string{
		"search", "test 192.0.2.20", `add 192.0.2.20 "Garage" by admin-name`, "move cam1 192.0.2.21 by admin-name", "remove cam1 by admin-name",
		"search", "test 192.0.2.20", `add 192.0.2.20 "Garage" by this computer`, "move cam1 192.0.2.21 by this computer", "remove cam1 by this computer",
	}
	if !slices.Equal(got, wantCalls) {
		t.Errorf("the camera manager was asked %q, want %q", got, wantCalls)
	}
}

func TestCameraRoutesKeepTheHostAndOriginChecks(t *testing.T) {
	a, admin := newCameraSite(t)
	for _, r := range cameraRoutes {
		for name, header := range map[string]map[string]string{
			"no origin":         {},
			"another site":      {"Origin": "https://evil.example"},
			"the local page":    {"Origin": "http://127.0.0.1:8080"},
			"cross-site marked": {"Origin": "https://" + remoteHost, "Sec-Fetch-Site": "cross-site"},
		} {
			if rec := a.raw("admin", r.method, r.path, r.body, header); rec.Code != 403 {
				t.Errorf("%s %s with %s: HTTP %d, want 403", r.method, r.path, name, rec.Code)
			}
		}
		if code := a.toHost("evil.example", r.method, r.path, r.body); code != 421 {
			t.Errorf("%s %s for another host: HTTP %d, want 421", r.method, r.path, code)
		}
	}
	if got := admin.seen(); len(got) != 0 {
		t.Errorf("a request that failed the host or origin check reached the camera manager: %q", got)
	}
}

// toHost sends a request from the admin device that names another host, with a matching origin.
func (a *apiSite) toHost(host, method, path, body string) int {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	req.Header.Set("Origin", "https://"+host)
	req.Header.Set("X-Test-Device", "admin")
	rec := httptest.NewRecorder()
	a.remote.ServeHTTP(rec, req)
	return rec.Code
}

func noVideoFetch(context.Context, string, url.Values) (io.ReadCloser, error) {
	return nil, errors.New("no video in this test")
}

func TestCameraSearchAndTestAnswers(t *testing.T) {
	a, admin := newCameraSite(t)
	admin.found = []camadmin.Found{{Address: "192.0.2.20", Label: "IPC-2000"}, {Address: "192.0.2.31", Label: ""}}
	rec := a.raw("", "POST", "/api/cameras/search", "", map[string]string{"Origin": "http://127.0.0.1:8080"})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"found":[{"address":"192.0.2.20","label":"IPC-2000"},{"address":"192.0.2.31","label":""}]}` {
		t.Errorf("search: HTTP %d %s", rec.Code, rec.Body)
	}
	admin.found = nil
	rec = a.raw("", "POST", "/api/cameras/search", "", map[string]string{"Origin": "http://127.0.0.1:8080"})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"found":[]}` {
		t.Errorf("a search that finds nothing: HTTP %d %s, want an empty list", rec.Code, rec.Body)
	}

	rec = a.raw("", "POST", "/api/cameras/test", `{"address":"192.0.2.20"}`, map[string]string{"Origin": "http://127.0.0.1:8080"})
	want := `{"address":"192.0.2.20","ok":true,"checks":[{"step":"reach","ok":true,"detail":"The camera answers at this address."},` +
		`{"step":"signin","ok":true,"detail":"The camera accepted the sign-in."},{"step":"video","ok":true,"detail":"Both video streams are there."}],` +
		`"hardwareId":"02:00:00:00:01:09","sharp":"H265","small":"H264"}`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("test: HTTP %d\n%s\nwant\n%s", rec.Code, rec.Body, want)
	}

	admin.result = camcheck.Result{Address: "192.0.2.20", Checks: []camcheck.Check{
		{Step: "reach", Detail: camcheck.ReachFailed}, {Step: "signin", Detail: camcheck.SignInSkipped}, {Step: "video", Detail: camcheck.VideoSkipped}}}
	code, out := a.call("", "POST", "/api/cameras/test", `{"address":"192.0.2.20"}`)
	if code != 200 || out["ok"] != false || out["hardwareId"] != "" || out["sharp"] != "" || len(out["checks"].([]any)) != 3 {
		t.Errorf("a test that fails is still a 200 answer: HTTP %d %v", code, out)
	}
}

func TestCameraRefusalsBecomeTheRightAnswers(t *testing.T) {
	a, admin := newCameraSite(t)
	failed := camcheck.Result{Address: "192.0.2.20", Checks: []camcheck.Check{
		{Step: "reach", OK: true, Detail: camcheck.ReachOK}, {Step: "signin", Detail: camcheck.SignInRefused}, {Step: "video", Detail: camcheck.VideoSkipped}}}
	for name, tc := range map[string]struct {
		err    error
		status int
		say    string
	}{
		"away":            {camadmin.ErrAway, 409, "Argus is away from home, so it cannot reach the cameras"},
		"away, wrapped":   {fmt.Errorf("adding: %w", camadmin.ErrAway), 409, "Argus is away from home, so it cannot reach the cameras"},
		"bad address":     {&camadmin.Refused{Reason: "that is the address of the home router, not of a camera"}, 400, "that is the address of the home router, not of a camera"},
		"address taken":   {&camadmin.Refused{Reason: "another camera in the list already has that address", Conflict: true}, 409, "another camera in the list already has that address"},
		"the limit":       {camadmin.ErrFull, 409, "there are already 16 cameras"},
		"failed test":     {&camadmin.Failed{Result: failed}, 409, camcheck.SignInRefused},
		"unknown camera":  {camadmin.ErrUnknown, 404, "unknown camera"},
		"search not sent": {fmt.Errorf("searching: %w", camadmin.ErrSearch), 502, "Argus could not look for cameras just now; try again, or enter the address instead"},
		"something broke": {errors.New("saving the camera list: open /state/.cameras-123: permission denied; password " + cameraPassword + "-in-an-error"), 500, server.CameraNotSaved},
	} {
		admin.fail(tc.err)
		for _, r := range cameraRoutes {
			if name == "unknown camera" && r.method == "POST" {
				continue
			}
			rec := a.raw("", r.method, r.path, r.body, map[string]string{"Origin": "http://127.0.0.1:8080"})
			var out map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if rec.Code != tc.status || out["error"] != tc.say {
				t.Errorf("%s, %s %s: HTTP %d %s, want %d %q", name, r.method, r.path, rec.Code, rec.Body, tc.status, tc.say)
			}
			if name == "failed test" {
				checks, _ := out["checks"].([]any)
				if len(checks) != 3 || checks[1].(map[string]any)["detail"] != camcheck.SignInRefused {
					t.Errorf("%s %s: a failed test must come with its checks: %s", r.method, r.path, rec.Body)
				}
			} else if len(out) != 1 {
				t.Errorf("%s, %s %s: the answer holds more than the error: %s", name, r.method, r.path, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "/state/") || strings.Contains(rec.Body.String(), "-in-an-error") {
				t.Errorf("%s %s: the answer gives away what went wrong inside: %s", r.method, r.path, rec.Body)
			}
		}
	}
}

func TestCameraRequestsThatCannotBeRead(t *testing.T) {
	a, admin := newCameraSite(t)
	for _, r := range cameraRoutes {
		if r.body == "" {
			continue
		}
		for name, body := range map[string]string{
			"nothing":          "",
			"not JSON":         "address=192.0.2.20",
			"an unknown field": `{"address":"192.0.2.20","password":"x"}`,
			"a number":         `{"address":3232235796}`,
			"a list":           `["192.0.2.20"]`,
			"two values":       `{"address":"192.0.2.20"}{"address":"192.0.2.21"}`,
			"too large":        `{"address":"` + strings.Repeat("1", 2000) + `"}`,
		} {
			code, out := a.call("", r.method, r.path, body)
			if code != 400 || out["error"] == nil {
				t.Errorf("%s %s with %s: HTTP %d %v, want 400", r.method, r.path, name, code, out)
			}
		}
	}
	if code, _ := a.call("", "POST", "/api/cameras/test", `{"address":"192.0.2.20","name":"Garage"}`); code != 400 {
		t.Errorf("a name sent with a test: HTTP %d, want 400", code)
	}
	if code, _ := a.call("", "PATCH", "/api/cameras/cam1", `{"address":"192.0.2.20","name":"Garage"}`); code != 400 {
		t.Errorf("a name sent with an address change: HTTP %d, want 400 (renaming is done in the settings)", code)
	}
	if got := admin.seen(); len(got) != 0 {
		t.Errorf("a request that could not be read reached the camera manager: %q", got)
	}

	if code, out := a.call("", "PATCH", "/api/cameras/cam9", `{"address":"192.0.2.20"}`); code != 404 || out["error"] != "unknown camera" {
		t.Errorf("changing an unknown camera: HTTP %d %v", code, out)
	}
	if code, out := a.call("", "DELETE", "/api/cameras/cam9", ""); code != 404 || out["error"] != "unknown camera" {
		t.Errorf("removing an unknown camera: HTTP %d %v", code, out)
	}
	for _, path := range []string{"/api/cameras/", "/api/cameras/cam1/extra", "/api/cameras/search/more"} {
		for _, method := range []string{"PATCH", "DELETE"} {
			if code, _ := a.call("", method, path, `{"address":"192.0.2.20"}`); code != 404 {
				t.Errorf("%s %s: HTTP %d, want 404", method, path, code)
			}
		}
	}
	for _, method := range []string{"GET", "PUT", "PATCH", "DELETE"} {
		for _, path := range []string{"/api/cameras/search", "/api/cameras/test"} {
			code, _ := a.call("", method, path, "")
			if method == "PATCH" || method == "DELETE" {
				if code != 404 {
					t.Errorf("%s %s: HTTP %d, want 404 (no camera has that name)", method, path, code)
				}
				continue
			}
			if code == 200 || code == 201 {
				t.Errorf("%s %s: HTTP %d, want a refusal", method, path, code)
			}
		}
	}
}

func TestAddedCameraIsAnsweredAsTheListGivesIt(t *testing.T) {
	a, admin := newCameraSite(t)
	a.home()
	rec := a.raw("", "POST", "/api/cameras", `{"address":"192.0.2.20","name":" Garage "}`, map[string]string{"Origin": "http://127.0.0.1:8080"})
	if rec.Code != 201 {
		t.Fatalf("add: HTTP %d %s", rec.Code, rec.Body)
	}
	var added map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	_, list := a.call("", "GET", "/api/cameras", "")
	var entry map[string]any
	for _, c := range list["cameras"].([]any) {
		if c.(map[string]any)["id"] == "cam3" {
			entry = c.(map[string]any)
		}
	}
	if entry == nil {
		t.Fatalf("the added camera is not in GET /api/cameras: %v", list)
	}
	want, _ := json.Marshal(entry)
	got, _ := json.Marshal(added)
	if string(got) != string(want) {
		t.Errorf("the add answered\n%s\nbut the list gives\n%s", got, want)
	}
	if added["name"] != "Garage" || added["address"] != "192.0.2.20" || added["sd"] != "cam3_sd" || added["hd"] != "cam3_hd" || added["recordedBytes"] != float64(0) {
		t.Errorf("the added camera: %v", added)
	}
	if got := admin.seen(); !slices.Equal(got, []string{`add 192.0.2.20 " Garage " by this computer`}) {
		t.Errorf("the camera manager was asked %q", got)
	}

	code, moved := a.call("", "PATCH", "/api/cameras/cam1", `{"address":"192.0.2.77"}`)
	if code != 200 || moved["id"] != "cam1" || moved["address"] != "192.0.2.77" || moved["name"] != "Patio" {
		t.Errorf("address change: HTTP %d %v", code, moved)
	}

	admin.bytes = 123456
	rec = a.raw("", "DELETE", "/api/cameras/cam2", "", map[string]string{"Origin": "http://127.0.0.1:8080"})
	var removed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &removed)
	if rec.Code != 200 || len(removed) != 2 || removed["removed"] != "cam2" || removed["recordingsDeletedBytes"] != float64(123456) {
		t.Errorf("remove: HTTP %d %s", rec.Code, rec.Body)
	}
}

func TestOneSearchOrTestAtATimePerDevice(t *testing.T) {
	a, admin := newCameraSite(t)
	admin.mu.Lock()
	admin.block = make(chan struct{})
	admin.mu.Unlock()
	type answer struct {
		who  string
		code int
	}
	done := make(chan answer, 4)
	ask := func(who, method, path, body string) {
		go func() {
			code, _ := a.call(who, method, path, body)
			done <- answer{who, code}
		}()
	}
	ask("admin", "POST", "/api/cameras/search", "")
	<-admin.inside

	for _, r := range cameraRoutes[:4] {
		code, out := a.call("admin", r.method, r.path, r.body)
		if code != 429 || out["error"] != server.CameraBusy {
			t.Errorf("%s %s while the same device is searching: HTTP %d %v, want 429", r.method, r.path, code, out)
		}
	}
	ask("", "POST", "/api/cameras/test", `{"address":"192.0.2.20"}`)
	<-admin.inside
	if code, _ := a.call("", "POST", "/api/cameras/search", ""); code != 429 {
		t.Errorf("a second request from this computer: HTTP %d, want 429", code)
	}
	if got := admin.seen(); !slices.Equal(got, []string{"search", "test 192.0.2.20"}) {
		t.Errorf("the camera manager was asked %q; refused requests must not reach it", got)
	}

	close(admin.block)
	for range 2 {
		select {
		case got := <-done:
			if got.code != 200 {
				t.Errorf("the request of %q that was let in: HTTP %d", got.who, got.code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a request that was let in never finished")
		}
	}
	admin.mu.Lock()
	admin.block = nil
	admin.mu.Unlock()
	if code, _ := a.call("admin", "POST", "/api/cameras/search", ""); code != 200 {
		t.Errorf("after the first search finished: HTTP %d, want 200", code)
	}
	admin.fail(camadmin.ErrAway)
	a.call("admin", "POST", "/api/cameras/search", "")
	admin.fail(nil)
	if code, _ := a.call("admin", "POST", "/api/cameras/search", ""); code != 200 {
		t.Errorf("after a refused search: HTTP %d, want 200", code)
	}
}

func TestCameraRoutesWithoutAManager(t *testing.T) {
	a := newAPISite(t, true)
	for _, r := range cameraRoutes {
		code, out := a.call("", r.method, r.path, r.body)
		if code != 503 || out["error"] != server.CamerasNotSetUp {
			t.Errorf("%s %s with no camera manager: HTTP %d %v, want 503", r.method, r.path, code, out)
		}
	}
}

func TestRecordedBytesAreForAdminsAndTheListCanChange(t *testing.T) {
	a, _ := newCameraSite(t)
	root := filepath.Join(t.TempDir(), "recordings")
	day := filepath.Join(root, "cam1", "2026-12-01")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day, "20261201T100000Z-60.mp4"), make([]byte, 1234), 0o600); err != nil {
		t.Fatal(err)
	}
	choices, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), []string{"cam1", "cam2"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: siteCameras(), Location: time.UTC, Stream: "sd", Settings: choices.Get,
		AtHome: func() bool { return true }, Live: func(string) bool { return true }, Logf: func(string, ...any) {},
		Fetch: noVideoFetch})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close() })
	history, err := events.Open(filepath.Join(t.TempDir(), "events.jsonl"), 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	a.srv.Use(server.Parts{Settings: choices, Recorder: rec, Events: history})

	_, out := a.call("admin", "GET", "/api/cameras", "")
	list := out["cameras"].([]any)
	if got := list[0].(map[string]any)["recordedBytes"]; got != float64(1234) {
		t.Errorf("an admin sees recordedBytes %v for cam1, want 1234", got)
	}
	if got := list[1].(map[string]any)["recordedBytes"]; got != float64(0) {
		t.Errorf("an admin sees recordedBytes %v for a camera with no recordings, want 0", got)
	}
	_, out = a.call("viewer", "GET", "/api/cameras", "")
	for _, c := range out["cameras"].([]any) {
		entry := c.(map[string]any)
		if _, ok := entry["recordedBytes"]; ok {
			t.Errorf("a viewer sees recordedBytes: %v", entry)
		}
		if _, ok := entry["address"]; ok {
			t.Errorf("a viewer sees a camera address: %v", entry)
		}
	}

	a.srv.SetCameras([]config.Camera{{ID: "cam2", Name: "Cabin", IP: "192.0.2.2"}, {ID: "cam5", Name: "Shed", IP: "192.0.2.5"}})
	_, out = a.call("", "GET", "/api/cameras", "")
	var ids []string
	for _, c := range out["cameras"].([]any) {
		ids = append(ids, c.(map[string]any)["id"].(string))
	}
	if !slices.Equal(ids, []string{"cam2", "cam5"}) {
		t.Errorf("after the list changed GET /api/cameras lists %v", ids)
	}
	for path, want := range map[string]int{
		"/api/events?camera=cam1":                             400,
		"/api/events?camera=cam5":                             200,
		"/api/recordings/days?camera=cam1":                    400,
		"/api/recordings/days?camera=cam5":                    200,
		"/rtc/api/ws?src=cam1_sd":                             404,
		"/rtc/api/ws?src=cam5_hd":                             400,
		"/api/motion/debug?camera=cam1":                       400,
		"/api/recordings/segments?camera=cam1&day=2026-12-01": 400,
	} {
		if rec := a.raw("", "GET", path, "", nil); rec.Code != want {
			t.Errorf("GET %s after cam1 was removed and cam5 added: HTTP %d, want %d", path, rec.Code, want)
		}
	}
	if code, _ := a.call("", "POST", "/api/cameras/cam1/check", ""); code != 404 {
		t.Errorf("checking a removed camera: HTTP %d, want 404", code)
	}
}
