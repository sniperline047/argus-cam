package onvif

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// DiscoveryPort is the UDP port cameras listen on for discovery.
const DiscoveryPort = 3702

// MaxFound is the most cameras one Search returns.
const MaxFound = 64

const (
	maxResponders = 16
	sendGap       = 500 * time.Microsecond

	probeTemplate = `<?xml version="1.0" encoding="utf-8"?>` +
		`<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"` +
		` xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl">` +
		`<e:Header><w:MessageID>uuid:%s</w:MessageID>` +
		`<w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>` +
		`<w:Action e:mustUnderstand="true">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header>` +
		`<e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`
)

// Discover sends one ONVIF discovery announcement on the network that reaches via, listens for wait,
// and returns the local addresses that answered as cameras. It sends no credentials.
func Discover(ctx context.Context, via string, wait time.Duration) ([]string, error) {
	route, err := net.Dial("udp4", net.JoinHostPort(via, "9"))
	if err != nil {
		return nil, fmt.Errorf("onvif discovery: %w", err)
	}
	local := route.LocalAddr().(*net.UDPAddr).IP
	_ = route.Close()

	answered, err := Probe(ctx, &net.UDPAddr{IP: local}, &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: DiscoveryPort}, wait)
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, ip := range answered {
		if ip.IsPrivate() {
			hosts = append(hosts, ip.String())
		}
	}
	return hosts, nil
}

// Probe sends a discovery announcement from local to target, and again a quarter of wait later because a single
// packet is easily lost on Wi-Fi, listens for wait, and returns each address that answered as a camera, once each
// and at most 16.
func Probe(ctx context.Context, local, target *net.UDPAddr, wait time.Duration) ([]net.IP, error) {
	answers, err := probe(ctx, local, []*net.UDPAddr{target}, wait, maxResponders)
	var out []net.IP
	for _, a := range answers {
		out = append(out, a.ip)
	}
	return out, err
}

// Found is one camera that answered a search: its address and what it calls itself, which may be empty.
type Found struct {
	Address string
	Label   string
}

// Search looks for cameras from local, this machine's own address on the home network. It sends the discovery
// announcement to every camera on that network at once, and the same question straight to each address in direct,
// because a camera can stop hearing the network-wide announcement while it still answers one sent to itself. It
// listens for wait and returns the private addresses that answered as cameras, with the name each gave, at most
// MaxFound. It sends no credentials.
func Search(ctx context.Context, local net.IP, direct []net.IP, wait time.Duration) ([]Found, error) {
	targets := []*net.UDPAddr{{IP: net.IPv4(239, 255, 255, 250), Port: DiscoveryPort}}
	for _, ip := range direct {
		targets = append(targets, &net.UDPAddr{IP: ip, Port: DiscoveryPort})
	}
	found, err := Ask(ctx, &net.UDPAddr{IP: local}, targets, wait)
	if err != nil {
		return nil, err
	}
	var out []Found
	for _, f := range found {
		if ip := net.ParseIP(f.Address); ip != nil && ip.IsPrivate() {
			out = append(out, f)
		}
	}
	return out, nil
}

// Ask sends the discovery question from local to every one of targets, twice, listens for wait, and returns each
// address that answered as a camera, once each and at most MaxFound, with the name it gave. A target that cannot
// be sent to is skipped; it is an error only when none could be.
func Ask(ctx context.Context, local *net.UDPAddr, targets []*net.UDPAddr, wait time.Duration) ([]Found, error) {
	answers, err := probe(ctx, local, targets, wait, MaxFound)
	var out []Found
	for _, a := range answers {
		out = append(out, Found{Address: a.ip.String(), Label: a.label})
	}
	return out, err
}

type answer struct {
	ip    net.IP
	label string
}

// sendAll sends msg to every target, a moment apart so a long list does not flood the network, until stop is
// closed. It returns how many were sent and the last failure.
func sendAll(conn *net.UDPConn, msg []byte, targets []*net.UDPAddr, stop <-chan struct{}) (sent int, failure error) {
	for i, target := range targets {
		if i > 0 {
			select {
			case <-stop:
				return sent, failure
			case <-time.After(sendGap):
			}
		}
		if _, err := conn.WriteToUDP(msg, target); err != nil {
			failure = err
			continue
		}
		sent++
	}
	return sent, failure
}

func probe(ctx context.Context, local *net.UDPAddr, targets []*net.UDPAddr, wait time.Duration, limit int) ([]answer, error) {
	conn, err := net.ListenUDP("udp4", local)
	if err != nil {
		return nil, fmt.Errorf("onvif discovery: %w", err)
	}
	defer conn.Close()

	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	msg := []byte(fmt.Sprintf(probeTemplate, fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])))
	stopSending := make(chan struct{})
	if sent, err := sendAll(conn, msg, targets, ctx.Done()); sent == 0 {
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = errors.New("there was nowhere to send the question")
		}
		return nil, fmt.Errorf("onvif discovery: %w", err)
	}
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		select {
		case <-stopSending:
			return
		case <-time.After(wait / 4):
		}
		sendAll(conn, msg, targets, stopSending)
	}()
	defer func() {
		close(stopSending)
		<-sending
	}()

	_ = conn.SetReadDeadline(time.Now().Add(wait))
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	defer stop()

	seen := map[string]bool{}
	var out []answer
	buf := make([]byte, 65535)
	for len(out) < limit {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if !bytes.Contains(buf[:n], []byte("ProbeMatch")) || seen[from.IP.String()] {
			continue
		}
		seen[from.IP.String()] = true
		out = append(out, answer{ip: from.IP, label: Label(string(buf[:n]))})
	}
	return out, ctx.Err()
}

var scopes = regexp.MustCompile(`<[^>]*Scopes[^>]*>([^<]*)<`)

// MaxLabel is the longest name taken from a camera's search answer.
const MaxLabel = 40

// Label reads what a camera calls itself out of its search answer: its name, or failing that its model. The
// answer comes from the network unasked, so only letters, digits, spaces and a few plain signs are kept, and at
// most MaxLabel characters.
func Label(answer string) string {
	m := scopes.FindStringSubmatch(answer)
	if m == nil {
		return ""
	}
	var name, hardware string
	for _, scope := range strings.Fields(m[1]) {
		rest, ok := strings.CutPrefix(scope, "onvif://www.onvif.org/")
		if !ok {
			continue
		}
		kind, value, _ := strings.Cut(rest, "/")
		if plain, err := url.PathUnescape(value); err == nil {
			value = plain
		}
		switch {
		case kind == "name" && name == "":
			name = value
		case kind == "hardware" && hardware == "":
			hardware = value
		}
	}
	for _, v := range []string{name, hardware} {
		if clean := cleanLabel(v); clean != "" {
			return clean
		}
	}
	return ""
}

func cleanLabel(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == MaxLabel {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" -_.()+", r) {
			b.WriteRune(r)
			n++
		}
	}
	return strings.TrimSpace(b.String())
}
