// Package engine runs go2rtc as a private child process that is reachable only through a local socket.
package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Stream is a named camera source for the video engine.
type Stream struct {
	Name string
	URL  string
}

// Options configures the video engine. Dir is where its private folder is created; empty means the system temp folder.
// ReadyWait is how long Start waits for the engine to answer (DefaultReadyWait when zero). PIDFile, when set, is
// where the running engine's process ID and config path are recorded, so StopOrphan can find it after a crash.
type Options struct {
	Bin       string
	Dir       string
	Streams   []Stream
	Secrets   []string
	Logf      func(format string, args ...any)
	ReadyWait time.Duration
	PIDFile   string
}

// DefaultReadyWait is how long Start waits for the engine's socket to answer.
const DefaultReadyWait = 10 * time.Second

const configName = "engine.yaml"

// Engine is a running go2rtc process.
type Engine struct {
	dir       string
	secrets   []string
	logf      func(format string, args ...any)
	cancel    context.CancelFunc
	done      chan struct{}
	pidFile   string
	pid       int
	transport *http.Transport
	client    *http.Client
}

// Start launches go2rtc with every network listener switched off and waits until its local socket answers.
// Camera addresses reach go2rtc through its environment, so the config file on disk holds no credentials.
func Start(parent context.Context, opt Options) (*Engine, error) {
	dir, err := os.MkdirTemp(opt.Dir, "argus-")
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, "rtc.sock")

	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	streams := map[string]string{}
	for i, s := range opt.Streams {
		key := fmt.Sprintf("ARGUS_STREAM_%d", i)
		streams[s.Name] = "${" + key + "}"
		env = append(env, key+"="+s.URL)
	}
	conf, err := json.Marshal(map[string]any{
		"api":     map[string]any{"listen": "", "unix_listen": sock},
		"rtsp":    map[string]any{"listen": ""},
		"webrtc":  map[string]any{"listen": ""},
		"srtp":    map[string]any{"listen": ""},
		"rtmp":    map[string]any{"listen": ""},
		"log":     map[string]any{"format": "text", "time": "", "streams": "debug"},
		"streams": streams,
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	confPath := filepath.Join(dir, configName)
	if err := os.WriteFile(confPath, conf, 0o400); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}

	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, opt.Bin, "-c", confPath)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.SysProcAttr = childAttrs()
	cmd.WaitDelay = 3 * time.Second

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}
	e := &Engine{
		dir:       dir,
		secrets:   opt.Secrets,
		logf:      opt.Logf,
		cancel:    cancel,
		done:      make(chan struct{}),
		transport: transport,
		client:    &http.Client{Transport: transport, Timeout: 10 * time.Second},
		pidFile:   opt.PIDFile,
	}

	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		_ = cmd.Wait()
		_ = pw.Close()
		close(e.done)
	}()
	if err := <-started; err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("video engine: %w", err)
	}
	e.pid = cmd.Process.Pid
	if e.pidFile != "" {
		if err := writeRecord(e.pidFile, record{PID: e.pid, Config: confPath}); err != nil {
			e.logf("video engine: could not note its process number, so a crash may leave it running: %v", err)
		}
	}
	go e.pipeLogs(pr)

	wait := opt.ReadyWait
	if wait <= 0 {
		wait = DefaultReadyWait
	}
	if err := e.waitReady(ctx, wait); err != nil {
		e.Stop()
		return nil, err
	}
	return e, nil
}

// Done is closed when the go2rtc process has exited.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Stop ends the go2rtc process and removes its private folder.
func (e *Engine) Stop() {
	e.cancel()
	<-e.done
	_ = os.RemoveAll(e.dir)
	if e.pidFile != "" {
		if r, err := readRecord(e.pidFile); err == nil && r.PID == e.pid {
			_ = os.Remove(e.pidFile)
		}
	}
}

// Get asks go2rtc for path with query over its private socket, with no time limit of its own; ctx ends it.
// A status other than 200 is an error. The caller must close the body.
func (e *Engine) Get(ctx context.Context, path string, query url.Values) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://go2rtc"+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("asking the video engine for %s: %w", path, err)
	}
	resp, err := (&http.Client{Transport: e.transport}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking the video engine for %s: %s", path, e.scrub(err.Error()))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("asking the video engine for %s: HTTP %d", path, resp.StatusCode)
	}
	return resp.Body, nil
}

// Proxy forwards a request to go2rtc. Callers must restrict which paths reach it.
func (e *Engine) Proxy() http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme = "http"
			r.Out.URL.Host = "go2rtc"
			r.Out.Host = "go2rtc"
			r.Out.Header.Del("Origin")
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Authorization")
		},
		Transport: e.transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				e.logf("video engine: proxy %s: %s", r.URL.Path, e.scrub(err.Error()))
			}
			w.WriteHeader(http.StatusBadGateway)
		},
	}
}

func (e *Engine) waitReady(ctx context.Context, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		select {
		case <-e.done:
			return errors.New("video engine exited during start-up")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://go2rtc/api", nil)
		if err != nil {
			return err
		}
		if resp, err := e.client.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("video engine did not answer on its local socket")
}

func (e *Engine) pipeLogs(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		e.logf("go2rtc: %s", e.scrub(CleanLogLine(sc.Text())))
	}
	if sc.Err() != nil {
		e.logf("argus: a video engine log line was too long to read; its log is ignored from now on")
		_, _ = io.Copy(io.Discard, r)
	}
}

// sourceSpot matches the video engine's note of where in its own code a log line was written, such as
// "../../go/pkg/mod/github.com/x/go2rtc@v1/internal/streams/producer.go:170 > ".
var sourceSpot = regexp.MustCompile(`\S*\.go:\d+ >\s*`)

// CleanLogLine removes the video engine's source-code locations from one of its log lines, which mean nothing to
// the owner.
func CleanLogLine(s string) string {
	return sourceSpot.ReplaceAllString(s, "")
}

func (e *Engine) scrub(s string) string {
	for _, secret := range e.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "***")
		}
	}
	return s
}
