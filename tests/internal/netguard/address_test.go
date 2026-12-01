package netguard_test

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"argus/internal/netguard"
)

func network(prefix, self string) netguard.Network {
	return netguard.Network{Prefix: netip.MustParsePrefix(prefix), Self: netip.MustParseAddr(self)}
}

// homeRule is a hub at 192.168.1.50 on the home network 192.168.1.0/24, router at 192.168.1.1, which also has a
// second private network (a guest Wi-Fi) and a Tailscale address that are not the home network.
func homeRule() netguard.HomeRule {
	return netguard.HomeRule{Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{
			network("192.168.1.0/24", "192.168.1.50"),
			network("10.8.0.0/16", "10.8.0.2"),
			network("100.64.0.0/10", "100.101.102.103"),
		}, nil
	}}
}

func TestACameraAddressOnTheHomeNetworkIsAccepted(t *testing.T) {
	for _, address := range []string{"192.168.1.20", "192.168.1.2", "192.168.1.254", "192.168.1.100"} {
		got, err := homeRule().Check(address, []string{"192.168.1.30"})
		if err != nil || got != address {
			t.Errorf("%s: got %q, %v; want it accepted as written", address, got, err)
		}
	}
}

func TestAddressesACameraMayNotHave(t *testing.T) {
	for name, address := range map[string]string{
		"the hub itself":                    "192.168.1.50",
		"the router":                        "192.168.1.1",
		"the network's own address":         "192.168.1.0",
		"the broadcast address":             "192.168.1.255",
		"another subnet at home":            "192.168.2.20",
		"a private network not the home":    "10.8.0.20",
		"the hub on that other network":     "10.8.0.2",
		"another private range":             "172.16.5.4",
		"a public address":                  "8.8.8.8",
		"a public address near the home":    "192.169.1.20",
		"a Tailscale address":               "100.101.102.104",
		"this machine":                      "127.0.0.1",
		"a link-local address":              "169.254.10.10",
		"the everywhere address":            "255.255.255.255",
		"the unset address":                 "0.0.0.0",
		"a multicast address":               "239.255.255.250",
		"IPv6":                              "2001:db8::20",
		"IPv6 loopback":                     "::1",
		"IPv4 written as IPv6":              "::ffff:192.168.1.20",
		"IPv6 in brackets":                  "[2001:db8::20]",
		"a name":                            "camera.local",
		"a name that looks local":           "localhost",
		"a name ending in the address":      "evil.192.168.1.20",
		"a port":                            "192.168.1.20:554",
		"a web address":                     "http://192.168.1.20",
		"a stream address":                  "rtsp://192.168.1.20/live",
		"a sign-in in front":                "admin@192.168.1.20",
		"a path behind":                     "192.168.1.20/live",
		"a network range":                   "192.168.1.20/24",
		"leading zeros":                     "192.168.01.20",
		"a leading zero in the last number": "192.168.1.020",
		"octal":                             "0300.0250.01.024",
		"hex":                               "0xc0.0xa8.0x1.0x14",
		"one big number":                    "3232235796",
		"three numbers":                     "192.168.1",
		"five numbers":                      "192.168.1.20.1",
		"a number too large":                "192.168.1.256",
		"a negative number":                 "192.168.1.-2",
		"a space in front":                  " 192.168.1.20",
		"a space behind":                    "192.168.1.20 ",
		"a space inside":                    "192.168. 1.20",
		"a tab behind":                      "192.168.1.20\t",
		"a line break behind":               "192.168.1.20\n",
		"a second address on another line":  "192.168.1.20\n8.8.8.8",
		"a nul byte":                        "192.168.1.20\x00",
		"a trailing dot":                    "192.168.1.20.",
		"a zone":                            "192.168.1.20%en0",
		"full-width digits":                 "１９２.168.1.20",
		"nothing":                           "",
		"a comma list":                      "192.168.1.20,192.168.1.21",
	} {
		got, err := homeRule().Check(address, nil)
		var bad *netguard.AddressError
		if err == nil || got != "" {
			t.Errorf("%s (%q) was accepted as %q", name, address, got)
			continue
		}
		if !errors.As(err, &bad) || bad.Taken {
			t.Errorf("%s (%q): got %v, want a plain refusal that is not about another camera", name, address, err)
			continue
		}
		if bad.Reason == "" || strings.Contains(bad.Reason, "netip") || strings.Contains(bad.Reason, "ParseAddr") {
			t.Errorf("%s: the reason is not in plain words: %q", name, bad.Reason)
		}
	}
}

func TestAnAddressAnotherCameraHasIsRefusedAsTaken(t *testing.T) {
	_, err := homeRule().Check("192.168.1.20", []string{"192.168.1.21", "192.168.1.20"})
	var bad *netguard.AddressError
	if !errors.As(err, &bad) || !bad.Taken {
		t.Fatalf("got %v, want a refusal marked as taken", err)
	}
	if _, err := homeRule().Check("192.168.1.1", []string{"192.168.1.1"}); !errors.As(err, &bad) || bad.Taken {
		t.Errorf("the router, also listed as taken: got %v, want the refusal about the router", err)
	}
}

func TestTheHomeNetworkIsTheRoutersOwn(t *testing.T) {
	wide := netguard.HomeRule{Gateway: "10.0.0.1", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("10.0.0.0/22", "10.0.1.9")}, nil
	}}
	for address, ok := range map[string]bool{
		"10.0.2.7":   true,
		"10.0.3.254": true,
		"10.0.0.255": true,
		"10.0.1.0":   true,
		"10.0.0.0":   false,
		"10.0.3.255": false,
		"10.0.4.1":   false,
		"10.0.1.9":   false,
		"10.0.0.1":   false,
	} {
		if _, err := wide.Check(address, nil); (err == nil) != ok {
			t.Errorf("%s on 10.0.0.0/22: accepted %v, want %v (%v)", address, err == nil, ok, err)
		}
	}

	odd := netguard.HomeRule{Gateway: "192.168.1.129", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("192.168.1.128/26", "192.168.1.140")}, nil
	}}
	for address, ok := range map[string]bool{
		"192.168.1.130": true,
		"192.168.1.190": true,
		"192.168.1.128": false,
		"192.168.1.191": false,
		"192.168.1.192": false,
		"192.168.1.20":  false,
	} {
		if _, err := odd.Check(address, nil); (err == nil) != ok {
			t.Errorf("%s on 192.168.1.128/26: accepted %v, want %v (%v)", address, err == nil, ok, err)
		}
	}
}

func TestCandidatesAreExactlyTheAddressesTheRuleAccepts(t *testing.T) {
	taken := []string{"192.168.1.21", "192.168.1.23"}
	sweeps, err := homeRule().Candidates(taken)
	if err != nil || len(sweeps) != 1 || sweeps[0].Self != netip.MustParseAddr("192.168.1.50") {
		t.Fatalf("got %+v, %v; want one sweep, of the home network only, from the hub's own address there", sweeps, err)
	}
	listed := map[string]bool{}
	for _, addr := range sweeps[0].Addresses {
		if listed[addr.String()] {
			t.Errorf("%s is listed twice", addr)
		}
		listed[addr.String()] = true
		if _, err := homeRule().Check(addr.String(), taken); err != nil {
			t.Errorf("%s is listed, but the rule refuses it: %v", addr, err)
		}
	}
	for i := 0; i < 256; i++ {
		addr := netip.AddrFrom4([4]byte{192, 168, 1, byte(i)}).String()
		_, err := homeRule().Check(addr, taken)
		if (err == nil) != listed[addr] {
			t.Errorf("%s: the rule accepts it: %v, but listed: %v", addr, err == nil, listed[addr])
		}
	}
	if len(listed) != 250 {
		t.Errorf("%d addresses listed, want 250: the 254 of the network less the hub, the router and two cameras", len(listed))
	}
	for what, addr := range map[string]string{"the hub": "192.168.1.50", "the router": "192.168.1.1", "the network's own address": "192.168.1.0",
		"the broadcast address": "192.168.1.255", "a camera already listed": "192.168.1.21", "the guest network": "10.8.0.20", "a Tailscale address": "100.101.102.104"} {
		if listed[addr] {
			t.Errorf("%s (%s) is listed", what, addr)
		}
	}
}

func TestCandidatesOnOtherNetworks(t *testing.T) {
	count := func(rule netguard.HomeRule) (int, []netguard.Sweep) {
		t.Helper()
		sweeps, err := rule.Candidates(nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range sweeps {
			for _, addr := range s.Addresses {
				n++
				if _, err := rule.Check(addr.String(), nil); err != nil {
					t.Errorf("%s is listed, but the rule refuses it: %v", addr, err)
				}
			}
		}
		return n, sweeps
	}
	wide := netguard.HomeRule{Gateway: "10.0.0.1", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("10.0.0.0/22", "10.0.1.9")}, nil
	}}
	if n, _ := count(wide); n != 1020 {
		t.Errorf("a network of 1024 addresses: %d listed, want 1020 (less its own and broadcast address, the hub and the router)", n)
	}
	huge := netguard.HomeRule{Gateway: "10.0.0.1", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("10.0.0.0/8", "10.20.30.40")}, nil
	}}
	n, sweeps := count(huge)
	if n != 255 || n > netguard.MaxSweep {
		t.Errorf("a network of millions of addresses: %d listed, want only the 255 around the hub", n)
	}
	for _, addr := range sweeps[0].Addresses {
		if b := addr.As4(); b[0] != 10 || b[1] != 20 || b[2] != 30 {
			t.Fatalf("%s is listed, far from the hub at 10.20.30.40", addr)
		}
	}
	small := netguard.HomeRule{Gateway: "192.168.1.129", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("192.168.1.128/26", "192.168.1.140")}, nil
	}}
	if n, _ := count(small); n != 60 {
		t.Errorf("a network of 64 addresses: %d listed, want 60", n)
	}
	off := netguard.HomeRule{Gateway: "192.168.1.1", Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{
			network("192.168.1.0/24", "192.168.1.50"),
			network("10.8.0.0/24", "10.8.0.2"),
			network("100.64.0.0/10", "100.101.102.103"),
			network("203.0.113.0/24", "203.0.113.9"),
		}, nil
	}}
	n, sweeps = count(off)
	if len(sweeps) != 2 || n != 252+253 {
		t.Errorf("with the check off: %d addresses in %d sweeps, want 505 in 2 (the two private networks, never the Tailscale or public one)", n, len(sweeps))
	}
	none := netguard.HomeRule{Gateway: "192.168.7.1", Checked: true, Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("192.168.1.0/24", "192.168.1.50")}, nil
	}}
	if sweeps, err := none.Candidates(nil); !errors.Is(err, netguard.ErrNoNetwork) || sweeps != nil {
		t.Errorf("with no home network: %+v, %v; want nothing to ask", sweeps, err)
	}
}

func TestNoHomeNetworkMeansNoAddressIsAccepted(t *testing.T) {
	for name, rule := range map[string]netguard.HomeRule{
		"the router is on none of this machine's networks": {Gateway: "192.168.7.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{network("192.168.1.0/24", "192.168.1.50")}, nil
		}},
		"the networks cannot be read": {Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return nil, errors.New("not allowed")
		}},
		"no networks at all": {Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) { return nil, nil }},
		"the check is on but no router is set": {Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{network("192.168.1.0/24", "192.168.1.50")}, nil
		}},
		"the only network is public": {Gateway: "203.0.113.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{network("203.0.113.0/24", "203.0.113.9")}, nil
		}},
		"the network is a single address": {Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{network("192.168.1.50/32", "192.168.1.50")}, nil
		}},
		"the network is a pair of addresses": {Gateway: "192.168.1.1", Checked: true, Networks: func() ([]netguard.Network, error) {
			return []netguard.Network{network("192.168.1.0/31", "192.168.1.0")}, nil
		}},
	} {
		for _, address := range []string{"192.168.1.20", "192.168.7.20", "203.0.113.20", "192.168.1.1"} {
			_, err := rule.Check(address, nil)
			if err == nil {
				t.Errorf("%s: %s was accepted", name, address)
			} else if !errors.Is(err, netguard.ErrNoNetwork) {
				t.Errorf("%s: %s: got %v, want it to say the home network is not known", name, address, err)
			}
		}
		if _, err := rule.Home(); !errors.Is(err, netguard.ErrNoNetwork) {
			t.Errorf("%s: Home gave %v, want no home network", name, err)
		}
	}
}

func TestWithTheCheckOffTheHomeIsEveryPrivateNetworkThisMachineIsOn(t *testing.T) {
	off := netguard.HomeRule{Gateway: "192.168.1.1", Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{
			network("192.168.1.0/24", "192.168.1.50"),
			network("10.8.0.0/16", "10.8.0.2"),
			network("100.64.0.0/10", "100.101.102.103"),
			network("203.0.113.0/24", "203.0.113.9"),
		}, nil
	}}
	for address, ok := range map[string]bool{
		"192.168.1.20":    true,
		"10.8.3.4":        true,
		"192.168.1.50":    false,
		"10.8.0.2":        false,
		"192.168.1.1":     false,
		"192.168.1.255":   false,
		"10.8.255.255":    false,
		"10.8.0.0":        false,
		"192.168.2.20":    false,
		"172.16.0.9":      false,
		"100.101.102.104": false,
		"203.0.113.20":    false,
		"8.8.8.8":         false,
		"2001:db8::20":    false,
		"camera.local":    false,
	} {
		if _, err := off.Check(address, nil); (err == nil) != ok {
			t.Errorf("%s with the check off: accepted %v, want %v (%v)", address, err == nil, ok, err)
		}
	}
	home, err := off.Home()
	if err != nil || len(home) != 2 {
		t.Errorf("home networks with the check off: %v, %v; want the two private ones", home, err)
	}

	noRouter := netguard.HomeRule{Networks: func() ([]netguard.Network, error) {
		return []netguard.Network{network("192.168.1.0/24", "192.168.1.50")}, nil
	}}
	if _, err := noRouter.Check("192.168.1.20", nil); err != nil {
		t.Errorf("no router set and the check off: %v", err)
	}
	if _, err := noRouter.Check("192.168.1.50", nil); err == nil {
		t.Error("no router set and the check off: the hub's own address was accepted")
	}
}

func TestConnectedListsThisMachinesOwnNetworks(t *testing.T) {
	list, err := netguard.Connected("")
	if err != nil {
		t.Skipf("this machine has no network to list: %v", err)
	}
	for _, n := range list {
		if !n.Self.Is4() || n.Self.IsLoopback() || !n.Prefix.Contains(n.Self) || n.Prefix != n.Prefix.Masked() {
			t.Errorf("network %v with own address %v does not hold together", n.Prefix, n.Self)
		}
	}
}
