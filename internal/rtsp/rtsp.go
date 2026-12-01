// Package rtsp asks a camera to describe one of its video streams, which is enough to learn that the stream is
// there, that the camera accepts the sign-in, and which video format it sends. It never plays a stream.
package rtsp

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Errors a caller can tell apart.
var (
	// ErrSignIn means the camera refused the user name and password.
	ErrSignIn = errors.New("rtsp: the camera refused the sign-in")
	// ErrUnsafe means the camera asked for the password in a form anyone on the network could read, or in a form
	// this app does not know; the password was not sent.
	ErrUnsafe = errors.New("rtsp: the camera asked for the password in a way that is not safe, so it was not sent")
	// ErrNoStream means the camera has no stream at that path.
	ErrNoStream = errors.New("rtsp: the camera has no video stream there")
)

// Formats of video a stream can be reported as.
const (
	H264 = "H264"
	H265 = "H265"
)

// DefaultWait bounds one Describe when Client.Wait is zero.
const DefaultWait = 6 * time.Second

const maxBody = 64 << 10

// Client describes streams. The zero value is ready to use.
type Client struct {
	// Dial replaces the network connection, for tests.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	Wait time.Duration
}

// Description is what a camera said about one stream. Video is H264, H265, or empty when the camera named a
// format this app does not know or none at all.
type Description struct {
	Video string
}

// Describe asks the camera for the stream at address, a URL such as rtsp://192.0.2.20:554/live/ch0 with no user
// name or password in it. The sign-in is sent only as an answer to a Digest challenge from the camera, never in
// the clear, and only to the host named in address: a redirect is refused.
func (c Client) Describe(ctx context.Context, address, username, password string) (Description, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "rtsp" || u.Host == "" || u.User != nil {
		return Description{}, errors.New("rtsp: not a stream address")
	}
	wait := c.Wait
	if wait <= 0 {
		wait = DefaultWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	first, err := c.ask(ctx, u, address, "")
	if err != nil {
		return Description{}, err
	}
	answer := first
	if first.status == 401 {
		auth, err := digest(first.challenges, "DESCRIBE", address, username, password)
		if err != nil {
			return Description{}, err
		}
		if answer, err = c.ask(ctx, u, address, auth); err != nil {
			return Description{}, err
		}
		if answer.status == 401 || answer.status == 403 {
			return Description{}, ErrSignIn
		}
	}
	switch {
	case answer.status == 200:
		return Description{Video: videoFormat(answer.body)}, nil
	case answer.status == 403:
		return Description{}, ErrSignIn
	case answer.status == 404:
		return Description{}, ErrNoStream
	}
	return Description{}, fmt.Errorf("rtsp: the camera answered with status %d", answer.status)
}

type response struct {
	status     int
	challenges []string
	body       string
}

// ask makes one DESCRIBE request on a connection of its own, since cameras differ in whether they keep a
// connection open after refusing a request.
func (c Client) ask(ctx context.Context, u *url.URL, address, authorization string) (response, error) {
	dial := c.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "554")
	}
	conn, err := dial(ctx, "tcp", host)
	if err != nil {
		return response{}, fmt.Errorf("rtsp: connecting to the camera: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	req := "DESCRIBE " + address + " RTSP/1.0\r\nCSeq: 1\r\nAccept: application/sdp\r\nUser-Agent: argus\r\n"
	if authorization != "" {
		req += "Authorization: " + authorization + "\r\n"
	}
	if _, err := io.WriteString(conn, req+"\r\n"); err != nil {
		return response{}, errors.New("rtsp: the camera closed the connection")
	}
	rd := textproto.NewReader(bufio.NewReaderSize(io.LimitReader(conn, maxBody+16<<10), 4096))
	line, err := rd.ReadLine()
	if err != nil {
		return response{}, errors.New("rtsp: the camera did not answer")
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "RTSP/") {
		return response{}, errors.New("rtsp: the answer did not come from a camera")
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return response{}, errors.New("rtsp: the answer did not come from a camera")
	}
	header, err := rd.ReadMIMEHeader()
	if err != nil && len(header) == 0 {
		return response{}, errors.New("rtsp: the camera's answer was cut short")
	}
	out := response{status: status, challenges: header.Values("Www-Authenticate")}
	if status != 200 {
		return out, nil
	}
	n, _ := strconv.Atoi(strings.TrimSpace(header.Get("Content-Length")))
	if n <= 0 || n > maxBody {
		return out, nil
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(rd.R, body); err != nil {
		return response{}, errors.New("rtsp: the camera's answer was cut short")
	}
	out.body = string(body)
	return out, nil
}

// digest builds the Authorization header answering the camera's Digest challenge. A camera that offers only
// Basic, which would send the password as it is, or a Digest kind other than MD5, gets ErrUnsafe.
func digest(challenges []string, method, uri, username, password string) (string, error) {
	for _, ch := range challenges {
		scheme, rest, _ := strings.Cut(strings.TrimSpace(ch), " ")
		if !strings.EqualFold(scheme, "Digest") {
			continue
		}
		p := params(rest)
		if alg := p["algorithm"]; alg != "" && !strings.EqualFold(alg, "MD5") {
			continue
		}
		realm, nonce := p["realm"], p["nonce"]
		if nonce == "" || strings.ContainsAny(username+realm+nonce+p["opaque"], "\"\\\r\n") {
			continue
		}
		ha1 := sum(username + ":" + realm + ":" + password)
		ha2 := sum(method + ":" + uri)
		out := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, username, realm, nonce, uri)
		if qop := p["qop"]; qop != "" {
			if !containsFold(strings.Split(qop, ","), "auth") {
				continue
			}
			raw := make([]byte, 8)
			if _, err := rand.Read(raw); err != nil {
				return "", err
			}
			cnonce := hex.EncodeToString(raw)
			out += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s", response="%s"`, cnonce,
				sum(ha1+":"+nonce+":00000001:"+cnonce+":auth:"+ha2))
		} else {
			out += fmt.Sprintf(`, response="%s"`, sum(ha1+":"+nonce+":"+ha2))
		}
		if opaque := p["opaque"]; opaque != "" {
			out += fmt.Sprintf(`, opaque="%s"`, opaque)
		}
		return out, nil
	}
	return "", ErrUnsafe
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}

func sum(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// params reads the name="value" pairs of a challenge.
func params(s string) map[string]string {
	out := map[string]string{}
	for s != "" {
		s = strings.TrimLeft(s, ", \t")
		name, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		name = strings.ToLower(strings.TrimSpace(name))
		var value string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				break
			}
			value, s = rest[1:1+end], rest[end+2:]
		} else {
			value, s, _ = strings.Cut(rest, ",")
			value = strings.TrimSpace(value)
		}
		out[name] = value
	}
	return out
}

// videoFormat reads the video format out of a stream description (SDP).
func videoFormat(sdp string) string {
	video := false
	for _, line := range strings.Split(sdp, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") {
			video = strings.HasPrefix(line, "m=video")
			continue
		}
		if !video || !strings.HasPrefix(line, "a=rtpmap:") {
			continue
		}
		_, enc, _ := strings.Cut(line, " ")
		name, _, _ := strings.Cut(enc, "/")
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "H264":
			return H264
		case "H265", "HEVC":
			return H265
		}
	}
	return ""
}
