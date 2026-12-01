package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"argus/internal/config"
	"argus/internal/lockbox"
)

const base = `CAMERA_USERNAME=u
CAMERA_PASSWORD=p
RTSP_PORT=554
RTSP_PATH_HD=/hd
RTSP_PATH_SD=/sd
ONVIF_PORT=80
APP_STATE_DIR=/tmp/argus-test
CAMERA_1_IP=192.0.2.1
CAMERA_2_IP=192.0.2.2
`

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// listed loads a settings file that must be accepted, and returns what is wrong with its CAMERA_ lines.
func listed(t *testing.T, body string) error {
	t.Helper()
	cfg, err := config.Load(write(t, body))
	if err != nil {
		t.Fatalf("the settings file was refused outright, though a mistake in the CAMERA_ lines must not stop it loading: %v", err)
	}
	if cfg.CamerasProblem != nil && len(cfg.Cameras) != 0 {
		t.Errorf("CAMERA_ lines with a mistake still gave %d cameras", len(cfg.Cameras))
	}
	return cfg.CamerasProblem
}

func TestCameraHardwareAddress(t *testing.T) {
	cfg, err := config.Load(write(t, base+"CAMERA_1_MAC=02:00:5E:10:00:03\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Cameras[0].MAC; got != "02:00:5e:10:00:03" {
		t.Errorf("camera 1 hardware address = %q, want it lower case", got)
	}
	if got := cfg.Cameras[1].MAC; got != "" {
		t.Errorf("camera 2 hardware address = %q, want none", got)
	}

	if listed(t, base+"CAMERA_1_MAC=patio\n") == nil {
		t.Error("a hardware address that is not one was accepted")
	}
}

func TestMovingSwitch(t *testing.T) {
	for body, want := range map[string]bool{
		base:                         true,
		base + "PTZ_ENABLED=true\n":  true,
		base + "PTZ_ENABLED=false\n": false,
		base + "PTZ_ENABLED=0\n":     false,
	} {
		cfg, err := config.Load(write(t, body))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PTZEnabled != want {
			t.Errorf("PTZEnabled = %v, want %v for settings ending %q", cfg.PTZEnabled, want, body[len(base):])
		}
	}
	if _, err := config.Load(write(t, base+"PTZ_ENABLED=maybe\n")); err == nil {
		t.Error("PTZ_ENABLED=maybe was accepted")
	}
}

func TestOpenSettingsFileRefused(t *testing.T) {
	path := write(t, base)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err == nil {
		t.Error("a settings file other users can read was accepted")
	}
}

func TestLocalPageAndLogSettings(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"127.0.0.1:8080", "localhost:8080"}; !slices.Equal(cfg.LocalHosts, want) {
		t.Errorf("default local names = %v, want %v", cfg.LocalHosts, want)
	}
	if cfg.LogFile != "" || cfg.LogMaxMB != 5 {
		t.Errorf("default log = %q, %d MB; want standard error and 5 MB", cfg.LogFile, cfg.LogMaxMB)
	}

	cfg, err = config.Load(write(t, base+"APP_LOCAL_HOSTS= cams.home:80 ,,localhost:80\nLOG_FILE=/tmp/x.log\nLOG_MAX_MB=12\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cams.home:80", "localhost:80"}; !slices.Equal(cfg.LocalHosts, want) {
		t.Errorf("local names = %v, want %v", cfg.LocalHosts, want)
	}
	if cfg.LogFile != "/tmp/x.log" || cfg.LogMaxMB != 12 {
		t.Errorf("log = %q, %d MB", cfg.LogFile, cfg.LogMaxMB)
	}

	for _, bad := range []string{"0", "-3", "big", "1.5"} {
		if _, err := config.Load(write(t, base+"LOG_MAX_MB="+bad+"\n")); err == nil {
			t.Errorf("LOG_MAX_MB=%s was accepted", bad)
		}
	}
}

func TestRequiredSettings(t *testing.T) {
	if _, err := config.Load(write(t, base)); err != nil {
		t.Fatalf("complete settings were refused: %v", err)
	}
	for _, key := range []string{"CAMERA_USERNAME", "CAMERA_PASSWORD", "RTSP_PATH_HD", "RTSP_PATH_SD", "RTSP_PORT", "ONVIF_PORT"} {
		if _, err := config.Load(write(t, base+key+"=\n")); err == nil {
			t.Errorf("settings with %s empty were accepted", key)
		} else if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name the missing %s", err, key)
		}
	}
	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Error("a missing settings file was accepted")
	}
}

func TestPortNumbers(t *testing.T) {
	for _, key := range []string{"RTSP_PORT", "ONVIF_PORT"} {
		for value, ok := range map[string]bool{
			"1": true, "554": true, "65535": true,
			"0": false, "65536": false, "-80": false, "eighty": false, "80 ": true, "8 0": false,
		} {
			cfg, err := config.Load(write(t, base+key+"="+value+"\n"))
			if ok && err != nil {
				t.Errorf("%s=%q was refused: %v", key, value, err)
			}
			if !ok && err == nil {
				t.Errorf("%s=%q was accepted as port %d/%d", key, value, cfg.RTSPPort, cfg.ONVIFPort)
			}
		}
	}
}

func TestDNSServers(t *testing.T) {
	for _, tc := range []struct {
		extra string
		want  []string
	}{
		{"", []string{"1.1.1.1"}},
		{"HOME_GATEWAY_IP=192.168.1.201\n", []string{"192.168.1.201", "1.1.1.1"}},
		{"HOME_GATEWAY_IP=192.168.1.201\nDNS_SERVERS=9.9.9.9\n", []string{"9.9.9.9"}},
		{"DNS_SERVERS= 9.9.9.9 , ,2606:4700:4700::1111,\n", []string{"9.9.9.9", "2606:4700:4700::1111"}},
	} {
		cfg, err := config.Load(write(t, base+tc.extra))
		if err != nil {
			t.Errorf("settings %q: %v", tc.extra, err)
			continue
		}
		if !slices.Equal(cfg.DNSServers, tc.want) {
			t.Errorf("settings %q: name servers %v, want %v", tc.extra, cfg.DNSServers, tc.want)
		}
	}
	for _, bad := range []string{"router", "9.9.9.9,dns.example", "1.1.1.1:53", "300.1.1.1"} {
		if _, err := config.Load(write(t, base+"DNS_SERVERS="+bad+"\n")); err == nil {
			t.Errorf("DNS_SERVERS=%s was accepted", bad)
		}
	}
}

func TestCameraHardwareAddressShapes(t *testing.T) {
	for raw, want := range map[string]string{
		"02-00-5e-10-00-03": "02:00:5e:10:00:03",
		"0200.5e10.0003":    "02:00:5e:10:00:03",
		"02:00:5E:10:00:03": "02:00:5e:10:00:03",
	} {
		cfg, err := config.Load(write(t, base+"CAMERA_2_MAC="+raw+"\n"))
		if err != nil {
			t.Errorf("CAMERA_2_MAC=%s was refused: %v", raw, err)
			continue
		}
		if got := cfg.Cameras[1].MAC; got != want {
			t.Errorf("CAMERA_2_MAC=%s read as %q, want %q", raw, got, want)
		}
	}
	for _, bad := range []string{"02:00:5e:10:00", "02:00:5e:10:00:03:00:01", "02:00:5e:10:00:00:00:01", "zz:00:5e:10:00:03"} {
		if err := listed(t, base+"CAMERA_2_MAC="+bad+"\n"); err == nil {
			t.Errorf("CAMERA_2_MAC=%s was accepted", bad)
		} else if !strings.Contains(err.Error(), "CAMERA_2_MAC") {
			t.Errorf("error %q does not name CAMERA_2_MAC", err)
		}
	}
}

func TestCameraList(t *testing.T) {
	if err := listed(t, base+"CAMERA_4_IP=192.0.2.4\n"); err == nil || !strings.Contains(err.Error(), "CAMERA_3_IP is missing") {
		t.Errorf("a gap in the camera numbering: got %v, want a refusal naming the missing number", err)
	}
	cfg, err := config.Load(write(t, base+"CAMERA_1_NAME=\"Front door\"\nCAMERA_2_TUYA_ID=abc123\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Cameras) != 2 {
		t.Fatalf("got %d cameras, want 2", len(cfg.Cameras))
	}
	want := []config.Camera{
		{ID: "cam1", Name: "Front door", IP: "192.0.2.1"},
		{ID: "cam2", Name: "Camera 2", IP: "192.0.2.2", TuyaID: "abc123"},
	}
	for i, c := range cfg.Cameras {
		if c != want[i] {
			t.Errorf("camera %d = %+v, want %+v", i+1, c, want[i])
		}
	}

	if !cfg.CamerasListed {
		t.Error("a settings file with CAMERA_ lines is not reported as listing cameras")
	}

	if err := listed(t, base+"CAMERA_1_IP=\n"); err == nil || !strings.Contains(err.Error(), "CAMERA_1_IP is missing") {
		t.Errorf("a second camera with no first: got %v, want the missing first camera named", err)
	}
}

func TestCamerasAreOptional(t *testing.T) {
	none := strings.ReplaceAll(strings.ReplaceAll(base, "CAMERA_1_IP=192.0.2.1\n", ""), "CAMERA_2_IP=192.0.2.2\n", "")
	cfg, err := config.Load(write(t, none))
	if err != nil {
		t.Fatalf("a settings file that lists no cameras was refused: %v", err)
	}
	if len(cfg.Cameras) != 0 || cfg.CamerasListed || cfg.CamerasProblem != nil {
		t.Errorf("no CAMERA_ lines: %d cameras, listed %v, problem %v", len(cfg.Cameras), cfg.CamerasListed, cfg.CamerasProblem)
	}
	cfg, err = config.Load(write(t, none+"CAMERA_1_IP=\nCAMERA_1_NAME=\n"))
	if err != nil || cfg.CamerasListed || cfg.CamerasProblem != nil {
		t.Errorf("CAMERA_ lines left empty: %v, listed %v, problem %v", err, cfg.CamerasListed, cfg.CamerasProblem)
	}
	if err := listed(t, none+"CAMERA_2_NAME=Patio\n"); err == nil || !strings.Contains(err.Error(), "CAMERA_2") {
		t.Errorf("a camera name with no address: got %v, want it reported", err)
	}
	for _, key := range []string{"CAMERA_USERNAME", "CAMERA_PASSWORD", "RTSP_PATH_HD", "RTSP_PATH_SD"} {
		var kept []string
		for _, line := range strings.Split(none, "\n") {
			if !strings.HasPrefix(line, key+"=") {
				kept = append(kept, line)
			}
		}
		if _, err := config.Load(write(t, strings.Join(kept, "\n"))); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("without %s and without cameras: got %v, want it still required", key, err)
		}
	}
}

func TestSettingsFileSyntax(t *testing.T) {
	body := "# camera settings\n\n" + base +
		"  CAMERA_USERNAME = 'quoted user'  \n" +
		"CAMERA_PASSWORD=\"pa=ss#word\"\n" +
		"not a setting\n" +
		"TAILSCALE_HOSTNAME=\n"
	cfg, err := config.Load(write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Username != "quoted user" {
		t.Errorf("username = %q, want quotes and spaces trimmed", cfg.Username)
	}
	if cfg.Password != "pa=ss#word" {
		t.Error("a password holding = and # was not read whole")
	}
	if cfg.TailscaleName != "" {
		t.Errorf("TAILSCALE_HOSTNAME = %q, want empty", cfg.TailscaleName)
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("default listen address = %q, want 127.0.0.1:8080", cfg.Listen)
	}
	if cfg.StateDir != "/tmp/argus-test" {
		t.Errorf("state folder = %q, want the configured one", cfg.StateDir)
	}
}

func TestLogSettings(t *testing.T) {
	cfg, err := config.Load(write(t, base+"LOG_FILE=\"/var/log/home cams/argus.log\"\nLOG_MAX_MB=1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LogFile != "/var/log/home cams/argus.log" || cfg.LogMaxMB != 1 {
		t.Errorf("log = %q, %d MB; want the quoted path whole and 1 MB", cfg.LogFile, cfg.LogMaxMB)
	}
	cfg, err = config.Load(write(t, base+"LOG_MAX_MB=1024\n"))
	if err != nil || cfg.LogMaxMB != 1024 {
		t.Errorf("LOG_MAX_MB=1024: got %d, %v", cfg.LogMaxMB, err)
	}
	for _, bad := range []string{"0", "-1", "five", "5MB", "1e3", "0x10", "99999999999999999999"} {
		_, err := config.Load(write(t, base+"LOG_MAX_MB="+bad+"\n"))
		if err == nil {
			t.Errorf("LOG_MAX_MB=%s was accepted", bad)
		} else if !strings.Contains(err.Error(), "LOG_MAX_MB") {
			t.Errorf("LOG_MAX_MB=%s: error %q does not name the setting", bad, err)
		}
	}
}

func TestHugeLogLimitIsRefused(t *testing.T) {
	for _, huge := range []string{"8796093022208", "17592186044417", "9223372036854775807"} {
		if cfg, err := config.Load(write(t, base+"LOG_MAX_MB="+huge+"\n")); err == nil {
			t.Errorf("LOG_MAX_MB=%s was accepted as %d MB, which does not fit in bytes", huge, cfg.LogMaxMB)
		}
	}
}

func TestLocalHostNames(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"cams.home:80", []string{"cams.home:80"}},
		{"  cams.home:80 ,  localhost:80  ", []string{"cams.home:80", "localhost:80"}},
		{",cams.home:80,,", []string{"cams.home:80"}},
		{"cams.home:80,cams.home:80", []string{"cams.home:80", "cams.home:80"}},
		{" , , ", nil},
	} {
		cfg, err := config.Load(write(t, base+"APP_LOCAL_HOSTS="+tc.raw+"\n"))
		if err != nil {
			t.Errorf("APP_LOCAL_HOSTS=%q: %v", tc.raw, err)
			continue
		}
		if !slices.Equal(cfg.LocalHosts, tc.want) {
			t.Errorf("APP_LOCAL_HOSTS=%q: names %q, want %q", tc.raw, cfg.LocalHosts, tc.want)
		}
	}
}

func TestRouters(t *testing.T) {
	cfg, err := config.Load(write(t, base+"ROUTER_1_NAME=Garden router\nROUTER_1_IP=192.0.2.254\nROUTER_2_IP=192.0.2.253\nCAMERA_1_ROUTER=1\nCAMERA_2_ROUTER=2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routers) != 2 || cfg.Routers[0] != (config.Router{ID: "router1", Name: "Garden router", IP: "192.0.2.254"}) || cfg.Routers[1].Name != "Router 2" {
		t.Errorf("routers = %+v", cfg.Routers)
	}
	if cfg.Cameras[0].Router != "router1" || cfg.Cameras[1].Router != "router2" {
		t.Errorf("camera routers = %q, %q", cfg.Cameras[0].Router, cfg.Cameras[1].Router)
	}
	if cfg, _ := config.Load(write(t, base)); len(cfg.Routers) != 0 || cfg.Cameras[0].Router != "" {
		t.Errorf("no routers listed: %+v", cfg.Routers)
	}
	for name, extra := range map[string]string{
		"camera on a missing router": "CAMERA_1_ROUTER=3\n",
		"router number not a number": "ROUTER_1_IP=192.0.2.254\nCAMERA_1_ROUTER=first\n",
	} {
		if listed(t, base+extra) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := config.Load(write(t, base+"ROUTER_1_IP=garden\n")); err == nil {
		t.Error("router address not one was accepted")
	}
}

func TestAlertSettings(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Alerts.Sender != "log" || !slices.Equal(cfg.Alerts.Senders(), []string{"log"}) || cfg.EventsMaxMB != 5 {
		t.Errorf("defaults: sender %q, senders %v, events cap %d", cfg.Alerts.Sender, cfg.Alerts.Senders(), cfg.EventsMaxMB)
	}
	cfg, err = config.Load(write(t, base+"ALERT_SENDER=ntfy\nALERT_NTFY_URL=https://ntfy.example\nALERT_NTFY_TOPIC=t\nALERT_WEBHOOK_URL=https://hook.example/x\nEVENTS_MAX_MB=2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Alerts.Sender != "ntfy" || !slices.Equal(cfg.Alerts.Senders(), []string{"log", "ntfy", "webhook"}) || cfg.EventsMaxMB != 2 {
		t.Errorf("all set up: %+v, cap %d", cfg.Alerts, cfg.EventsMaxMB)
	}
	for name, extra := range map[string]string{
		"unknown sender":         "ALERT_SENDER=pigeon\n",
		"ntfy without a topic":   "ALERT_SENDER=ntfy\nALERT_NTFY_URL=https://ntfy.example\n",
		"webhook without an url": "ALERT_SENDER=webhook\n",
		"webhook not a web url":  "ALERT_WEBHOOK_URL=ftp://hook.example\n",
		"ntfy url with no host":  "ALERT_NTFY_URL=https://\n",
		"events cap zero":        "EVENTS_MAX_MB=0\n",
	} {
		if _, err := config.Load(write(t, base+extra)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSizeLimitsAreBounded(t *testing.T) {
	for key, max := range map[string]string{"LOG_MAX_MB": "1024", "EVENTS_MAX_MB": "50"} {
		if _, err := config.Load(write(t, base+key+"="+max+"\n")); err != nil {
			t.Errorf("%s=%s was refused: %v", key, max, err)
		}
		over := map[string]string{"LOG_MAX_MB": "1025", "EVENTS_MAX_MB": "51"}[key]
		_, err := config.Load(write(t, base+key+"="+over+"\n"))
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: got %v, want a refusal naming the key", key, over, err)
		}
	}
}

func TestBadLocalHostNamesAndRelativeLogFile(t *testing.T) {
	for _, bad := range []string{"cams.home", "cams.home:", ":8080", "cams.home:http", "cams.home:70000", "cams.home:8080,nope"} {
		_, err := config.Load(write(t, base+"APP_LOCAL_HOSTS="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "APP_LOCAL_HOSTS") {
			t.Errorf("APP_LOCAL_HOSTS=%s: got %v, want a refusal naming the key", bad, err)
		}
	}
	for _, bad := range []string{"argus.log", "logs/argus.log", "./argus.log", "~/argus.log"} {
		_, err := config.Load(write(t, base+"LOG_FILE="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "LOG_FILE") {
			t.Errorf("LOG_FILE=%s: got %v, want a refusal asking for a full path", bad, err)
		}
	}
}

func TestRouterListEdges(t *testing.T) {
	if _, err := config.Load(write(t, base+"ROUTER_1_IP=192.0.2.254\nROUTER_2_NAME=No address\nROUTER_3_IP=192.0.2.252\n")); err == nil || !strings.Contains(err.Error(), "ROUTER_2 has settings but no ROUTER_2_IP") {
		t.Errorf("a router name with no address: got %v, want a refusal saying so", err)
	}
	if _, err := config.Load(write(t, base+"ROUTER_2_IP=192.0.2.252\n")); err == nil || !strings.Contains(err.Error(), "ROUTER_1_IP is missing") {
		t.Errorf("ROUTER_2 with no ROUTER_1: got %v, want a refusal about the gap", err)
	}
	cfg, err := config.Load(write(t, base+"ROUTER_1_IP=192.0.2.254\nCAMERA_1_ROUTER=01\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routers) != 1 || cfg.Routers[0].ID != "router1" || cfg.Routers[0].Name != "Router 1" {
		t.Errorf("routers = %+v, want router 1 with the default name", cfg.Routers)
	}
	if cfg.Cameras[0].Router != "router1" || cfg.Cameras[1].Router != "" {
		t.Errorf("camera routers = %q, %q", cfg.Cameras[0].Router, cfg.Cameras[1].Router)
	}
	cfg, err = config.Load(write(t, base+"ROUTER_1_IP=2001:db8::1\nROUTER_1_NAME=\"Hall router\"\nCAMERA_2_ROUTER=1\n"))
	if err != nil {
		t.Fatalf("an IPv6 router was refused: %v", err)
	}
	if cfg.Routers[0] != (config.Router{ID: "router1", Name: "Hall router", IP: "2001:db8::1"}) || cfg.Cameras[1].Router != "router1" {
		t.Errorf("IPv6 router = %+v, camera 2 router %q", cfg.Routers[0], cfg.Cameras[1].Router)
	}
	for _, bad := range []string{"0", "-1", "2", "1.0", "router1", "one"} {
		err := listed(t, base+"ROUTER_1_IP=192.0.2.254\nCAMERA_1_ROUTER="+bad+"\n")
		if err == nil || !strings.Contains(err.Error(), "CAMERA_1_ROUTER") {
			t.Errorf("CAMERA_1_ROUTER=%s: got %v, want a refusal naming the key", bad, err)
		}
	}
	for _, bad := range []string{"192.0.2", "router.home", "192.0.2.254:80", "http://192.0.2.254"} {
		_, err := config.Load(write(t, base+"ROUTER_1_IP="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "ROUTER_1_IP") {
			t.Errorf("ROUTER_1_IP=%s: got %v, want a refusal naming the key", bad, err)
		}
	}
}

func TestEventsSizeLimit(t *testing.T) {
	for raw, want := range map[string]int{"": 5, "1": 1, "50": 50} {
		cfg, err := config.Load(write(t, base+"EVENTS_MAX_MB="+raw+"\n"))
		if err != nil || cfg.EventsMaxMB != want {
			t.Errorf("EVENTS_MAX_MB=%q: got %d, %v; want %d", raw, cfg.EventsMaxMB, err, want)
		}
	}
	for _, bad := range []string{"0", "-1", "51", "64", "1024", "99999999999999999999", "five", "2.5", "5MB", "0x10"} {
		_, err := config.Load(write(t, base+"EVENTS_MAX_MB="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "EVENTS_MAX_MB") {
			t.Errorf("EVENTS_MAX_MB=%s: got %v, want a refusal naming the key", bad, err)
		}
	}
}

func TestAlertSenderChoices(t *testing.T) {
	for _, tc := range []struct {
		extra  string
		sender string
		list   []string
	}{
		{"ALERT_SENDER=log\n", "log", []string{"log"}},
		{"ALERT_SENDER=webhook\nALERT_WEBHOOK_URL=https://hook.example/x\n", "webhook", []string{"log", "webhook"}},
		{"ALERT_WEBHOOK_URL=https://hook.example/x\n", "log", []string{"log", "webhook"}},
		{"ALERT_NTFY_URL=https://ntfy.example\nALERT_NTFY_TOPIC=t\nALERT_NTFY_TOKEN=tk\n", "log", []string{"log", "ntfy"}},
	} {
		cfg, err := config.Load(write(t, base+tc.extra))
		if err != nil {
			t.Errorf("%q: %v", tc.extra, err)
			continue
		}
		if cfg.Alerts.Sender != tc.sender || !slices.Equal(cfg.Alerts.Senders(), tc.list) {
			t.Errorf("%q: sender %q, senders %v; want %q, %v", tc.extra, cfg.Alerts.Sender, cfg.Alerts.Senders(), tc.sender, tc.list)
		}
	}
	for _, bad := range []string{"NTFY", "Log", "email", " webhook"} {
		if _, err := config.Load(write(t, base+"ALERT_SENDER="+bad+"\nALERT_WEBHOOK_URL=https://hook.example\nALERT_NTFY_URL=https://n.example\nALERT_NTFY_TOPIC=t\n")); err == nil && strings.TrimSpace(bad) != "webhook" {
			t.Errorf("ALERT_SENDER=%q was accepted", bad)
		}
	}
	for _, bad := range []string{"hook.example/x", "//hook.example/x", "file:///etc/passwd", "javascript:alert(1)", "https:///x", "https://exa mple.com/"} {
		if _, err := config.Load(write(t, base+"ALERT_WEBHOOK_URL="+bad+"\n")); err == nil {
			t.Errorf("ALERT_WEBHOOK_URL=%s was accepted", bad)
		}
	}
}

func TestAlertErrorsDoNotRepeatSecrets(t *testing.T) {
	const secret = "SECRET-PART-5150"
	for _, extra := range []string{
		"ALERT_WEBHOOK_URL=ftp://hook.example/" + secret + "\n",
		"ALERT_WEBHOOK_URL=https://hook.example/" + secret + "%zz\n",
		"ALERT_NTFY_URL=https://" + secret + "\x7f.example\nALERT_NTFY_TOPIC=t\n",
		"ALERT_NTFY_URL=ntfy://" + secret + "\nALERT_NTFY_TOPIC=t\n",
		"ALERT_SENDER=ntfy\nALERT_NTFY_TOKEN=" + secret + "\n",
		"ALERT_SENDER=webhook\nALERT_NTFY_TOKEN=" + secret + "\n",
	} {
		_, err := config.Load(write(t, base+extra))
		if err == nil {
			t.Errorf("%q was accepted", extra)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error repeats a secret value: %v", err)
		}
	}
}

func TestNtfyTopicThatCannotBeAnAddressIsRefused(t *testing.T) {
	for _, bad := range []string{"abc%zz", "my topic", "a/b", "a?b", "a#b", "../x"} {
		if _, err := config.Load(write(t, base+"ALERT_NTFY_URL=https://ntfy.example\nALERT_NTFY_TOPIC="+bad+"\n")); err == nil {
			t.Errorf("ALERT_NTFY_TOPIC=%q was accepted", bad)
		}
	}
}

func TestTimeZone(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil || cfg.Location != time.Local || cfg.TimeZone != "" {
		t.Errorf("no TIME_ZONE: %v, %v; want the system zone", cfg.Location, err)
	}
	cfg, err = config.Load(write(t, base+"TIME_ZONE=Europe/London\n"))
	if err != nil || cfg.Location.String() != "Europe/London" {
		t.Errorf("TIME_ZONE=Europe/London: %v, %v", cfg, err)
	}
	if _, err := config.Load(write(t, base+"TIME_ZONE=Mars/Olympus\n")); err == nil || !strings.Contains(err.Error(), "TIME_ZONE") {
		t.Errorf("an unknown zone: %v, want a refusal naming TIME_ZONE", err)
	}
}

func TestAlertAddressRules(t *testing.T) {
	for _, ok := range []string{"https://ntfy.example", "http://192.168.1.20:8080", "http://127.0.0.1", "http://localhost:9000", "http://10.0.0.5"} {
		if _, err := config.Load(write(t, base+"ALERT_WEBHOOK_URL="+ok+"\n")); err != nil {
			t.Errorf("%s was refused: %v", ok, err)
		}
	}
	for bad, want := range map[string]string{
		"http://hook.example":              "https://",
		"http://8.8.8.8":                   "https://",
		"https://user:pass@hook.example/x": "user name or password",
		"https://user@hook.example/x":      "user name or password",
	} {
		_, err := config.Load(write(t, base+"ALERT_WEBHOOK_URL="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want a refusal mentioning %q", bad, err, want)
		}
	}
	for extra, want := range map[string]string{
		"ALERT_NTFY_URL=https://ntfy.example\n": "ALERT_NTFY_TOPIC is empty",
		"ALERT_NTFY_TOPIC=t\n":                  "ALERT_NTFY_URL is empty",
		"ALERT_NTFY_TOKEN=x\n":                  "ALERT_NTFY_TOKEN is set",
	} {
		_, err := config.Load(write(t, base+extra))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", strings.TrimSpace(extra), err, want)
		}
	}
}

func TestLocalRole(t *testing.T) {
	for raw, want := range map[string]string{"": "admin", "admin": "admin", "viewer": "viewer", "pending": "pending"} {
		cfg, err := config.Load(write(t, base+"LOCAL_ROLE="+raw+"\n"))
		if err != nil || cfg.LocalRole != want {
			t.Errorf("LOCAL_ROLE=%q: %v, %v; want %s", raw, cfg, err, want)
		}
	}
	for _, bad := range []string{"blocked", "Admin", "owner", "superuser"} {
		if _, err := config.Load(write(t, base+"LOCAL_ROLE="+bad+"\n")); err == nil || !strings.Contains(err.Error(), "LOCAL_ROLE") {
			t.Errorf("LOCAL_ROLE=%s: %v, want a refusal", bad, err)
		}
	}
}

func TestZoneNameForThePage(t *testing.T) {
	cfg, err := config.Load(write(t, base+"TIME_ZONE=Europe/London\n"))
	if err != nil || cfg.ZoneName != "Europe/London" || cfg.ZoneGuessed {
		t.Errorf("with TIME_ZONE: %q guessed=%v %v", cfg.ZoneName, cfg.ZoneGuessed, err)
	}
	t.Setenv("TZ", "Europe/Lisbon")
	if name, ok := config.SystemZoneName(); !ok || name != "Europe/Lisbon" {
		t.Errorf("TZ=Europe/Lisbon: %q %v", name, ok)
	}
	cfg, err = config.Load(write(t, base))
	if err != nil || cfg.ZoneName != "Europe/Lisbon" {
		t.Errorf("system zone from TZ: %q, %v", cfg.ZoneName, err)
	}
	t.Setenv("TZ", ":America/Chicago")
	if name, _ := config.SystemZoneName(); name != "America/Chicago" {
		t.Errorf("TZ with a leading colon: %q", name)
	}
}

func TestRecordAudio(t *testing.T) {
	for raw, want := range map[string]bool{"": false, "off": false, "on": true} {
		cfg, err := config.Load(write(t, base+"RECORD_AUDIO="+raw+"\n"))
		if err != nil || cfg.RecordAudio != want {
			t.Errorf("RECORD_AUDIO=%q: %v %v", raw, cfg, err)
		}
	}
	if _, err := config.Load(write(t, base+"RECORD_AUDIO=yes\n")); err == nil || !strings.Contains(err.Error(), "RECORD_AUDIO") {
		t.Errorf("RECORD_AUDIO=yes: %v", err)
	}
}

func TestMaintenanceDoorSettings(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil || cfg.Maintenance.On || cfg.Maintenance.Port != 2222 || cfg.Maintenance.Target != "127.0.0.1:8022" {
		t.Errorf("defaults: %+v %v", cfg.Maintenance, err)
	}
	cfg, err = config.Load(write(t, base+"MAINTENANCE_SSH=on\nMAINTENANCE_SSH_PORT=2200\nMAINTENANCE_SSH_TARGET=[::1]:22\n"))
	if err != nil || !cfg.Maintenance.On || cfg.Maintenance.Port != 2200 || cfg.Maintenance.Target != "[::1]:22" {
		t.Errorf("set: %+v %v", cfg.Maintenance, err)
	}
	for extra, want := range map[string]string{
		"MAINTENANCE_SSH=yes\n":                   "MAINTENANCE_SSH",
		"MAINTENANCE_SSH_PORT=443\n":              "MAINTENANCE_SSH_PORT",
		"MAINTENANCE_SSH_PORT=70000\n":            "MAINTENANCE_SSH_PORT",
		"MAINTENANCE_SSH_TARGET=192.168.1.5:22\n": "MAINTENANCE_SSH_TARGET",
		"MAINTENANCE_SSH_TARGET=localhost:22\n":   "MAINTENANCE_SSH_TARGET",
		"MAINTENANCE_SSH_TARGET=127.0.0.1\n":      "MAINTENANCE_SSH_TARGET",
		"MAINTENANCE_SSH_TARGET=0.0.0.0:22\n":     "MAINTENANCE_SSH_TARGET",
	} {
		if _, err := config.Load(write(t, base+extra)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", strings.TrimSpace(extra), err)
		}
	}
}

func TestMaintenanceDoorEdges(t *testing.T) {
	cfg, err := config.Load(write(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Maintenance.On || cfg.Maintenance.Port != 2222 || cfg.Maintenance.Target != "127.0.0.1:8022" {
		t.Errorf("defaults = %+v, want off, port 2222, target 127.0.0.1:8022", cfg.Maintenance)
	}
	for _, ok := range []string{"127.0.0.1:22", "127.0.0.2:2200", "[::1]:22"} {
		if cfg, err := config.Load(write(t, base+"MAINTENANCE_SSH=on\nMAINTENANCE_SSH_TARGET="+ok+"\n")); err != nil || !cfg.Maintenance.On || cfg.Maintenance.Target != ok {
			t.Errorf("target %s: %+v, %v", ok, cfg, err)
		}
	}
	for _, bad := range []string{"localhost:8022", "0.0.0.0:8022", "[::]:22", "192.168.1.5:22", "198.51.100.1:22", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1", "127.0.0.1:ssh", ":8022", "ssh.example.com:22"} {
		_, err := config.Load(write(t, base+"MAINTENANCE_SSH=on\nMAINTENANCE_SSH_TARGET="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "MAINTENANCE_SSH_TARGET") {
			t.Errorf("target %s: %v, want a refusal naming the key", bad, err)
		}
	}
	for _, bad := range []string{"443", "0", "65536", "-1", "ssh", "22.5"} {
		_, err := config.Load(write(t, base+"MAINTENANCE_SSH=on\nMAINTENANCE_SSH_PORT="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "MAINTENANCE_SSH_PORT") {
			t.Errorf("port %s: %v, want a refusal naming the key", bad, err)
		}
	}
	for _, bad := range []string{"yes", "ON", "true", "1"} {
		if _, err := config.Load(write(t, base+"MAINTENANCE_SSH="+bad+"\n")); err == nil {
			t.Errorf("MAINTENANCE_SSH=%s was accepted", bad)
		}
	}
	if _, err := config.Load(write(t, base+"MAINTENANCE_SSH_TARGET=localhost:22\n")); err == nil {
		t.Error("a bad target is accepted while the door is off; it should still be refused")
	}
	if cfg, err := config.Load(write(t, base+"MAINTENANCE_SSH=on\nTAILSCALE_HOSTNAME=\n")); err != nil || !cfg.Maintenance.On {
		t.Errorf("on with remote access off: %+v, %v (the app keeps the door closed and says so; that part is not testable here)", cfg, err)
	}
}

func TestCloudEndpointMessagesAreItsOwn(t *testing.T) {
	keys := "CLOUD_BUCKET=b-1\nCLOUD_REGION=r\nCLOUD_ACCESS_KEY=a\nCLOUD_SECRET_KEY=s\n"
	for endpoint, want := range map[string]string{
		"https://user:pw@s3.example": "CLOUD_ACCESS_KEY and CLOUD_SECRET_KEY",
		"https://s3.example/?x=1":    "no path",
		"https://s3.example?":        "no path",
		"https://s3.example/b":       "no path",
	} {
		_, err := config.Load(write(t, base+keys+"CLOUD_ENDPOINT="+endpoint+"\n"))
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "ntfy") {
			t.Errorf("CLOUD_ENDPOINT=%s: %v, want a message about %q and none about ntfy", endpoint, err, want)
		}
	}
}

func plainWords(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, odd := range []string{"%!", "<nil>", "\n", "panic", "0x"} {
		if strings.Contains(err.Error(), odd) {
			t.Errorf("%s: the message is not plain words (%q in it): %s", what, odd, err)
		}
	}
}

func TestRemoteAccessNeedsTheHomeNetworkCheck(t *testing.T) {
	remote := "TAILSCALE_HOSTNAME=argus\n"
	for what, body := range map[string]string{
		"no router at all":          remote,
		"the router's address only": remote + "HOME_GATEWAY_IP=192.168.1.1\n",
		"the check said to be on":   remote + "HOME_NETWORK_CHECK=on\n",
	} {
		_, err := config.Load(write(t, base+body))
		if err == nil || err.Error() != config.NoHomeCheck {
			t.Errorf("%s: %v, want the refusal that says what to set", what, err)
		}
	}
	for _, need := range []string{"TAILSCALE_HOSTNAME", "HOME_GATEWAY_IP", "HOME_GATEWAY_MAC", "HOME_NETWORK_CHECK=off", "hardware address", "camera password"} {
		if !strings.Contains(config.NoHomeCheck, need) {
			t.Errorf("the refusal does not mention %s: %s", need, config.NoHomeCheck)
		}
	}
	plainWords(t, "the refusal", errors.New(config.NoHomeCheck))

	cfg, err := config.Load(write(t, base+remote+"HOME_NETWORK_CHECK=off\n"))
	if err != nil || !cfg.HomeCheckOff || cfg.TailscaleName != "argus" {
		t.Errorf("remote access with the check switched off on purpose: %+v, %v", cfg, err)
	}
	cfg, err = config.Load(write(t, base+remote+"HOME_NETWORK_CHECK=off\nHOME_GATEWAY_IP=192.168.1.1\n"))
	if err != nil || !cfg.HomeCheckOff || cfg.HomeGatewayIP != "192.168.1.1" {
		t.Errorf("the check switched off with the router's address kept for name lookups: %+v, %v", cfg, err)
	}
	cfg, err = config.Load(write(t, base+remote+"HOME_GATEWAY_IP=192.168.1.1\nHOME_GATEWAY_MAC=02:00:00:00:00:01\n"))
	if err != nil || cfg.HomeCheckOff || cfg.HomeGatewayMAC != "02:00:00:00:00:01" {
		t.Errorf("remote access with the home router named: %+v, %v", cfg, err)
	}
}

func TestWithoutRemoteAccessTheHomeNetworkCheckStaysOptional(t *testing.T) {
	for what, body := range map[string]string{
		"nothing set":               "",
		"remote access left empty":  "TAILSCALE_HOSTNAME=\n",
		"the router's address only": "HOME_GATEWAY_IP=192.168.1.1\n",
		"the check said to be on":   "HOME_NETWORK_CHECK=on\n",
	} {
		cfg, err := config.Load(write(t, base+body))
		if err != nil || cfg.HomeCheckOff {
			t.Errorf("%s: %+v, %v; the local test server must start as before", what, cfg, err)
		}
	}
	if cfg, err := config.Load(write(t, base+"HOME_NETWORK_CHECK=off\n")); err != nil || !cfg.HomeCheckOff {
		t.Errorf("the check switched off with remote access off: %+v, %v", cfg, err)
	}
	for _, bad := range []string{"no", "OFF", "false", "0", "yes"} {
		_, err := config.Load(write(t, base+"HOME_NETWORK_CHECK="+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), "HOME_NETWORK_CHECK must be on or off") {
			t.Errorf("HOME_NETWORK_CHECK=%s: %v", bad, err)
		}
	}
	_, err := config.Load(write(t, base+"HOME_NETWORK_CHECK=off\nHOME_GATEWAY_IP=192.168.1.1\nHOME_GATEWAY_MAC=02:00:00:00:00:01\n"))
	if err == nil || !strings.Contains(err.Error(), "HOME_NETWORK_CHECK=off") || !strings.Contains(err.Error(), "HOME_GATEWAY_MAC") || !strings.Contains(err.Error(), "remove one") {
		t.Errorf("the check both switched off and given a router: %v", err)
	}
	plainWords(t, "both", err)
}

const cloudKeys = "CLOUD_ENDPOINT=https://s3.example.com\nCLOUD_BUCKET=home-clips\nCLOUD_REGION=auto\nCLOUD_ACCESS_KEY=a\nCLOUD_SECRET_KEY=s\n"

func lockingKey(t *testing.T) (public, private string) {
	t.Helper()
	k, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err = k.Text()
	if err != nil {
		t.Fatal(err)
	}
	return k.Public().String(), private
}

func TestCloudUploadNeedsALockingKeyOrAPlainNo(t *testing.T) {
	public, _ := lockingKey(t)

	cfg, err := config.Load(write(t, base+cloudKeys))
	if err != nil {
		t.Fatalf("cloud settings with no locking key must still load, so that cloud test can run: %v", err)
	}
	check := cfg.Cloud.UploadCheck()
	if check == nil || check.Error() != config.NoLockKey {
		t.Errorf("cloud upload with no locking key: %v, want the refusal that says what to do", check)
	}
	for _, need := range []string{"CLOUD_ENCRYPT_PUBLIC_KEY", "argus cloud keygen -out", "not on the hub", "password manager", "CLOUD_ENCRYPT=off"} {
		if !strings.Contains(config.NoLockKey, need) {
			t.Errorf("the refusal does not mention %q: %s", need, config.NoLockKey)
		}
	}
	plainWords(t, "the refusal", check)

	cfg, err = config.Load(write(t, base+cloudKeys+"CLOUD_ENCRYPT_PUBLIC_KEY="+public+"\n"))
	if err != nil || cfg.Cloud.UploadCheck() != nil || cfg.Cloud.LockKey.String() != public || cfg.Cloud.Unlocked {
		t.Errorf("cloud upload with a locking key: %+v, %v, %v", cfg, err, cfg.Cloud.UploadCheck())
	}
	cfg, err = config.Load(write(t, base+cloudKeys+"CLOUD_ENCRYPT=on\nCLOUD_ENCRYPT_PUBLIC_KEY='"+public+"'\n"))
	if err != nil || cfg.Cloud.UploadCheck() != nil || cfg.Cloud.LockKey.IsZero() {
		t.Errorf("a quoted locking key with CLOUD_ENCRYPT=on: %v", err)
	}
	cfg, err = config.Load(write(t, base+cloudKeys+"CLOUD_ENCRYPT=off\n"))
	if err != nil || cfg.Cloud.UploadCheck() != nil || !cfg.Cloud.Unlocked || !cfg.Cloud.LockKey.IsZero() {
		t.Errorf("cloud upload with locking switched off on purpose: %+v, %v", cfg, err)
	}
	cfg, err = config.Load(write(t, base+cloudKeys+"CLOUD_ENCRYPT=on\n"))
	if err != nil || cfg.Cloud.UploadCheck() == nil {
		t.Errorf("CLOUD_ENCRYPT=on with no key must be refused by the app: %v", err)
	}

	cfg, err = config.Load(write(t, base))
	if err != nil || cfg.Cloud.UploadCheck() != nil || cfg.Cloud.On() {
		t.Errorf("no cloud settings at all: %v, %v", err, cfg.Cloud.UploadCheck())
	}
	cfg, err = config.Load(write(t, base+"CLOUD_ENCRYPT_PUBLIC_KEY="+public+"\n"))
	if err != nil || cfg.Cloud.On() || cfg.Cloud.UploadCheck() != nil || cfg.Cloud.LockKey.String() != public {
		t.Errorf("a locking key pasted in before the cloud settings: %v", err)
	}
}

func TestCloudLockingSettingsThatMakeNoSenseAreRefused(t *testing.T) {
	public, private := lockingKey(t)
	secret := strings.TrimPrefix(private, lockbox.PrivatePrefix)
	for what, tc := range map[string]struct{ body, want string }{
		"the unlocking key on the hub": {cloudKeys + "CLOUD_ENCRYPT_PUBLIC_KEY=" + private + "\n", "must never be on the hub"},
		"the unlocking key, no cloud":  {"CLOUD_ENCRYPT_PUBLIC_KEY=" + private + "\n", "must never be on the hub"},
		"half a key":                   {cloudKeys + "CLOUD_ENCRYPT_PUBLIC_KEY=" + public[:30] + "\n", "is not a locking key"},
		"some other text":              {cloudKeys + "CLOUD_ENCRYPT_PUBLIC_KEY=yes\n", "is not a locking key"},
		"a key and a no":               {cloudKeys + "CLOUD_ENCRYPT=off\nCLOUD_ENCRYPT_PUBLIC_KEY=" + public + "\n", "remove one of the two lines"},
		"neither on nor off":           {cloudKeys + "CLOUD_ENCRYPT=no\n", "CLOUD_ENCRYPT must be on or off"},
		"neither on nor off, no cloud": {"CLOUD_ENCRYPT=false\n", "CLOUD_ENCRYPT must be on or off"},
	} {
		_, err := config.Load(write(t, base+tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "CLOUD_ENCRYPT") {
			t.Errorf("%s: %v, want a refusal saying %q", what, err, tc.want)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), private) {
			t.Errorf("%s: the refusal repeats the unlocking key", what)
		}
		plainWords(t, what, err)
	}
}
