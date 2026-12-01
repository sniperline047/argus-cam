package streams_test

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/streams"
)

func TestStreamSources(t *testing.T) {
	cfg := &config.Config{Username: "admin", Password: "p@ss/word", RTSPPort: 554, RTSPPathHD: "/hd", RTSPPathSD: "/sd"}
	got := streams.Sources(cfg, []config.Camera{{ID: "cam1", IP: "192.0.2.1"}, {ID: "cam2"}})
	want := []engine.Stream{
		{Name: "cam1_sd", URL: "rtsp://admin:p%40ss%2Fword@192.0.2.1:554/sd"},
		{Name: "cam1_hd", URL: "rtsp://admin:p%40ss%2Fword@192.0.2.1:554/hd"},
		{Name: "cam2_sd", URL: "rtsp://admin:p%40ss%2Fword@camera-unreachable.invalid:554/sd"},
		{Name: "cam2_hd", URL: "rtsp://admin:p%40ss%2Fword@camera-unreachable.invalid:554/hd"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("streams =\n%v\nwant\n%v", got, want)
	}
}

func TestStreamNames(t *testing.T) {
	if streams.SD("cam2") != "cam2_sd" || streams.HD("cam2") != "cam2_hd" {
		t.Errorf("names = %s, %s; want cam2_sd, cam2_hd", streams.SD("cam2"), streams.HD("cam2"))
	}
}

func TestSourcesKeepAwkwardCredentialsIntact(t *testing.T) {
	for _, cred := range []struct{ user, pass string }{
		{"admin", "a:b@c/d?e#f%g h"},
		{"user@home", "pässwörd"},
		{"admin", ""},
		{"ad:min", "x"},
	} {
		cfg := &config.Config{Username: cred.user, Password: cred.pass, RTSPPort: 8554, RTSPPathHD: "/stream1", RTSPPathSD: "/stream2"}
		got := streams.Sources(cfg, []config.Camera{{ID: "cam1", IP: "192.0.2.1"}})
		if len(got) != 2 {
			t.Fatalf("%d sources, want 2", len(got))
		}
		for _, s := range got {
			u, err := url.Parse(s.URL)
			if err != nil {
				t.Errorf("user %q: source %q is not a readable address: %v", cred.user, s.URL, err)
				continue
			}
			pass, _ := u.User.Password()
			if u.User.Username() != cred.user || pass != cred.pass {
				t.Errorf("user %q pass %q came back as %q %q", cred.user, cred.pass, u.User.Username(), pass)
			}
			if u.Hostname() != "192.0.2.1" || u.Port() != "8554" || u.Scheme != "rtsp" {
				t.Errorf("source %q points somewhere else", s.URL)
			}
		}
	}
}

func TestSourcesForIPv6AndOrder(t *testing.T) {
	cfg := &config.Config{Username: "u", Password: "p", RTSPPort: 554, RTSPPathHD: "/hd", RTSPPathSD: "/sd"}
	got := streams.Sources(cfg, []config.Camera{{ID: "cam2", IP: "2001:db8::45"}, {ID: "cam1", IP: "192.0.2.1"}})
	var names []string
	for _, s := range got {
		names = append(names, s.Name)
	}
	if !slices.Equal(names, []string{"cam2_sd", "cam2_hd", "cam1_sd", "cam1_hd"}) {
		t.Errorf("names = %v, want each camera's small then sharp stream, in the order given", names)
	}
	if got[0].URL != "rtsp://u:p@[2001:db8::45]:554/sd" {
		t.Errorf("IPv6 camera source = %q", got[0].URL)
	}
	if out := streams.Sources(cfg, nil); len(out) != 0 {
		t.Errorf("no cameras gave %v", out)
	}
	if !strings.HasSuffix(streams.UnreachableHost, ".invalid") {
		t.Errorf("the stand-in host %q is not under .invalid, so it might resolve", streams.UnreachableHost)
	}
}

func TestAddressHoldsNoSignIn(t *testing.T) {
	cfg := &config.Config{Username: "admin", Password: "p@ss/word", RTSPPort: 5543, RTSPPathHD: "/live/channel0", RTSPPathSD: "/live/channel1"}
	if got := streams.Address(cfg, "192.0.2.20", cfg.RTSPPathHD); got != "rtsp://192.0.2.20:5543/live/channel0" {
		t.Errorf("sharp stream address = %q", got)
	}
	got := streams.Address(cfg, "192.0.2.20", cfg.RTSPPathSD)
	if got != "rtsp://192.0.2.20:5543/live/channel1" || strings.Contains(got, "admin") || strings.Contains(got, "p%40ss") || strings.Contains(got, "@") {
		t.Errorf("small stream address = %q, want no sign-in in it", got)
	}
	for _, s := range streams.Sources(cfg, []config.Camera{{ID: "cam1", IP: "192.0.2.20"}}) {
		u, err := url.Parse(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		u.User = nil
		path := cfg.RTSPPathSD
		if s.Name == "cam1_hd" {
			path = cfg.RTSPPathHD
		}
		if u.String() != streams.Address(cfg, "192.0.2.20", path) {
			t.Errorf("%s: the address tested (%s) is not the one the video engine uses (%s)", s.Name, streams.Address(cfg, "192.0.2.20", path), u)
		}
	}
}
