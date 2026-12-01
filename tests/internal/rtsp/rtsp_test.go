package rtsp_test

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/rtsp"
)

const (
	user = "viewer"
	pass = "s3cret-Pa55word"
)

const sdpH265 = "v=0\r\no=- 0 0 IN IP4 0.0.0.0\r\ns=live\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H265/90000\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"

// fakeCamera answers RTSP requests on a local socket. answer gets each request's first line and headers and
// returns the whole response.
type fakeCamera struct {
	addr string

	mu       sync.Mutex
	requests []string
}

func newCamera(t *testing.T, answer func(n int, first string, headers map[string]string) string) *fakeCamera {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	c := &fakeCamera{addr: ln.Addr().String()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				rd := bufio.NewReader(conn)
				first, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				headers := map[string]string{}
				raw := first
				for {
					line, err := rd.ReadString('\n')
					if err != nil {
						return
					}
					raw += line
					if strings.TrimSpace(line) == "" {
						break
					}
					k, v, _ := strings.Cut(strings.TrimSpace(line), ":")
					headers[strings.ToLower(k)] = strings.TrimSpace(v)
				}
				c.mu.Lock()
				c.requests = append(c.requests, raw)
				n := len(c.requests)
				c.mu.Unlock()
				_, _ = conn.Write([]byte(answer(n, strings.TrimSpace(first), headers)))
			}()
		}
	}()
	return c
}

func (c *fakeCamera) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.requests...)
}

func (c *fakeCamera) url(path string) string { return "rtsp://" + c.addr + path }

func ok(sdp string) string {
	return fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", len(sdp), sdp)
}

func status(code int, extra string) string {
	return fmt.Sprintf("RTSP/1.0 %d Whatever\r\nCSeq: 1\r\n%s\r\n", code, extra)
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func field(header, name string) string {
	_, rest, found := strings.Cut(header, name+`="`)
	if !found {
		return ""
	}
	value, _, _ := strings.Cut(rest, `"`)
	return value
}

// digestCamera asks for a Digest sign-in and checks the answer the way a camera does.
func digestCamera(t *testing.T, password, challenge, sdp string) *fakeCamera {
	t.Helper()
	return newCamera(t, func(_ int, first string, headers map[string]string) string {
		auth := headers["authorization"]
		if auth == "" {
			return status(401, "WWW-Authenticate: "+challenge+"\r\n")
		}
		uri := strings.Fields(first)[1]
		ha1 := md5hex(user + ":" + field(auth, "realm") + ":" + password)
		ha2 := md5hex("DESCRIBE:" + uri)
		want := md5hex(ha1 + ":" + field(auth, "nonce") + ":" + ha2)
		if strings.Contains(auth, "qop=auth") {
			want = md5hex(ha1 + ":" + field(auth, "nonce") + ":00000001:" + field(auth, "cnonce") + ":auth:" + ha2)
		}
		if field(auth, "username") != user || field(auth, "uri") != uri || field(auth, "response") != want {
			return status(401, "WWW-Authenticate: "+challenge+"\r\n")
		}
		return ok(sdp)
	})
}

func noPassword(t *testing.T, cam *fakeCamera) {
	t.Helper()
	basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	for _, req := range cam.seen() {
		if strings.Contains(req, pass) || strings.Contains(req, basic) || strings.Contains(strings.ToLower(req), "authorization: basic") {
			t.Errorf("the password went to the camera in a readable form:\n%s", req)
		}
		if strings.Contains(strings.SplitN(req, "\r\n", 2)[0], "@") {
			t.Errorf("the request line carries a sign-in: %q", req)
		}
	}
}

func TestDescribeSignsInWithDigestAndReadsTheFormat(t *testing.T) {
	for name, challenge := range map[string]string{
		"plain":           `Digest realm="IP Camera", nonce="abc123"`,
		"named algorithm": `Digest realm="IP Camera", nonce="abc123", algorithm=MD5`,
		"with qop":        `Digest realm="IP Camera", nonce="abc123", qop="auth", opaque="xyz"`,
		"unquoted qop":    `Digest realm="cam", qop=auth, nonce="n-1"`,
	} {
		cam := digestCamera(t, pass, challenge, sdpH265)
		got, err := rtsp.Client{}.Describe(context.Background(), cam.url("/live/channel0"), user, pass)
		if err != nil || got.Video != rtsp.H265 {
			t.Errorf("%s: got %+v, %v; want H265", name, got, err)
		}
		reqs := cam.seen()
		if len(reqs) != 2 || !strings.HasPrefix(reqs[0], "DESCRIBE "+cam.url("/live/channel0")+" RTSP/1.0\r\n") {
			t.Errorf("%s: requests %q, want one without and one with the sign-in for the stream asked for", name, reqs)
		}
		if strings.Contains(strings.ToLower(reqs[0]), "authorization") {
			t.Errorf("%s: the sign-in was sent before the camera asked for it", name)
		}
		noPassword(t, cam)
	}
}

func TestDescribeWithoutASignIn(t *testing.T) {
	cam := newCamera(t, func(int, string, map[string]string) string {
		return ok("v=0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n")
	})
	got, err := rtsp.Client{}.Describe(context.Background(), cam.url("/sd"), user, pass)
	if err != nil || got.Video != rtsp.H264 {
		t.Fatalf("got %+v, %v; want H264", got, err)
	}
	if n := len(cam.seen()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
	noPassword(t, cam)
}

func TestVideoFormats(t *testing.T) {
	for sdp, want := range map[string]string{
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n":                                                rtsp.H264,
		"m=video 0 RTP/AVP 98\r\na=rtpmap:98 h265/90000\r\n":                                                rtsp.H265,
		"m=video 0 RTP/AVP 98\na=rtpmap:98 HEVC/90000\n":                                                    rtsp.H265,
		"m=audio 0 RTP/AVP 97\r\na=rtpmap:97 H264/90000\r\n":                                                "",
		"m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n": rtsp.H264,
		"m=video 0 RTP/AVP 26\r\na=rtpmap:26 JPEG/90000\r\n":                                                "",
		"m=video 0 RTP/AVP 96\r\n":                                                                          "",
		"":                                                                                                  "",
	} {
		cam := newCamera(t, func(int, string, map[string]string) string { return ok(sdp) })
		got, err := rtsp.Client{}.Describe(context.Background(), cam.url("/x"), user, pass)
		if err != nil || got.Video != want {
			t.Errorf("%q: got %q, %v; want %q", sdp, got.Video, err, want)
		}
	}
}

func TestThePasswordIsNeverSentInTheClear(t *testing.T) {
	for name, challenge := range map[string]string{
		"basic only":         `WWW-Authenticate: Basic realm="cam"` + "\r\n",
		"no challenge":       "",
		"unknown scheme":     `WWW-Authenticate: Bearer realm="cam"` + "\r\n",
		"digest sha-256":     `WWW-Authenticate: Digest realm="cam", nonce="n", algorithm=SHA-256` + "\r\n",
		"digest md5-sess":    `WWW-Authenticate: Digest realm="cam", nonce="n", algorithm=MD5-sess` + "\r\n",
		"digest auth-int":    `WWW-Authenticate: Digest realm="cam", nonce="n", qop="auth-int"` + "\r\n",
		"digest no nonce":    `WWW-Authenticate: Digest realm="cam"` + "\r\n",
		"digest broken":      `WWW-Authenticate: Digest realm="cam, nonce=` + "\r\n",
		"header injection":   `WWW-Authenticate: Digest realm="cam", nonce="a\"b"` + "\r\n",
		"basic named digest": `WWW-Authenticate: BasicDigest realm="cam", nonce="n"` + "\r\n",
	} {
		cam := newCamera(t, func(int, string, map[string]string) string { return status(401, challenge) })
		_, err := rtsp.Client{}.Describe(context.Background(), cam.url("/hd"), user, pass)
		if !errors.Is(err, rtsp.ErrUnsafe) {
			t.Errorf("%s: got %v, want the refusal to send the password", name, err)
		}
		if n := len(cam.seen()); n != 1 {
			t.Errorf("%s: %d requests, want only the first one", name, n)
		}
		noPassword(t, cam)
		if err != nil && strings.Contains(err.Error(), pass) {
			t.Errorf("%s: the error holds the password", name)
		}
	}

	both := digestCamera(t, pass, `Basic realm="cam"`+"\r\nWWW-Authenticate: Digest realm=\"cam\", nonce=\"n1\"", sdpH265)
	if got, err := (rtsp.Client{}).Describe(context.Background(), both.url("/hd"), user, pass); err != nil || got.Video != rtsp.H265 {
		t.Errorf("a camera offering both: got %+v, %v; want Digest chosen", got, err)
	}
	noPassword(t, both)
}

func TestRefusalsAndMissingStreams(t *testing.T) {
	wrong := digestCamera(t, "another-password", `Digest realm="cam", nonce="n1"`, sdpH265)
	_, err := rtsp.Client{}.Describe(context.Background(), wrong.url("/hd"), user, pass)
	if !errors.Is(err, rtsp.ErrSignIn) {
		t.Errorf("a wrong password: got %v, want the sign-in refusal", err)
	}
	if err != nil && strings.Contains(err.Error(), pass) {
		t.Error("the error holds the password")
	}
	noPassword(t, wrong)

	for code, want := range map[int]error{403: rtsp.ErrSignIn, 404: rtsp.ErrNoStream} {
		cam := newCamera(t, func(int, string, map[string]string) string { return status(code, "") })
		if _, err := (rtsp.Client{}).Describe(context.Background(), cam.url("/hd"), user, pass); !errors.Is(err, want) {
			t.Errorf("status %d: got %v, want %v", code, err, want)
		}
	}
	for _, code := range []int{301, 302, 400, 454, 500, 503} {
		cam := newCamera(t, func(int, string, map[string]string) string {
			return status(code, "Location: rtsp://203.0.113.9/elsewhere\r\n")
		})
		_, err := rtsp.Client{}.Describe(context.Background(), cam.url("/hd"), user, pass)
		if err == nil || errors.Is(err, rtsp.ErrSignIn) || errors.Is(err, rtsp.ErrNoStream) || errors.Is(err, rtsp.ErrUnsafe) {
			t.Errorf("status %d: got %v, want a plain failure", code, err)
		}
		if n := len(cam.seen()); n != 1 {
			t.Errorf("status %d: %d requests; a camera pointing elsewhere must not be followed", code, n)
		}
	}

	missing := newCamera(t, func(n int, _ string, headers map[string]string) string {
		if headers["authorization"] == "" {
			return status(401, `WWW-Authenticate: Digest realm="cam", nonce="n1"`+"\r\n")
		}
		return status(404, "")
	})
	if _, err := (rtsp.Client{}).Describe(context.Background(), missing.url("/nothing"), user, pass); !errors.Is(err, rtsp.ErrNoStream) {
		t.Errorf("a stream that is not there, after signing in: got %v", err)
	}
}

func TestThingsThatAreNotCameras(t *testing.T) {
	for name, reply := range map[string]string{
		"a web server":    "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
		"nonsense":        "hello there\r\n\r\n",
		"nothing":         "",
		"half an answer":  "RTSP/1.0 200 OK\r\nContent-Length: 500\r\n\r\nv=0\r\n",
		"a bad status":    "RTSP/1.0 abc OK\r\n\r\n",
		"only a few bits": "RTSP/1.0",
	} {
		cam := newCamera(t, func(int, string, map[string]string) string { return reply })
		if got, err := (rtsp.Client{}).Describe(context.Background(), cam.url("/hd"), user, pass); err == nil {
			t.Errorf("%s: accepted as a camera: %+v", name, got)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close()
	if _, err := (rtsp.Client{}).Describe(context.Background(), "rtsp://"+closed+"/hd", user, pass); err == nil {
		t.Error("a closed port was accepted as a camera")
	}
}

func TestOnlyPlainStreamAddressesAreAsked(t *testing.T) {
	asked := false
	client := rtsp.Client{Dial: func(context.Context, string, string) (net.Conn, error) {
		asked = true
		return nil, errors.New("no network in this test")
	}}
	for _, address := range []string{
		"", "192.0.2.20", "http://192.0.2.20/live", "rtsp://", "rtsp:///live",
		"rtsp://" + user + ":" + pass + "@192.0.2.20/live", "rtsp://" + user + "@192.0.2.20/live", "%zz",
	} {
		if _, err := client.Describe(context.Background(), address, user, pass); err == nil {
			t.Errorf("%q was accepted as a stream address", address)
		} else if strings.Contains(err.Error(), pass) {
			t.Errorf("%q: the error holds the password", address)
		}
	}
	if asked {
		t.Error("a connection was made for an address that is not a plain stream address")
	}

	var dialled string
	client.Dial = func(_ context.Context, _, address string) (net.Conn, error) {
		dialled = address
		return nil, errors.New("no network in this test")
	}
	_, _ = client.Describe(context.Background(), "rtsp://192.0.2.20/live", user, pass)
	if dialled != "192.0.2.20:554" {
		t.Errorf("without a port the camera was asked at %q, want the usual port 554", dialled)
	}
}

func TestASilentCameraDoesNotHoldTheTestUp(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
		}
	}()
	start := time.Now()
	_, err = rtsp.Client{Wait: 300 * time.Millisecond}.Describe(context.Background(), "rtsp://"+ln.Addr().String()+"/hd", user, pass)
	if err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("a camera that never answers: %v after %s", err, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (rtsp.Client{}).Describe(ctx, "rtsp://"+ln.Addr().String()+"/hd", user, pass); err == nil {
		t.Error("a request that was already called off was answered")
	}
}

func TestAnOversizedAnswerIsNotRead(t *testing.T) {
	cam := newCamera(t, func(int, string, map[string]string) string {
		return "RTSP/1.0 200 OK\r\nContent-Length: 99999999\r\n\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"
	})
	got, err := rtsp.Client{}.Describe(context.Background(), cam.url("/hd"), user, pass)
	if err != nil || got.Video != "" {
		t.Errorf("got %+v, %v; want the stream accepted with its format unknown", got, err)
	}
}
