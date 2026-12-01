package netguard_test

import (
	"testing"

	"argus/internal/netguard"
)

func TestReadingTheRoutersHardwareAddress(t *testing.T) {
	const want = "02:00:5e:10:00:02"

	arpFile := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.1.201      0x1         0x2         02:00:5e:10:00:02     *        wlan0\n" +
		"192.168.1.210    0x1         0x2         02:00:5e:10:00:09     *        wlan0\n"
	if got, err := netguard.MACInARPFile(arpFile, "192.168.1.201"); err != nil || got != want {
		t.Errorf("network table file: got %q, %v", got, err)
	}
	if got, err := netguard.MACInARPFile(arpFile, "192.168.1.9"); err == nil {
		t.Errorf("network table file, unknown address: got %q, want an error", got)
	}

	if got, err := netguard.MACAfter("192.168.1.201 dev wlan0 lladdr 02:00:5e:10:00:02 DELAY\n", "lladdr"); err != nil || got != want {
		t.Errorf("ip tool: got %q, %v", got, err)
	}
	if got, err := netguard.MACAfter("192.168.1.201 dev wlan0  FAILED\n", "lladdr"); err == nil {
		t.Errorf("ip tool, no answer from the router: got %q, want an error", got)
	}

	if got, err := netguard.MACAfter("? (192.168.1.201) at 02:00:5e:10:00:02 on en0 ifscope [ethernet]\n", "at"); err != nil || got != want {
		t.Errorf("mac arp: got %q, %v", got, err)
	}
	if got, err := netguard.MACAfter("? (192.168.1.203) at 2:0:5e:10:0:3 on en0 ifscope [ethernet]\n", "at"); err != nil || got != "02:00:5e:10:00:03" {
		t.Errorf("mac arp with a shortened address: got %q, %v", got, err)
	}
	if got, err := netguard.MACAfter("? (192.168.1.5) at (incomplete) on en0 ifscope [ethernet]\n", "at"); err == nil {
		t.Errorf("mac arp, incomplete entry: got %q, want an error", got)
	}
}

func TestDisabledGuardAlwaysReportsHome(t *testing.T) {
	g, err := netguard.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	if g.Enabled() {
		t.Error("a guard with no home router is reported as switched on")
	}
	if !g.AtHome() {
		t.Error("a switched-off guard did not report home")
	}
}

func TestNewChecksTheHomeRouter(t *testing.T) {
	for _, mac := range []string{"02:00:5e:10:00:02", "02-00-5E-10-00-02", "2:0:5e:10:0:2"} {
		g, err := netguard.New("192.168.1.201", mac)
		if err != nil {
			t.Errorf("router %s was refused: %v", mac, err)
			continue
		}
		if !g.Enabled() {
			t.Errorf("router %s: guard is not switched on", mac)
		}
	}
	for _, tc := range []struct{ ip, mac string }{
		{"192.168.1.201", ""},
		{"", "02:00:5e:10:00:02"},
		{"router.home", "02:00:5e:10:00:02"},
		{"192.168.1.201", "02:00:5e:10:00"},
		{"192.168.1.201", "02:00:5e:10:00:02:01"},
		{"192.168.1.201", "02:00:5e:10:00:zz"},
		{"192.168.1.201", "102:00:5e:10:00:02"},
	} {
		if _, err := netguard.New(tc.ip, tc.mac); err == nil {
			t.Errorf("router %q at %q was accepted", tc.mac, tc.ip)
		}
	}
}

func TestReadingHardwareAddressesWithOtherSeparators(t *testing.T) {
	arpFile := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.1.201      0x1         0x2         02-00-5E-10-00-02     *        wlan0\n" +
		"192.168.1.202     0x1         0x0         00:00:00:00:00:00     *        wlan0\n" +
		"192.168.1.2\n"
	if got, err := netguard.MACInARPFile(arpFile, "192.168.1.201"); err != nil || got != "02:00:5e:10:00:02" {
		t.Errorf("dash separated address: got %q, %v", got, err)
	}
	if got, err := netguard.MACInARPFile(arpFile, "192.168.1.2"); err == nil {
		t.Errorf("a short line was read as %q", got)
	}
	if got, err := netguard.MACInARPFile(arpFile, "192.168.1"); err == nil {
		t.Errorf("a partial address matched %q", got)
	}
	if got, err := netguard.MACAfter("192.168.1.201 dev wlan0 lladdr", "lladdr"); err == nil {
		t.Errorf("an answer ending at the word was read as %q", got)
	}
}
