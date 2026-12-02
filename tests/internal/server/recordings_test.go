package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/events"
	"argus/internal/netguard"
	"argus/internal/recorder"
	"argus/internal/server"
	"argus/internal/settings"
)

type recSite struct {
	t    *testing.T
	page http.Handler
	root string
}

func newRecSite(t *testing.T, withRecorder bool) *recSite {
	t.Helper()
	return buildRecSite(t, withRecorder, nil)
}

func buildRecSite(t *testing.T, withRecorder bool, adjust func(*server.Parts)) *recSite {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "recordings")
	for _, name := range []string{"100000", "100100", "100200"} {
		p := filepath.Join(root, "cam1", "2026-11-30", "20261130T"+name+"Z-60.mp4")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("segment "+name+" 0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		start, _ := time.ParseInLocation("2006-01-02 150405", "2026-11-30 "+name, time.UTC)
		_ = os.Chtimes(p, start.Add(time.Minute), start.Add(time.Minute))
	}
	cfg := &config.Config{
		Cameras:  []config.Camera{{ID: "cam1", Name: "Patio", IP: "192.0.2.1"}, {ID: "cam2", Name: "Cabin", IP: "192.0.2.2"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80, RTSPPathHD: "/hd", RTSPPathSD: "/sd", Location: time.UTC,
	}
	guard, _ := netguard.New("", "")
	devices, err := access.Open(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	history, err := events.Open(filepath.Join(dir, "events.jsonl"), 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, e := range []events.Event{
		{Time: at("2026-11-30T09:00:00Z"), Kind: events.Offline, Camera: "cam1"},
		{Time: at("2026-11-30T09:30:00Z"), Kind: events.Online, Camera: "cam1"},
		{Time: at("2026-11-30T10:00:30Z"), Kind: events.Motion, Camera: "cam1"},
		{Time: at("2026-11-30T11:00:00Z"), Kind: events.Offline, Camera: "cam1"},
		{Time: at("2026-11-30T10:00:30Z"), Kind: events.Motion, Camera: "cam2"},
	} {
		if _, err := history.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	srv := server.New(cfg, &engine.Engine{}, guard, devices, func(string, ...any) {})
	parts := server.Parts{Events: history}
	if withRecorder {
		set := settings.Defaults([]string{"cam1", "cam2"}, "log")
		rec, err := recorder.New(recorder.Options{Root: root, Cameras: cfg.Cameras, Location: time.UTC, Stream: "sd", CapBytes: 1 << 30,
			Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
			Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
			Logf:  func(string, ...any) {}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { rec.Close() })
		parts.Recorder = rec
	}
	if adjust != nil {
		adjust(&parts)
	}
	srv.Use(parts)
	page := srv.Handler(server.Site{Scheme: "https", Hosts: []string{remoteHost}, Identify: func(r *http.Request) (server.Caller, error) {
		if r.Header.Get("X-Test-Device") == "" {
			return server.Caller{Local: true}, nil
		}
		return server.Caller{DeviceID: r.Header.Get("X-Test-Device"), DeviceName: "d"}, nil
	}})
	return &recSite{t: t, page: page, root: root}
}

func (s *recSite) get(path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = remoteHost
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.page.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

func TestRecordingsNotSetUpAnswer404(t *testing.T) {
	s := newRecSite(t, false)
	for _, p := range []string{"/api/recordings/status", "/api/recordings/days?camera=cam1", "/api/recordings/segments/x/video"} {
		if rec := s.get(p, nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "not set up") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
}

func TestRecordingListsAndStatus(t *testing.T) {
	s := newRecSite(t, true)
	st := decode(t, s.get("/api/recordings/status", nil))
	if st["enabled"] != false || st["hasRecordings"] != true || st["recordingNow"] != false || st["mode"] != "off" || st["cloud"] != "off" || st["usedBytes"].(float64) <= 0 ||
		st["oldest"] != "2026-11-30T10:00:00Z" || st["capBytes"].(float64) != 1<<30 {
		t.Errorf("status = %v", st)
	}
	days := decode(t, s.get("/api/recordings/days?camera=cam1", nil))
	if d := days["days"].([]any); len(d) != 1 || d[0] != "2026-11-30" {
		t.Errorf("days = %v", days)
	}
	if d := decode(t, s.get("/api/recordings/days?camera=cam2", nil))["days"].([]any); len(d) != 0 {
		t.Errorf("cam2 days = %v, want an empty list", d)
	}
	out := decode(t, s.get("/api/recordings/segments?camera=cam1&day=2026-11-30", nil))
	segs := out["segments"].([]any)
	if len(segs) != 3 {
		t.Fatalf("segments = %v", segs)
	}
	first := segs[0].(map[string]any)
	if first["id"] != "cam1-20261130T100000Z" || first["start"] != "2026-11-30T10:00:00.000Z" || first["end"] != "2026-11-30T10:01:00.000Z" || first["skip"] != 0.0 {
		t.Errorf("first segment = %v", first)
	}
	if m := out["motion"].([]any); len(m) != 1 || m[0].(map[string]any)["time"] != "2026-11-30T10:00:30Z" {
		t.Errorf("motion = %v, want only cam1's", m)
	}
	off := out["offline"].([]any)
	if len(off) != 2 || off[0].(map[string]any)["end"] != "2026-11-30T09:30:00Z" || off[1].(map[string]any)["end"] != nil {
		t.Errorf("offline = %v, want one closed span and one still open", off)
	}
	for _, q := range []string{"camera=cam9&day=2026-11-30", "camera=cam1&day=30-11-2026", "camera=cam1", "day=2026-11-30"} {
		if rec := s.get("/api/recordings/segments?"+q, nil); rec.Code != 400 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

func TestSegmentVideoWithRangeAndSafeIDs(t *testing.T) {
	s := newRecSite(t, true)
	rec := s.get("/api/recordings/segments/cam1-20261130T100100Z/video", map[string]string{"Range": "bytes=0-6"})
	if rec.Code != 206 || rec.Body.String() != "segment" || rec.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("range request: %d %q %s", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	if rec := s.get("/api/recordings/segments/cam1-20261130T100100Z/video", nil); rec.Code != 200 || rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("whole file: %d, Accept-Ranges %q", rec.Code, rec.Header().Get("Accept-Ranges"))
	}
	for _, id := range []string{"cam1-20261130T235959Z", "..%2F..%2Fdevices.json", "cam1-20261130T100100Z.mp4", "%2e%2e", "cam1-2026113-100100"} {
		if rec := s.get("/api/recordings/segments/"+id+"/video", nil); rec.Code != 404 {
			t.Errorf("id %s: %d", id, rec.Code)
		}
	}
	if rec := s.get("/api/recordings/segments/cam1-20261130T100100Z/video", map[string]string{"X-Test-Device": "stranger"}); rec.Code != 403 {
		t.Errorf("pending device watching a recording: %d", rec.Code)
	}
}

func TestClipDownloads(t *testing.T) {
	s := newRecSite(t, true)
	one := s.get("/api/recordings/clip?camera=cam1&from=2026-11-30T10:00:10Z&to=2026-11-30T10:00:50Z", nil)
	if one.Code != 200 || one.Header().Get("Content-Type") != "video/mp4" || !strings.Contains(one.Header().Get("Content-Disposition"), "attachment") ||
		!strings.HasPrefix(one.Body.String(), "segment 100000") {
		t.Errorf("one-segment clip: %d %v %q", one.Code, one.Header(), one.Body.String())
	}
	many := s.get("/api/recordings/clip?camera=cam1&from=2026-11-30T10:00:30Z&to=2026-11-30T10:02:30Z", nil)
	if many.Code != 200 || many.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("multi-segment clip: %d %v", many.Code, many.Header())
	}
	zr, err := zip.NewReader(bytes.NewReader(many.Body.Bytes()), int64(many.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "2026-11-30-100000.mp4,2026-11-30-100100.mp4,2026-11-30-100200.mp4" {
		t.Errorf("zip holds %v", names)
	}
	for q, want := range map[string]int{
		"camera=cam1&from=2026-11-30T10:00:00Z&to=2026-11-30T10:11:00Z": 400,
		"camera=cam1&from=2026-11-30T10:05:00Z&to=2026-11-30T10:00:00Z": 400,
		"camera=cam1&from=yesterday&to=2026-11-30T10:00:00Z":            400,
		"camera=cam9&from=2026-11-30T10:00:00Z&to=2026-11-30T10:01:00Z": 400,
		"camera=cam1&from=2026-11-30T12:00:00Z&to=2026-11-30T12:01:00Z": 404,
	} {
		if rec := s.get("/api/recordings/clip?"+q, nil); rec.Code != want {
			t.Errorf("%s: %d, want %d", q, rec.Code, want)
		}
	}
}

func (s *recSite) as(device, path string, headers map[string]string) *httptest.ResponseRecorder {
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	if device != "" {
		h["X-Test-Device"] = device
	}
	return s.get(path, h)
}

func (s *recSite) setRole(device, role string) {
	s.t.Helper()
	s.as(device, "/api/me", nil)
	req := httptest.NewRequest("POST", "/api/devices/"+device+"/role", strings.NewReader(`{"role":"`+role+`"}`))
	req.Host = remoteHost
	req.Header.Set("Origin", "https://"+remoteHost)
	rec := httptest.NewRecorder()
	s.page.ServeHTTP(rec, req)
	if rec.Code != 200 {
		s.t.Fatalf("setting %s to %s: %d %s", device, role, rec.Code, rec.Body.String())
	}
}

func (s *recSite) noPaths(what string, rec *httptest.ResponseRecorder) {
	s.t.Helper()
	body := rec.Body.String()
	for _, leak := range []string{s.root, filepath.Dir(s.root), "/var/", "/private/", "/Users/", "/tmp/", ".mp4.part", "recordings/cam1"} {
		if strings.Contains(body, leak) {
			s.t.Errorf("%s: the answer shows a file system path (%s): %.200s", what, leak, body)
		}
	}
	for _, v := range rec.Header() {
		for _, h := range v {
			if strings.Contains(h, s.root) {
				s.t.Errorf("%s: a header shows a file system path: %s", what, h)
			}
		}
	}
}

var recRoutes = []string{
	"/api/recordings/status",
	"/api/recordings/days?camera=cam1",
	"/api/recordings/segments?camera=cam1&day=2026-11-30",
	"/api/recordings/segments/cam1-20261130T100000Z/video",
	"/api/recordings/clip?camera=cam1&from=2026-11-30T10:00:10Z&to=2026-11-30T10:00:50Z",
}

func TestRecordingRoutesForEveryRole(t *testing.T) {
	s := newRecSite(t, true)
	s.as("pending", "/api/me", nil)
	s.setRole("viewer", "viewer")
	s.setRole("admin", "admin")
	s.setRole("blocked", "blocked")
	for _, path := range recRoutes {
		for who, want := range map[string]int{"": 200, "admin": 200, "viewer": 200, "pending": 403, "blocked": 403} {
			rec := s.as(who, path, nil)
			if rec.Code != want {
				t.Errorf("%s as %q: %d, want %d", path, who, rec.Code, want)
			}
			if want == 403 && (strings.Contains(rec.Body.String(), "segment ") || rec.Header().Get("Content-Disposition") != "") {
				t.Errorf("%s as %q: a refused device got video", path, who)
			}
			s.noPaths(path+" as "+who, rec)
		}
	}
}

func TestEveryRecordingRouteAnswers404WhenNotSetUp(t *testing.T) {
	s := newRecSite(t, false)
	for _, path := range recRoutes {
		rec := s.get(path, nil)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "not set up") {
			t.Errorf("%s without a recorder: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	s.setRole("viewer", "viewer")
	if rec := s.as("viewer", "/api/recordings/status", nil); rec.Code != 404 {
		t.Errorf("a viewer without a recorder: %d", rec.Code)
	}
	s.as("pending", "/api/me", nil)
	if rec := s.as("pending", "/api/recordings/status", nil); rec.Code != 403 {
		t.Errorf("a pending device learns whether recording is set up: %d", rec.Code)
	}
}

func TestHostileSegmentIDs(t *testing.T) {
	s := newRecSite(t, true)
	outside := filepath.Join(filepath.Dir(s.root), "secret.mp4")
	if err := os.WriteFile(outside, []byte("must never be served"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		"..",
		"..%2F..%2Fsecret.mp4",
		"..%252F..%252Fsecret.mp4",
		"%2Fetc%2Fpasswd",
		"%2F" + url.PathEscape(outside[1:]),
		"cam1%2F2026-11-30%2F100000.mp4",
		"cam1-20261130T100000Z%00",
		"cam1-20261130T100000Z%00.mp4",
		"cam2-20261130T100000Z",
		"CAM1-20261130-100000",
		"cam1-20261130-1000000",
		"cam1_20261130_100000",
		"cam1-20261130T100000Z%20",
		"cam1-20261130T100000Z%0A",
		"cam1--20261130-100000",
		"-20261130-100000",
		"cam1-20261130T100000Z-extra",
		"cam1-20261131T100000Z",
		strings.Repeat("a", 5000) + "-20261130-100000",
	} {
		rec := s.get("/api/recordings/segments/"+id+"/video", nil)
		if rec.Code == 200 || rec.Code == 206 {
			t.Errorf("id %.60s was served: %d", id, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "must never be served") || strings.Contains(rec.Body.String(), "segment 1") {
			t.Errorf("id %.60s returned file contents", id)
		}
		s.noPaths("id "+id[:min(len(id), 60)], rec)
	}
	for _, p := range []string{
		"/api/recordings/segments/../../secret.mp4/video",
		"/api/recordings/segments/cam1-20261130T100000Z/video/../../../devices",
		"/api/recordings/segments//video",
		"/api/recordings/segments/cam1-20261130T100000Z",
		"/api/recordings/segments/cam1-20261130T100000Z/video.mp4",
	} {
		req := httptest.NewRequest("GET", "https://"+remoteHost+"/", nil)
		req.URL.Path = p
		req.URL.RawPath = ""
		req.Host = remoteHost
		rec := httptest.NewRecorder()
		s.page.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "must never be served") || (rec.Code == 200 && strings.HasPrefix(rec.Body.String(), "segment")) {
			t.Errorf("path %s served a file: %d", p, rec.Code)
		}
		s.noPaths("path "+p, rec)
	}
}

func TestRangeEdgeCases(t *testing.T) {
	s := newRecSite(t, true)
	const path = "/api/recordings/segments/cam1-20261130T100100Z/video"
	whole := "segment 100100 0123456789"
	for _, tc := range []struct {
		rng  string
		code int
		body string
	}{
		{"bytes=0-0", 206, "s"},
		{"bytes=0-6", 206, "segment"},
		{"bytes=-4", 206, "6789"},
		{"bytes=15-", 206, whole[15:]},
		{"bytes=0-99999", 206, whole},
		{fmt.Sprintf("bytes=%d-", len(whole)-1), 206, "9"},
		{fmt.Sprintf("bytes=%d-", len(whole)), 416, ""},
		{"bytes=1000-2000", 416, ""},
		{"bytes=5-2", 416, ""},
		{"bytes=abc", 416, ""},
		{"items=0-5", 416, ""},
		{"", 200, whole},
	} {
		h := map[string]string{}
		if tc.rng != "" {
			h["Range"] = tc.rng
		}
		rec := s.get(path, h)
		if rec.Code != tc.code {
			t.Errorf("Range %q: %d, want %d", tc.rng, rec.Code, tc.code)
			continue
		}
		if tc.body != "" && rec.Body.String() != tc.body {
			t.Errorf("Range %q: body %q, want %q", tc.rng, rec.Body.String(), tc.body)
		}
		if tc.code == 206 && rec.Header().Get("Content-Range") == "" {
			t.Errorf("Range %q: no Content-Range", tc.rng)
		}
		if tc.code != 416 && rec.Header().Get("Content-Type") != "video/mp4" {
			t.Errorf("Range %q: Content-Type %q", tc.rng, rec.Header().Get("Content-Type"))
		}
	}
	multi := s.get(path, map[string]string{"Range": "bytes=0-1,4-5"})
	if multi.Code != 206 || !strings.HasPrefix(multi.Header().Get("Content-Type"), "multipart/byteranges") {
		t.Errorf("two ranges: %d %s", multi.Code, multi.Header().Get("Content-Type"))
	}
	head := httptest.NewRequest("HEAD", path, nil)
	head.Host = remoteHost
	rec := httptest.NewRecorder()
	s.page.ServeHTTP(rec, head)
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != fmt.Sprint(len(whole)) {
		t.Errorf("HEAD: %d, %d bytes of body, length %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
}

func TestClipLimitIsCheckedBeforeAnySearch(t *testing.T) {
	s := newRecSite(t, true)
	for q, want := range map[string]int{
		"camera=cam1&from=2026-11-30T10:00:00Z&to=2026-11-30T10:10:00Z":        200,
		"camera=cam1&from=2026-11-30T10:00:00Z&to=2026-11-30T10:10:01Z":        400,
		"camera=cam2&from=2026-11-30T10:00:00Z&to=2026-11-30T10:10:01Z":        400,
		"camera=cam2&from=2000-01-01T00:00:00Z&to=2099-01-01T00:00:00Z":        400,
		"camera=cam1&from=2026-11-30T10:00:00Z&to=2026-11-30T10:00:00Z":        400,
		"camera=cam1&from=2026-11-30T15:30:00%2B05:30&to=2026-11-30T10:01:00Z": 200,
		"camera=cam1&from=2026-11-30T10:00:00&to=2026-11-30T10:01:00Z":         400,
		"camera=cam1&to=2026-11-30T10:01:00Z":                                  400,
		"camera=&from=2026-11-30T10:00:00Z&to=2026-11-30T10:01:00Z":            400,
		"camera=cam2&from=2026-11-30T10:00:00Z&to=2026-11-30T10:01:00Z":        404,
	} {
		rec := s.get("/api/recordings/clip?"+q, nil)
		if rec.Code != want {
			t.Errorf("%s: %d %s, want %d", q, rec.Code, rec.Body.String(), want)
		}
		if want >= 400 && rec.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: a refused clip still offered a download", q)
		}
		s.noPaths("clip "+q, rec)
	}
}

func TestClipFileNamesAreSafe(t *testing.T) {
	safe := regexp.MustCompile(`^attachment; filename="[a-z0-9]+-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{6}\.(mp4|zip)"$`)
	s := newRecSite(t, true)
	for _, q := range []string{
		"camera=cam1&from=2026-11-30T10:00:10Z&to=2026-11-30T10:00:50Z",
		"camera=cam1&from=2026-11-30T10:00:30Z&to=2026-11-30T10:02:30Z",
		"camera=cam1&from=2026-11-30T15:30:10%2B05:30&to=2026-11-30T10:00:50Z",
	} {
		rec := s.get("/api/recordings/clip?"+q, nil)
		if cd := rec.Header().Get("Content-Disposition"); !safe.MatchString(cd) {
			t.Errorf("%s: Content-Disposition %q is not a plain safe name", q, cd)
		}
	}
	rec := s.get("/api/recordings/clip?camera=cam1&from=2026-11-30T10:00:30Z&to=2026-11-30T10:02:30Z", nil)
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.ContainsAny(f.Name, `/\`) || strings.Contains(f.Name, "..") || filepath.IsAbs(f.Name) {
			t.Errorf("zip entry %q could land outside the folder it is unpacked in", f.Name)
		}
	}
}

func TestCloudDetailIsOnlyForAdmins(t *testing.T) {
	s := buildRecSite(t, true, func(p *server.Parts) {
		p.Cloud = func() (string, string) { return "error", "could not reach the storage service" }
	})
	s.setRole("viewer", "viewer")
	st := decode(t, s.as("viewer", "/api/recordings/status", nil))
	if st["cloud"] != "error" {
		t.Errorf("viewer status = %v", st)
	}
	for _, key := range []string{"cloudDetail", "detail", "usedBytes", "oldest", "diskFreeBytes", "diskTotalBytes", "maxCapGB", "capBytes"} {
		if _, ok := st[key]; ok {
			t.Errorf("a viewer was given %s: %v", key, st)
		}
	}
	for _, key := range []string{"enabled", "mode", "cloud", "diskLow", "recordingNow", "hasRecordings", "cameras"} {
		if _, ok := st[key]; !ok {
			t.Errorf("a viewer lacks %s: %v", key, st)
		}
	}
	for _, c := range st["cameras"].([]any) {
		cam := c.(map[string]any)
		if _, ok := cam["problemDetail"]; ok {
			t.Errorf("a viewer was given a camera's problem detail: %v", cam)
		}
		for _, key := range []string{"id", "recordingProblem"} {
			if _, ok := cam[key]; !ok {
				t.Errorf("a viewer's camera lacks %s: %v", key, cam)
			}
		}
	}
	admin := decode(t, s.get("/api/recordings/status", nil))
	if admin["cloudDetail"] != "could not reach the storage service" || admin["usedBytes"] == nil {
		t.Errorf("admin status = %v", admin)
	}
	for _, key := range []string{"diskFreeBytes", "diskTotalBytes", "maxCapGB"} {
		if _, ok := admin[key]; !ok {
			t.Errorf("an admin lacks %s: %v", key, admin)
		}
	}
	cams := admin["cameras"].([]any)
	first := cams[0].(map[string]any)
	if len(cams) != 2 || first["id"] != "cam1" || first["shareBytes"].(float64) != 1<<29 || first["oldest"] != "2026-11-30T10:00:00Z" ||
		cams[1].(map[string]any)["oldest"] != nil || cams[1].(map[string]any)["holdsSeconds"] != nil {
		t.Errorf("admin cameras = %v", cams)
	}
}

func TestCloudUploadFiguresAreOnlyForAdmins(t *testing.T) {
	state := "ok"
	last := time.Date(2026, 12, 2, 9, 30, 15, 500, time.FixedZone("house", 5*3600+1800))
	waiting := 12
	s := buildRecSite(t, true, func(p *server.Parts) {
		p.Cloud = func() (string, string) { return state, "" }
		p.CloudUploads = func() (time.Time, int) { return last, waiting }
	})
	s.setRole("viewer", "viewer")
	figures := func(who string) (lastUpload, waitingCount any, body string) {
		t.Helper()
		rec := s.get("/api/recordings/status", nil)
		if who != "" {
			rec = s.as(who, "/api/recordings/status", nil)
		}
		st := decode(t, rec)
		return st["cloudLastUpload"], st["cloudWaiting"], rec.Body.String()
	}

	if at, n, _ := figures(""); at != "2026-12-02T04:00:15Z" || n != float64(12) {
		t.Errorf("admin: cloudLastUpload %v, cloudWaiting %v; want the UTC time to the second and 12", at, n)
	}
	if _, _, body := figures("viewer"); strings.Contains(body, "cloudLastUpload") || strings.Contains(body, "cloudWaiting") || strings.Contains(body, "2026-12-02") {
		t.Errorf("a viewer was given the upload figures: %s", body)
	}

	last, waiting = time.Time{}, 0
	if _, n, body := figures(""); strings.Contains(body, "cloudLastUpload") || n != float64(0) {
		t.Errorf("admin with no upload yet: %s; want no cloudLastUpload and cloudWaiting 0", body)
	}
	for _, st := range []string{"waiting", "error"} {
		state = st
		if _, n, _ := figures(""); n != float64(0) {
			t.Errorf("admin while cloud is %s: cloudWaiting %v, want 0", st, n)
		}
	}

	state, last, waiting = "off", time.Date(2026, 12, 2, 4, 0, 15, 0, time.UTC), 3
	if _, _, body := figures(""); strings.Contains(body, "cloudLastUpload") || strings.Contains(body, "cloudWaiting") {
		t.Errorf("admin while cloud is off: %s; want neither figure", body)
	}
	if _, _, body := figures("viewer"); strings.Contains(body, "cloudLastUpload") || strings.Contains(body, "cloudWaiting") {
		t.Errorf("a viewer while cloud is off was given the upload figures: %s", body)
	}

	plain := buildRecSite(t, true, func(p *server.Parts) {
		p.Cloud = func() (string, string) { return "ok", "" }
	})
	st := decode(t, plain.get("/api/recordings/status", nil))
	if _, ok := st["cloudWaiting"]; ok || st["cloud"] != "ok" {
		t.Errorf("without the upload figures wired in: %v; want cloud ok and no figures", st)
	}
}

func TestViewerNeverGetsRetentionFigures(t *testing.T) {
	s := newRecSite(t, true)
	s.setRole("viewer", "viewer")
	rec := s.as("viewer", "/api/recordings/status", nil)
	st := decode(t, rec)
	want := map[string]bool{"enabled": true, "mode": true, "recordingNow": true, "hasRecordings": true, "cloud": true, "diskLow": true, "cameras": true}
	for key := range st {
		if !want[key] {
			t.Errorf("a viewer was given %q: %v", key, st)
		}
	}
	if st["hasRecordings"] != true || st["mode"] != "off" {
		t.Errorf("a viewer's status = %v, want what is switched on and whether anything is stored", st)
	}
	cams := st["cameras"].([]any)
	if len(cams) != 2 {
		t.Fatalf("a viewer's cameras = %v, want one entry per camera", cams)
	}
	for _, c := range cams {
		cam := c.(map[string]any)
		if len(cam) != 2 || cam["id"] == nil || cam["recordingProblem"] == nil {
			t.Errorf("a viewer's camera = %v, want only id and recordingProblem", cam)
		}
	}
	for _, figure := range []string{"capBytes", "shareBytes", "usedBytes", "oldest", "holdsSeconds", "2026-11-30T10:00:00Z"} {
		if strings.Contains(rec.Body.String(), figure) {
			t.Errorf("a viewer's answer mentions %s: %s", figure, rec.Body.String())
		}
	}
	s.setRole("admin-device", "admin")
	admin := decode(t, s.as("admin-device", "/api/recordings/status", nil))
	first := admin["cameras"].([]any)[0].(map[string]any)
	if admin["capBytes"].(float64) != 1<<30 || first["shareBytes"] == nil || first["usedBytes"] == nil || first["oldest"] != "2026-11-30T10:00:00Z" {
		t.Errorf("an admin's status = %v, want the space and retention figures", admin)
	}
}

func TestMotionDebugIsForAdmins(t *testing.T) {
	s := newRecSite(t, true)
	out := decode(t, s.get("/api/motion/debug?camera=cam1", nil))
	if out["camera"] != "cam1" || out["points"] == nil || !strings.Contains(fmt.Sprint(out["note"]), "Motion alerts are") {
		t.Errorf("debug = %v", out)
	}
	for _, key := range []string{"events24h", "maxRatio24h", "noFramesFor"} {
		if _, ok := out[key]; !ok {
			t.Errorf("the motion check has no %q: %v", key, out)
		}
	}
	if rec := s.get("/api/motion/debug?camera=cam9", nil); rec.Code != 400 {
		t.Errorf("unknown camera: %d", rec.Code)
	}
	if rec := s.get("/api/motion/debug?camera=cam1", map[string]string{"X-Test-Device": "stranger"}); rec.Code != 403 {
		t.Errorf("a pending device: %d", rec.Code)
	}
	if rec := newRecSite(t, false).get("/api/motion/debug?camera=cam1", nil); rec.Code != 404 {
		t.Errorf("without a recorder: %d", rec.Code)
	}
}

// bigSite serves one 8 MB segment over a real listener, so a download can be held open part-way.
func bigSite(t *testing.T) (*httptest.Server, *access.Store) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "recordings")
	p := filepath.Join(root, "cam1", "2026-11-30", "20261130T100000Z-60.mp4")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, bytes.Repeat([]byte("v"), 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Cameras: []config.Camera{{ID: "cam1", Name: "Patio", IP: "192.0.2.1"}},
		Username: "u", Password: "p", RTSPPort: 554, ONVIFPort: 80, RTSPPathHD: "/hd", RTSPPathSD: "/sd", Location: time.UTC}
	guard, _ := netguard.New("", "")
	devices, _ := access.Open(filepath.Join(dir, "devices.json"))
	set := settings.Defaults([]string{"cam1"}, "log")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cfg.Cameras, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close() })
	srv := server.New(cfg, &engine.Engine{}, guard, devices, func(string, ...any) {})
	srv.Use(server.Parts{Recorder: rec})
	page := srv.Handler(server.Site{Scheme: "http", Hosts: []string{"recordings.test"}, Identify: func(r *http.Request) (server.Caller, error) {
		return server.Caller{DeviceID: r.Header.Get("X-Test-Device"), DeviceName: "d"}, nil
	}})
	hs := httptest.NewServer(page)
	t.Cleanup(hs.Close)
	for id, role := range map[string]access.Role{"phone": access.Viewer, "tv": access.Viewer, "boss": access.Admin} {
		if _, _, err := devices.Seen(id, id, ""); err != nil {
			t.Fatal(err)
		}
		_ = devices.SetRole(id, role)
	}
	return hs, devices
}

func openDownload(t *testing.T, hs *httptest.Server, device, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", hs.URL+path, nil)
	req.Host = "recordings.test"
	req.Header.Set("X-Test-Device", device)
	resp, err := hs.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestDownloadsEndWhenTheDeviceLosesAccessAndAreLimited(t *testing.T) {
	hs, _ := bigSite(t)
	const video = "/api/recordings/segments/cam1-20261130T100000Z/video"
	var open []*http.Response
	for i := 0; i < 3; i++ {
		resp := openDownload(t, hs, "phone", video)
		if resp.StatusCode != 200 {
			t.Fatalf("download %d: %d", i, resp.StatusCode)
		}
		if _, err := io.ReadFull(resp.Body, make([]byte, 1024)); err != nil {
			t.Fatal(err)
		}
		open = append(open, resp)
	}
	extra := openDownload(t, hs, "phone", video)
	body, _ := io.ReadAll(extra.Body)
	extra.Body.Close()
	if extra.StatusCode != 429 || !strings.Contains(string(body), "already downloading") {
		t.Errorf("a fourth download: %d %s", extra.StatusCode, body)
	}
	other := openDownload(t, hs, "tv", video)
	if other.StatusCode != 200 {
		t.Errorf("another device's download was refused: %d", other.StatusCode)
	}
	if _, err := io.ReadFull(other.Body, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest("POST", hs.URL+"/api/devices/phone/role", strings.NewReader(`{"role":"blocked"}`))
	req.Host = "recordings.test"
	req.Header.Set("X-Test-Device", "boss")
	req.Header.Set("Origin", "http://recordings.test")
	req.Header.Set("Content-Type", "application/json")
	resp, err := hs.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("blocking the phone: %v %v", err, resp)
	}
	resp.Body.Close()
	for i, resp := range open {
		n, err := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err == nil && n >= 8<<20-1024 {
			t.Errorf("download %d ran to the end after its device was blocked", i)
		}
	}
	n, err := io.Copy(io.Discard, other.Body)
	other.Body.Close()
	if err != nil || n < 8<<20-1024 {
		t.Errorf("another device's download was cut when the phone was blocked: %d bytes, %v", n, err)
	}
	if again := openDownload(t, hs, "phone", video); again.StatusCode != 403 {
		t.Errorf("the blocked device can start a download: %d", again.StatusCode)
	}

}

func TestClipForRolesAndWrongMethods(t *testing.T) {
	s := newRecSite(t, true)
	s.setRole("viewer", "viewer")
	s.setRole("blocked", "blocked")
	const clip = "/api/recordings/clip?camera=cam1&from=2026-11-30T10:00:10Z&to=2026-11-30T10:00:50Z"
	if rec := s.as("viewer", clip, nil); rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "cam1-2026-11-30-100000.mp4") {
		t.Errorf("a viewer's clip: %d %v (the name must use the segment's own start)", rec.Code, rec.Header())
	}
	if rec := s.as("blocked", clip, nil); rec.Code != 403 {
		t.Errorf("a blocked device's clip: %d", rec.Code)
	}
	req := httptest.NewRequest("DELETE", "/api/recordings/status", nil)
	req.Host = remoteHost
	req.Header.Set("Origin", "https://"+remoteHost)
	rec := httptest.NewRecorder()
	s.page.ServeHTTP(rec, req)
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET, HEAD" || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Errorf("DELETE on a recordings path: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
}

func TestMotionNoteFollowsTheCamera(t *testing.T) {
	dir := t.TempDir()
	choices, err := settings.Open(filepath.Join(dir, "settings.json"), []string{"cam1", "cam2"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := choices.Apply([]byte(`{"cameras":{"cam1":{"motionAlerts":true}}}`)); err != nil {
		t.Fatal(err)
	}
	s := buildRecSite(t, true, func(p *server.Parts) { p.Settings = choices })
	for cam, want := range map[string]string{"cam1": "Motion alerts are on for this camera.", "cam2": "Motion alerts are off for this camera"} {
		note := fmt.Sprint(decode(t, s.get("/api/motion/debug?camera="+cam, nil))["note"])
		if !strings.HasPrefix(note, want) || strings.Contains(note, "/api") || strings.Contains(note, "GET ") {
			t.Errorf("%s: note %q, want it to start %q and name no address", cam, note, want)
		}
	}
}
