// Package onvif is a minimal ONVIF client covering the pan and tilt calls the cameras were proven to support.
package onvif

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	nsDevice = "http://www.onvif.org/ver10/device/wsdl"
	nsMedia  = "http://www.onvif.org/ver10/media/wsdl"
	nsPTZ    = "http://www.onvif.org/ver20/ptz/wsdl"
	nsTT     = "http://www.onvif.org/ver10/schema"

	wsseSecExt  = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"
	wsseUtility = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"
	wsseDigest  = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest"
	wsseBase64  = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary"
)

var (
	profileToken = regexp.MustCompile(`<[^>]*Profiles[^>]*\stoken="([^"]+)"`)
	hwAddress    = regexp.MustCompile(`<[^>]*HwAddress[^>]*>([^<]+)<`)
	faultText    = regexp.MustCompile(`<[^>]*Text[^>]*>([^<]+)<`)
)

// ErrSignIn marks an answer in which the camera refused the user name and password.
var ErrSignIn = errors.New("the camera refused the sign-in")

var refusal = regexp.MustCompile(`(?i)not\s?authorized|unauthorized|failedauthentication`)

// errRedirect refuses every redirect, so the camera login is never carried to another address.
var errRedirect = errors.New("onvif: the camera tried to send the request elsewhere; refused")

// Client talks to one camera's ONVIF service.
type Client struct {
	base     string
	username string
	password string
	http     *http.Client
}

// New returns a client for the camera at host and port.
func New(host string, port int, username, password string) *Client {
	return &Client{
		base:     "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/onvif/",
		username: username,
		password: password,
		http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirect
		}},
	}
}

// HardwareAddress returns the camera's factory-set network ID, lower case with colons.
func (c *Client) HardwareAddress(ctx context.Context) (string, error) {
	resp, err := c.call(ctx, "device_service", `<GetNetworkInterfaces xmlns="`+nsDevice+`"/>`)
	if err != nil {
		return "", err
	}
	m := hwAddress.FindStringSubmatch(resp)
	if m == nil {
		return "", fmt.Errorf("onvif: camera returned no hardware address")
	}
	mac, err := net.ParseMAC(strings.TrimSpace(m[1]))
	if err != nil {
		return "", fmt.Errorf("onvif: camera returned an unreadable hardware address")
	}
	return mac.String(), nil
}

// ProfileToken returns the camera's first media profile, which the pan and tilt calls need.
func (c *Client) ProfileToken(ctx context.Context) (string, error) {
	resp, err := c.call(ctx, "media_service", `<GetProfiles xmlns="`+nsMedia+`"/>`)
	if err != nil {
		return "", err
	}
	m := profileToken.FindStringSubmatch(resp)
	if m == nil {
		return "", fmt.Errorf("onvif: camera returned no media profile")
	}
	return m[1], nil
}

// Move starts a continuous pan and tilt at the given speeds, each between -1 and 1.
func (c *Client) Move(ctx context.Context, token string, x, y float64) error {
	body := fmt.Sprintf(
		`<ContinuousMove xmlns="%s"><ProfileToken>%s</ProfileToken><Velocity><PanTilt xmlns="%s" x="%.2f" y="%.2f"/></Velocity></ContinuousMove>`,
		nsPTZ, escape(token), nsTT, x, y)
	_, err := c.call(ctx, "ptz_service", body)
	return err
}

// Stop ends any pan and tilt movement.
func (c *Client) Stop(ctx context.Context, token string) error {
	body := fmt.Sprintf(
		`<Stop xmlns="%s"><ProfileToken>%s</ProfileToken><PanTilt>true</PanTilt><Zoom>false</Zoom></Stop>`,
		nsPTZ, escape(token))
	_, err := c.call(ctx, "ptz_service", body)
	return err
}

func (c *Client) call(ctx context.Context, service, body string) (string, error) {
	header, err := c.securityHeader()
	if err != nil {
		return "", err
	}
	envelope := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
		header + `<s:Body>` + body + `</s:Body></s:Envelope>`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+service, strings.NewReader(envelope))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("onvif %s: %w", service, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("onvif %s: %w", service, err)
	}
	if resp.StatusCode != http.StatusOK {
		reason := "no reason given"
		if m := faultText.FindSubmatch(data); m != nil {
			reason = string(m[1])
		}
		if resp.StatusCode == http.StatusUnauthorized || refusal.Match(data) {
			return "", fmt.Errorf("onvif %s: HTTP %d: %q: %w", service, resp.StatusCode, reason, ErrSignIn)
		}
		return "", fmt.Errorf("onvif %s: HTTP %d: %q", service, resp.StatusCode, reason)
	}
	return string(data), nil
}

func (c *Client) securityHeader() (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	created := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	sum := sha1.New()
	sum.Write(nonce)
	sum.Write([]byte(created))
	sum.Write([]byte(c.password))
	digest := base64.StdEncoding.EncodeToString(sum.Sum(nil))

	return `<s:Header><Security s:mustUnderstand="1" xmlns="` + wsseSecExt + `"><UsernameToken>` +
		`<Username>` + escape(c.username) + `</Username>` +
		`<Password Type="` + wsseDigest + `">` + digest + `</Password>` +
		`<Nonce EncodingType="` + wsseBase64 + `">` + base64.StdEncoding.EncodeToString(nonce) + `</Nonce>` +
		`<Created xmlns="` + wsseUtility + `">` + created + `</Created>` +
		`</UsernameToken></Security></s:Header>`, nil
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
