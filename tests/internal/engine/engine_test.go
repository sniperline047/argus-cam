package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"argus/internal/engine"
)

const secret = "s3cret-Pa55word"

var testStreams = []engine.Stream{
	{Name: "cam1_sd", URL: "rtsp://admin:" + secret + "@127.0.0.1:1/sd"},
	{Name: "cam1_hd", URL: "rtsp://admin:" + secret + "@127.0.0.1:1/hd"},
}

func privateFolder(t *testing.T, parent string) string {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "argus-") {
		t.Fatalf("want exactly one argus- folder in %s, found %v", parent, entries)
	}
	return filepath.Join(parent, entries[0].Name())
}

func checkEmpty(t *testing.T, parent, what string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%s: the private folder was left behind: %v", what, entries)
	}
}

func TestStartWritesNoCredentialsAndStopCleansUp(t *testing.T) {
	parent := shortDir(t)
	var l logs
	eng, err := engine.Start(t.Context(), engine.Options{
		Bin: fakeEngine(t), Dir: parent, Streams: testStreams, Secrets: []string{secret}, Logf: l.logf,
	})
	if err != nil {
		t.Fatal(err)
	}

	dir := privateFolder(t, parent)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("private folder mode = %o, want 700", mode)
	}
	conf, err := os.ReadFile(filepath.Join(dir, "engine.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), `"streams":"debug"`) {
		t.Errorf("the engine config does not log camera connections (streams at debug): %s", conf)
	}
	if strings.Contains(string(conf), secret) || strings.Contains(string(conf), "rtsp://") {
		t.Errorf("the config file on disk holds a camera address or password:\n%s", conf)
	}
	for _, want := range []string{`"cam1_sd":"${ARGUS_STREAM_0}"`, `"cam1_hd":"${ARGUS_STREAM_1}"`} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("config file is missing the placeholder %s:\n%s", want, conf)
		}
	}
	var parsed struct {
		API struct {
			Listen     string `json:"listen"`
			UnixListen string `json:"unix_listen"`
		} `json:"api"`
		RTSP   struct{ Listen string } `json:"rtsp"`
		WebRTC struct{ Listen string } `json:"webrtc"`
		SRTP   struct{ Listen string } `json:"srtp"`
		RTMP   struct{ Listen string } `json:"rtmp"`
	}
	if err := json.Unmarshal(conf, &parsed); err != nil {
		t.Fatalf("config file is not readable: %v", err)
	}
	if parsed.API.Listen != "" || parsed.RTSP.Listen != "" || parsed.WebRTC.Listen != "" || parsed.SRTP.Listen != "" || parsed.RTMP.Listen != "" {
		t.Errorf("a network listener is switched on in the config: %+v", parsed)
	}
	if !strings.HasPrefix(parsed.API.UnixListen, dir+string(os.PathSeparator)) {
		t.Errorf("local socket %q is outside the private folder %s", parsed.API.UnixListen, dir)
	}

	l.waitFor(t, "ARGUS_STREAM_1=")
	if strings.Contains(l.all(), secret) {
		t.Errorf("the camera password reached the log:\n%s", l.all())
	}
	if !strings.Contains(l.all(), "go2rtc: fake engine: opening ARGUS_STREAM_0=rtsp://admin:***@127.0.0.1:1/sd") {
		t.Errorf("log does not show the scrubbed stream address:\n%s", l.all())
	}

	eng.Stop()
	if !closed(eng.Done(), time.Second) {
		t.Error("Done was not closed after Stop")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("private folder still exists after Stop (stat: %v)", err)
	}
	checkEmpty(t, parent, "after Stop")
}

func TestProxyStripsBrowserCredentials(t *testing.T) {
	eng := startFake(t, engine.Options{})
	req := httptest.NewRequest("GET", "http://argus.example/api/echo?src=cam1_sd", nil)
	req.Header.Set("Origin", "https://argus.example")
	req.Header.Set("Cookie", "session=abc")
	req.Header.Set("Authorization", "Basic abc")
	req.Header.Set("Accept", "text/plain")
	rec := httptest.NewRecorder()
	eng.Proxy().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxied request: got HTTP %d (%s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Path    string              `json:"path"`
		Query   string              `json:"query"`
		Headers map[string][]string `json:"headers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/api/echo" || got.Query != "src=cam1_sd" {
		t.Errorf("engine saw path %q query %q", got.Path, got.Query)
	}
	for _, h := range []string{"Origin", "Cookie", "Authorization"} {
		if v, ok := got.Headers[h]; ok {
			t.Errorf("header %s reached the engine: %v", h, v)
		}
	}
	if got.Headers["Accept"] == nil {
		t.Error("an ordinary header did not reach the engine")
	}
}

func TestProxyToAStoppedEngine(t *testing.T) {
	var l logs
	eng := startFake(t, engine.Options{Logf: l.logf, Secrets: []string{secret}})
	eng.Stop()
	rec := httptest.NewRecorder()
	eng.Proxy().ServeHTTP(rec, httptest.NewRequest("GET", "http://argus.example/api/echo", nil))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("proxy to a stopped engine: got HTTP %d, want 502", rec.Code)
	}
	l.waitFor(t, "video engine: proxy /api/echo")
}

func TestEngineThatExitsAtOnce(t *testing.T) {
	parent := shortDir(t)
	var l logs
	bin := script(t, "echo \"could not open $ARGUS_STREAM_0\"\nexit 1\n")
	start := time.Now()
	eng, err := engine.Start(t.Context(), engine.Options{
		Bin: bin, Dir: parent, Streams: testStreams, Secrets: []string{secret}, Logf: l.logf,
	})
	if err == nil {
		eng.Stop()
		t.Fatal("an engine that exits at once was reported as started")
	}
	if !strings.Contains(err.Error(), "exited during start-up") {
		t.Errorf("error = %q, want it to say the engine exited during start-up", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("noticing the engine had exited took %s", took)
	}
	checkEmpty(t, parent, "after a failed start")
	l.waitFor(t, "could not open rtsp://admin:***@127.0.0.1:1/sd")
	if strings.Contains(l.all(), secret) {
		t.Errorf("the camera password reached the log:\n%s", l.all())
	}
}

func TestEngineProgramMissing(t *testing.T) {
	parent := shortDir(t)
	_, err := engine.Start(t.Context(), engine.Options{
		Bin: filepath.Join(t.TempDir(), "no-such-program"), Dir: parent, Logf: (&logs{}).logf,
	})
	if err == nil {
		t.Fatal("a missing engine program was reported as started")
	}
	checkEmpty(t, parent, "after a missing program")
}

func TestStartGivesUpWhenCancelled(t *testing.T) {
	parent := shortDir(t)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	eng, err := engine.Start(ctx, engine.Options{
		Bin: script(t, "exec sleep 30\n"), Dir: parent, Logf: (&logs{}).logf,
	})
	if err == nil {
		eng.Stop()
		t.Fatal("start succeeded although the engine never answered")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("giving up after cancelling took %s", took)
	}
	checkEmpty(t, parent, "after a cancelled start")
}

func TestStartTimesOutWhenTheSocketNeverAnswers(t *testing.T) {
	parent := shortDir(t)
	start := time.Now()
	eng, err := engine.Start(t.Context(), engine.Options{
		Bin: script(t, "exec sleep 60\n"), Dir: parent, Logf: (&logs{}).logf, ReadyWait: 500 * time.Millisecond,
	})
	if err == nil {
		eng.Stop()
		t.Fatal("start succeeded although the engine never answered")
	}
	if !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("error = %q, want it to say the engine did not answer", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("giving up took %s with a half-second limit", took)
	}
	checkEmpty(t, parent, "after a timed out start")
}

func TestRealEngine(t *testing.T) {
	bin, err := engine.FindBinary("")
	if err != nil {
		t.Skip("go2rtc is not installed on this machine")
	}
	parent := shortDir(t)
	var l logs
	eng, err := engine.Start(t.Context(), engine.Options{
		Bin: bin, Dir: parent, Streams: testStreams, Secrets: []string{secret}, Logf: l.logf,
	})
	if err != nil {
		t.Fatalf("starting go2rtc: %v", err)
	}
	defer eng.Stop()

	dir := privateFolder(t, parent)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("private folder mode = %o, want 700", mode)
	}
	conf, err := os.ReadFile(filepath.Join(dir, "engine.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(conf), secret) || strings.Contains(string(conf), "rtsp://") {
		t.Errorf("the config file on disk holds a camera address or password:\n%s", conf)
	}
	if !strings.Contains(string(conf), "${ARGUS_STREAM_0}") {
		t.Errorf("config file is missing the stream placeholder:\n%s", conf)
	}

	rec := httptest.NewRecorder()
	eng.Proxy().ServeHTTP(rec, httptest.NewRequest("GET", "http://argus.example/api/streams", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("stream list through the proxy: got HTTP %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	if strings.Contains(string(body), secret) {
		t.Logf("note: go2rtc's own stream list shows the password; the server never proxies this path")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	frame := httptest.NewRequestWithContext(ctx, "GET", "http://argus.example/api/frame.jpeg?src=cam1_sd", nil)
	eng.Proxy().ServeHTTP(httptest.NewRecorder(), frame)
	time.Sleep(500 * time.Millisecond)

	eng.Stop()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("private folder still exists after Stop (stat: %v)", err)
	}
	if strings.Contains(l.all(), secret) {
		t.Errorf("the camera password reached the log:\n%s", l.all())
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
		fmt.Println("fake engine: no config:", err)
		os.Exit(2)
	}
	var conf struct {
		API struct {
			UnixListen string `json:"unix_listen"`
		} `json:"api"`
		Streams map[string]string `json:"streams"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		fmt.Println("fake engine: bad config:", err)
		os.Exit(2)
	}
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ARGUS_STREAM_") {
			env = append(env, kv)
		}
	}
	sort.Strings(env)
	for _, kv := range env {
		fmt.Println("fake engine: opening", kv)
	}

	ln, err := net.Listen("unix", conf.API.UnixListen)
	if err != nil {
		fmt.Println("fake engine: listen:", err)
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "query": r.URL.RawQuery, "headers": r.Header})
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("bye"))
		go func() {
			time.Sleep(50 * time.Millisecond)
			os.Exit(0)
		}()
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

// fakeEngine writes a script that runs this test binary as a fake go2rtc serving on the configured socket.
func fakeEngine(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return script(t, fmt.Sprintf("%s=serve exec '%s' -test.run='^TestFakeEngineProcess$' -- \"$@\"\n", fakeModeEnv, self))
}

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-go2rtc")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// shortDir returns a fresh folder with a short path, because unix socket paths are limited to about 100 characters.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hce")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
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

func (l *logs) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(l.all(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("log never showed %q; it holds:\n%s", text, l.all())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startFake(t *testing.T, opt engine.Options) *engine.Engine {
	t.Helper()
	if opt.Bin == "" {
		opt.Bin = fakeEngine(t)
	}
	if opt.Dir == "" {
		opt.Dir = shortDir(t)
	}
	if opt.Logf == nil {
		opt.Logf = (&logs{}).logf
	}
	eng, err := engine.Start(t.Context(), opt)
	if err != nil {
		t.Fatalf("starting the fake video engine: %v", err)
	}
	t.Cleanup(eng.Stop)
	return eng
}

func closed(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

func TestLogLinesLoseTheEnginesSourceLocation(t *testing.T) {
	for in, want := range map[string]string{
		`17:01:02.123 WRN ../../../../go/pkg/mod/github.com/!alexx!i!t/go2rtc@v1.9.15/internal/streams/producer.go:170 > error="read tcp: i/o timeout"`: `17:01:02.123 WRN error="read tcp: i/o timeout"`,
		`INF internal/app/app.go:12 > go2rtc version 1.9.15`: `INF go2rtc version 1.9.15`,
		`INF [rtsp] listen addr=:8554`:                       `INF [rtsp] listen addr=:8554`,
		`a file named notes.go:3 without the marker stays`:   `a file named notes.go:3 without the marker stays`,
	} {
		if got := engine.CleanLogLine(in); got != want {
			t.Errorf("CleanLogLine(%q) = %q, want %q", in, got, want)
		}
	}
}
