package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
)

// Network is one local network this machine is directly connected to: the range of addresses on it and this
// machine's own address there.
type Network struct {
	Prefix netip.Prefix
	Self   netip.Addr
}

// HomeRule decides which addresses a camera may have. It is the only place that decision is made, so the camera
// sign-in is never sent anywhere but the home network.
//
// With Checked set (the home-network check is on) the home network is the local network Gateway is on. Without it
// the owner chose to run without the check, and the home network is every private network this machine is directly
// connected to. Either way an address must be a plain IPv4 address in a private range, and may not be this machine,
// the router, or the network's own or broadcast address.
type HomeRule struct {
	Gateway string
	Checked bool
	// Networks replaces the lookup of this machine's local networks, for tests.
	Networks func() ([]Network, error)
}

// AddressError is why an address was refused, in plain words. Taken is set when the address is fine in itself but
// another camera already has it.
type AddressError struct {
	Reason string
	Taken  bool
}

func (e *AddressError) Error() string { return e.Reason }

func refused(format string, args ...any) error {
	return &AddressError{Reason: fmt.Sprintf(format, args...)}
}

// ErrNoNetwork means this machine could not tell which local network it is on.
var ErrNoNetwork = errors.New("this machine could not tell which home network it is on")

// Home returns the networks that count as the home network right now.
func (r HomeRule) Home() ([]Network, error) {
	lookup := r.Networks
	if lookup == nil {
		lookup = func() ([]Network, error) { return Connected(r.Gateway) }
	}
	all, err := lookup()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoNetwork, err)
	}
	gateway, gatewayErr := netip.ParseAddr(r.Gateway)
	var home []Network
	for _, n := range all {
		if !n.Prefix.IsValid() || !n.Prefix.Addr().Is4() || !n.Self.Is4() || n.Prefix.Bits() > 30 || !n.Prefix.Addr().IsPrivate() {
			continue
		}
		n.Prefix = n.Prefix.Masked()
		if r.Checked && (gatewayErr != nil || !n.Prefix.Contains(gateway)) {
			continue
		}
		home = append(home, n)
	}
	if len(home) == 0 {
		return nil, ErrNoNetwork
	}
	return home, nil
}

// Check accepts address when it may be a camera's: written as four plain numbers (no name, port, spaces or leading
// zeros), on the home network, and not this machine, the router, a network or broadcast address, or one of taken
// (addresses other cameras already have). It returns the address, or an *AddressError saying why not; when this
// machine's networks cannot be read the error wraps ErrNoNetwork.
func (r HomeRule) Check(address string, taken []string) (string, error) {
	addr, err := netip.ParseAddr(address)
	if err != nil || !addr.Is4() || addr.String() != address {
		return "", refused("that is not an address like 192.168.1.20")
	}
	home, err := r.Home()
	if err != nil {
		return "", err
	}
	if err := r.accept(home, addr, taken); err != nil {
		return "", err
	}
	return address, nil
}

// accept is the rule itself, for an IPv4 address and the home networks as they are now.
func (r HomeRule) accept(home []Network, addr netip.Addr, taken []string) error {
	var on *Network
	for i := range home {
		if home[i].Self == addr {
			return refused("that is the address of the Argus hub itself, not of a camera")
		}
		if on == nil && home[i].Prefix.Contains(addr) {
			on = &home[i]
		}
	}
	if gateway, err := netip.ParseAddr(r.Gateway); err == nil && gateway == addr {
		return refused("that is the address of the home router, not of a camera")
	}
	if on == nil || !addr.IsPrivate() {
		return refused("that address is not on the home network; a camera's address starts like the hub's own, %s", sample(home[0]))
	}
	if addr == on.Prefix.Addr() || addr == broadcast(on.Prefix) {
		return refused("that address stands for the whole home network, not for one camera")
	}
	if slices.Contains(taken, addr.String()) {
		return &AddressError{Reason: "another camera in the list already has that address", Taken: true}
	}
	return nil
}

// MaxSweep is the most addresses of one home network that Candidates looks at.
const MaxSweep = 1024

// Sweep is every address on one home network that a camera not yet in the list could have, with this machine's
// own address there.
type Sweep struct {
	Self      netip.Addr
	Addresses []netip.Addr
}

// Candidates lists, for each home network, the addresses Check accepts, so a search can ask each one whether it is
// a camera. On a home network of more than MaxSweep addresses only the 256 around this machine's own are listed.
func (r HomeRule) Candidates(taken []string) ([]Sweep, error) {
	home, err := r.Home()
	if err != nil {
		return nil, err
	}
	var out []Sweep
	for _, n := range home {
		span := n.Prefix
		if span.Bits() < 22 {
			span = netip.PrefixFrom(n.Self, 24).Masked()
		}
		sweep := Sweep{Self: n.Self}
		for addr := span.Addr(); addr.IsValid() && span.Contains(addr); addr = addr.Next() {
			if r.accept(home, addr, taken) == nil {
				sweep.Addresses = append(sweep.Addresses, addr)
			}
		}
		out = append(out, sweep)
	}
	return out, nil
}

// sample shows what an address on n looks like, without giving away more than its first three numbers.
func sample(n Network) string {
	b := n.Self.As4()
	return fmt.Sprintf("%d.%d.%d.…", b[0], b[1], b[2])
}

func broadcast(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	host := 32 - p.Bits()
	for i := 3; i >= 0 && host > 0; i-- {
		n := min(host, 8)
		b[i] |= byte(0xff >> (8 - n))
		host -= n
	}
	return netip.AddrFrom4(b)
}

// Connected lists the IPv4 networks this machine is directly connected to, leaving out the loopback. Where the
// system does not let an app list its network connections (some Android versions), it falls back to the one
// connection that leads to via (or to the default route when via is empty) and takes it to be a network of 256
// addresses, the usual size at home.
func Connected(via string) ([]Network, error) {
	addrs, err := net.InterfaceAddrs()
	var out []Network
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		self, ok := netip.AddrFromSlice(ipnet.IP.To4())
		ones, bits := ipnet.Mask.Size()
		if !ok || bits != 32 || self.IsLoopback() {
			continue
		}
		out = append(out, Network{Prefix: netip.PrefixFrom(self, ones).Masked(), Self: self})
	}
	if len(out) > 0 {
		return out, nil
	}
	self, routeErr := routeTo(via)
	if routeErr != nil {
		if err != nil {
			return nil, err
		}
		return nil, routeErr
	}
	return []Network{{Prefix: netip.PrefixFrom(self, 24).Masked(), Self: self}}, nil
}

// routeTo returns this machine's own address on the connection that leads to via. It sends nothing.
func routeTo(via string) (netip.Addr, error) {
	if via == "" {
		via = "192.0.2.1"
	}
	conn, err := net.Dial("udp4", net.JoinHostPort(via, "9"))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("finding this machine's own network address: %w", err)
	}
	defer conn.Close()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}, errors.New("finding this machine's own network address: no address")
	}
	self, ok := netip.AddrFromSlice(local.IP.To4())
	if !ok || self.IsLoopback() || self.IsUnspecified() {
		return netip.Addr{}, errors.New("finding this machine's own network address: no address")
	}
	return self, nil
}
