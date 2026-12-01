// Package netguard checks that this machine is on the home network before camera credentials are used.
package netguard

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cacheFor = 20 * time.Second

// Guard answers whether the default router is the home router, identified by its hardware address.
type Guard struct {
	ip  string
	mac string

	mu      sync.Mutex
	checked time.Time
	home    bool
}

// New builds a Guard. With both values empty the guard is disabled and always reports home.
func New(gatewayIP, gatewayMAC string) (*Guard, error) {
	if gatewayIP == "" && gatewayMAC == "" {
		return &Guard{}, nil
	}
	if net.ParseIP(gatewayIP) == nil {
		return nil, fmt.Errorf("HOME_GATEWAY_IP %q is not an address", gatewayIP)
	}
	mac, err := normalizeMAC(gatewayMAC)
	if err != nil {
		return nil, fmt.Errorf("HOME_GATEWAY_MAC: %w", err)
	}
	return &Guard{ip: gatewayIP, mac: mac}, nil
}

// Enabled reports whether a home router was configured.
func (g *Guard) Enabled() bool { return g.mac != "" }

// AtHome reports whether the router at the configured address has the home router's hardware address.
func (g *Guard) AtHome() bool {
	if !g.Enabled() {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.checked) < cacheFor {
		return g.home
	}
	g.home = g.check()
	g.checked = time.Now()
	return g.home
}

func (g *Guard) check() bool {
	mac, err := NeighbourMAC(g.ip)
	return err == nil && mac == g.mac
}

// NeighbourMAC returns the hardware address this machine's neighbour table holds for ip on the local network,
// lower case with colons. It first sends one empty packet to ip so the table has an entry, and tries a few times.
func NeighbourMAC(ip string) (string, error) {
	nudge(ip)
	var err error
	for range 5 {
		var mac string
		if mac, err = lookupMAC(ip); err == nil {
			return mac, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", fmt.Errorf("looking up the hardware address of %s: %w", ip, err)
}

func nudge(ip string) {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(ip, "9"), time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte{0})
}

func lookupMAC(ip string) (string, error) {
	if runtime.GOOS == "linux" || runtime.GOOS == "android" {
		if data, err := os.ReadFile("/proc/net/arp"); err == nil {
			return MACInARPFile(string(data), ip)
		}
		return macFromIPTool(ip)
	}

	out, err := exec.Command("arp", "-n", ip).Output()
	if err != nil {
		return "", err
	}
	return MACAfter(string(out), "at")
}

// macFromIPTool asks the system's ip tool, for Android versions that hide /proc/net/arp from apps.
func macFromIPTool(ip string) (string, error) {
	var out []byte
	var err error
	for _, bin := range []string{"ip", "/system/bin/ip"} {
		if out, err = exec.Command(bin, "neigh", "show", ip).Output(); err == nil {
			return MACAfter(string(out), "lladdr")
		}
	}
	return "", err
}

// MACInARPFile returns the hardware address listed for ip in the text of Linux's /proc/net/arp.
func MACInARPFile(data, ip string) (string, error) {
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == ip {
			return normalizeMAC(fields[3])
		}
	}
	return "", fmt.Errorf("no entry for %s", ip)
}

// MACAfter returns the hardware address that follows word in a command's output, such as "at" from arp
// or "lladdr" from ip neigh.
func MACAfter(out, word string) (string, error) {
	fields := strings.Fields(out)
	for i, f := range fields {
		if f == word && i+1 < len(fields) {
			return normalizeMAC(fields[i+1])
		}
	}
	return "", fmt.Errorf("no hardware address in the answer")
}

func normalizeMAC(s string) (string, error) {
	parts := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool { return r == ':' || r == '-' })
	if len(parts) != 6 {
		return "", fmt.Errorf("%q is not a hardware address", s)
	}
	out := make([]string, 6)
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return "", fmt.Errorf("%q is not a hardware address", s)
		}
		out[i] = fmt.Sprintf("%02x", n)
	}
	return strings.Join(out, ":"), nil
}
