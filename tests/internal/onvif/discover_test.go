package onvif_test

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/onvif"
)

func responder(t *testing.T, replies ...string) *net.UDPAddr {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 65535)
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil || !strings.Contains(string(buf[:n]), "discovery/Probe") {
			return
		}
		for _, reply := range replies {
			_, _ = conn.WriteToUDP([]byte(reply), from)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr)
}

func TestProbeListsEachCameraOnce(t *testing.T) {
	match := `<d:ProbeMatches><d:ProbeMatch/></d:ProbeMatches>`
	target := responder(t, "noise", match, match)
	got, err := onvif.Probe(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, target, 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].String() != "127.0.0.1" {
		t.Fatalf("got %v, want one answer from 127.0.0.1", got)
	}
}

func TestProbeIgnoresOtherTraffic(t *testing.T) {
	target := responder(t, "hello", "<d:Hello/>")
	got, err := onvif.Probe(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, target, 300*time.Millisecond)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no answers", got, err)
	}
}

func TestProbeStopsWhenCancelled(t *testing.T) {
	target := responder(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := onvif.Probe(ctx, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, target, 10*time.Second)
	if err == nil {
		t.Errorf("a cancelled search reported no error and %v", got)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a cancelled search kept listening for %s", took)
	}
}

func TestProbeWaitsOnlyAsLongAsAsked(t *testing.T) {
	target := responder(t)
	start := time.Now()
	got, err := onvif.Probe(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, target, 200*time.Millisecond)
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want no answers and no error", got, err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a 200 millisecond search took %s", took)
	}
}

func TestLabelIsWhatTheCameraCallsItself(t *testing.T) {
	wrap := func(scopes string) string {
		return `<SOAP-ENV:Envelope><SOAP-ENV:Body><d:ProbeMatches><d:ProbeMatch><d:Types>dn:NetworkVideoTransmitter</d:Types><d:Scopes>` +
			scopes + `</d:Scopes><d:XAddrs>http://192.0.2.20:8000/onvif/device_service</d:XAddrs></d:ProbeMatch></d:ProbeMatches></SOAP-ENV:Body></SOAP-ENV:Envelope>`
	}
	for scopes, want := range map[string]string{
		"onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/name/IPC-2000 onvif://www.onvif.org/hardware/C20": "IPC-2000",
		"onvif://www.onvif.org/hardware/C20 onvif://www.onvif.org/name/Home_Cloud_Camera":                                 "Home_Cloud_Camera",
		"onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/hardware/IPC-HFW1230":                             "IPC-HFW1230",
		"onvif://www.onvif.org/name/Front%20Door%20Cam":                                                                   "Front Door Cam",
		"\n  onvif://www.onvif.org/name/Tapo\n  onvif://www.onvif.org/location/home  ":                                    "Tapo",
		"onvif://www.onvif.org/name/ onvif://www.onvif.org/hardware/C200":                                                 "C200",
		"onvif://www.onvif.org/name/%3Cscript%3Ealert(1)%3C%2Fscript%3E":                                                  "scriptalert(1)script",
		"onvif://www.onvif.org/name/a%0Ab%00c%22d":                                                                        "abcd",
		"onvif://www.onvif.org/name/" + strings.Repeat("x", 300):                                                          strings.Repeat("x", onvif.MaxLabel),
		"onvif://www.onvif.org/name/%zz":                                                                                  "zz",
		"onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/location/home":                                    "",
		"http://evil.example/name/Fake onvif://www.onvif.org.evil/name/Fake":                                              "",
		"": "",
	} {
		if got := onvif.Label(wrap(scopes)); got != want {
			t.Errorf("scopes %q: label %q, want %q", scopes, got, want)
		}
	}
	for _, answer := range []string{"", "ProbeMatch", "<d:Scopes>", "<Scopes></Scopes>", "<d:Scopes>onvif://www.onvif.org/name/"} {
		if got := onvif.Label(answer); got != "" {
			t.Errorf("answer %q: label %q, want none", answer, got)
		}
	}
}

func TestSearchRefusesAnAddressThisMachineDoesNotHave(t *testing.T) {
	if got, err := onvif.Search(context.Background(), net.IPv4(203, 0, 113, 77), nil, 100*time.Millisecond); err == nil {
		t.Errorf("a search from an address this machine does not have gave %v", got)
	}
}

// listener is a device that notes every question it is sent and answers each with reply, if it has one.
func listener(t *testing.T, reply string) (*net.UDPAddr, func() int) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	var asked atomic.Int32
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if !strings.Contains(string(buf[:n]), "NetworkVideoTransmitter") || strings.Contains(string(buf[:n]), "assword") {
				continue
			}
			asked.Add(1)
			if reply != "" {
				_, _ = conn.WriteToUDP([]byte(reply), from)
			}
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr), func() int { return int(asked.Load()) }
}

func TestAskPutsTheQuestionToEveryAddressAndSkipsOnesItCannotSendTo(t *testing.T) {
	camera, cameraAsked := listener(t, `<d:ProbeMatches><d:ProbeMatch><d:Scopes>onvif://www.onvif.org/name/Shed%20cam onvif://www.onvif.org/hardware/X1</d:Scopes></d:ProbeMatch></d:ProbeMatches>`)
	quiet, quietAsked := listener(t, "")
	other, otherAsked := listener(t, "hello, I am a printer")
	nowhere := &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: onvif.DiscoveryPort}
	start := time.Now()
	found, err := onvif.Ask(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, []*net.UDPAddr{nowhere, quiet, camera, other}, 400*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Address != "127.0.0.1" || found[0].Label != "Shed cam" {
		t.Errorf("found %+v, want the one camera, once, with its name", found)
	}
	if took := time.Since(start); took < 300*time.Millisecond || took > 2*time.Second {
		t.Errorf("the search took %v, want about the 400ms asked for", took)
	}
	for what, asked := range map[string]func() int{"the camera": cameraAsked, "the quiet device": quietAsked, "the other device": otherAsked} {
		if n := asked(); n != 2 {
			t.Errorf("%s was asked %d times, want twice, because one packet is easily lost", what, n)
		}
	}

	if _, err := onvif.Ask(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, []*net.UDPAddr{nowhere}, 100*time.Millisecond); err == nil {
		t.Error("a search that could not be sent anywhere was reported as done")
	}
	if _, err := onvif.Ask(context.Background(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, nil, 100*time.Millisecond); err == nil {
		t.Error("a search with nowhere to send to was reported as done")
	}
}

func TestAskStopsSendingWhenCancelled(t *testing.T) {
	quiet, asked := listener(t, "")
	var targets []*net.UDPAddr
	for i := 0; i < 2000; i++ {
		targets = append(targets, quiet)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := onvif.Ask(ctx, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, targets, 5*time.Second)
	if err == nil {
		t.Error("a cancelled search reported no error")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a cancelled search went on for %v", took)
	}
	time.Sleep(100 * time.Millisecond)
	before := asked()
	time.Sleep(200 * time.Millisecond)
	if after := asked(); after != before || after >= 2000 {
		t.Errorf("questions were still being sent after the search was cancelled (%d, then %d)", before, after)
	}
}
