package door_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"argus/internal/door"
)

// writeSettings writes a settings file with mode 600 holding the base settings changed by overrides; an
// override with an empty value removes the line.
func writeSettings(t *testing.T, stateDir string, overrides map[string]string) string {
	t.Helper()
	vals := map[string]string{
		"DOOR_TAILSCALE_HOSTNAME": "spare-door",
		"DOOR_STATE_DIR":          stateDir,
		"DOOR_ALLOWED_LOGINS":     "owner@example.com",
	}
	for k, v := range overrides {
		vals[k] = v
	}
	var b strings.Builder
	b.WriteString("# made-up settings for a test\n\n")
	for k, v := range vals {
		if v != "" {
			b.WriteString(k + "=" + v + "\n")
		}
	}
	path := filepath.Join(t.TempDir(), "door.env")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadSettingsDefaults(t *testing.T) {
	state := filepath.Join(t.TempDir(), "door-state")
	s, err := door.LoadSettings(writeSettings(t, state, nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.Hostname != "spare-door" || s.StateDir != state || !slices.Equal(s.AllowedLogins, []string{"owner@example.com"}) {
		t.Errorf("basic settings: %+v", s)
	}
	if s.Port != 2222 || s.Target != "127.0.0.1:8022" || s.LogFile != "" || s.LogMaxMB != 5 {
		t.Errorf("defaults: %+v", s)
	}
	if !slices.Equal(s.DNSServers, []string{"1.1.1.1", "8.8.8.8"}) {
		t.Errorf("default name-lookup servers: %v", s.DNSServers)
	}
}

func TestLoadSettingsEverythingSet(t *testing.T) {
	state := filepath.Join(t.TempDir(), "door-state")
	path := writeSettings(t, state+"/", map[string]string{
		"DOOR_ALLOWED_LOGINS": `" owner@example.com , partner@github,owner@example.com,, "`,
		"DOOR_PORT":           "22",
		"DOOR_TARGET":         "[::1]:2200",
		"DOOR_LOG_FILE":       "/made/up/door.log",
		"DOOR_LOG_MAX_MB":     "'2'",
		"DOOR_DNS_SERVERS":    "192.0.2.53, 2001:db8::53",
	})
	s, err := door.LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.AllowedLogins, []string{"owner@example.com", "partner@github"}) {
		t.Errorf("allowed sign-ins: %q", s.AllowedLogins)
	}
	if s.StateDir != state || s.Port != 22 || s.Target != "[::1]:2200" || s.LogFile != "/made/up/door.log" || s.LogMaxMB != 2 {
		t.Errorf("settings: %+v", s)
	}
	if !slices.Equal(s.DNSServers, []string{"192.0.2.53", "2001:db8::53"}) {
		t.Errorf("name-lookup servers: %v", s.DNSServers)
	}
}

func TestLoadSettingsRefusals(t *testing.T) {
	state := filepath.Join(t.TempDir(), "door-state")
	for name, tc := range map[string]struct {
		overrides map[string]string
		want      string
	}{
		"no name":                {map[string]string{"DOOR_TAILSCALE_HOSTNAME": ""}, "DOOR_TAILSCALE_HOSTNAME is missing"},
		"name with a dot":        {map[string]string{"DOOR_TAILSCALE_HOSTNAME": "door.example"}, "DOOR_TAILSCALE_HOSTNAME may hold only"},
		"name in capitals":       {map[string]string{"DOOR_TAILSCALE_HOSTNAME": "Door"}, "DOOR_TAILSCALE_HOSTNAME may hold only"},
		"no state folder":        {map[string]string{"DOOR_STATE_DIR": ""}, "DOOR_STATE_DIR is missing"},
		"relative state folder":  {map[string]string{"DOOR_STATE_DIR": "door-state"}, "DOOR_STATE_DIR must be a full path"},
		"empty allowed list":     {map[string]string{"DOOR_ALLOWED_LOGINS": ""}, "DOOR_ALLOWED_LOGINS is empty"},
		"only commas":            {map[string]string{"DOOR_ALLOWED_LOGINS": " , ,"}, "DOOR_ALLOWED_LOGINS is empty"},
		"wildcard":               {map[string]string{"DOOR_ALLOWED_LOGINS": "*@example.com"}, "is not a full Tailscale sign-in name"},
		"bare wildcard":          {map[string]string{"DOOR_ALLOWED_LOGINS": "owner@example.com,*"}, "is not a full Tailscale sign-in name"},
		"no provider":            {map[string]string{"DOOR_ALLOWED_LOGINS": "owner"}, "is not a full Tailscale sign-in name"},
		"nothing before the at":  {map[string]string{"DOOR_ALLOWED_LOGINS": "@example.com"}, "is not a full Tailscale sign-in name"},
		"space inside":           {map[string]string{"DOOR_ALLOWED_LOGINS": "owner @example.com"}, "is not a full Tailscale sign-in name"},
		"port zero":              {map[string]string{"DOOR_PORT": "0"}, "DOOR_PORT must be a port number"},
		"port too large":         {map[string]string{"DOOR_PORT": "70000"}, "DOOR_PORT must be a port number"},
		"port not a number":      {map[string]string{"DOOR_PORT": "ssh"}, "DOOR_PORT must be a port number"},
		"target on the network":  {map[string]string{"DOOR_TARGET": "192.0.2.10:22"}, "DOOR_TARGET must be an address on this machine"},
		"target everywhere":      {map[string]string{"DOOR_TARGET": "0.0.0.0:8022"}, "DOOR_TARGET must be an address on this machine"},
		"target by name":         {map[string]string{"DOOR_TARGET": "localhost:8022"}, "DOOR_TARGET must be an address on this machine"},
		"target without a port":  {map[string]string{"DOOR_TARGET": "127.0.0.1"}, "DOOR_TARGET must be an address on this machine"},
		"target with a bad port": {map[string]string{"DOOR_TARGET": "127.0.0.1:0"}, "DOOR_TARGET must be an address on this machine"},
		"relative log file":      {map[string]string{"DOOR_LOG_FILE": "door.log"}, "DOOR_LOG_FILE must be a full path"},
		"log size zero":          {map[string]string{"DOOR_LOG_MAX_MB": "0"}, "DOOR_LOG_MAX_MB must be a whole number"},
		"log size too large":     {map[string]string{"DOOR_LOG_MAX_MB": "5000"}, "DOOR_LOG_MAX_MB must be a whole number"},
		"bad name-lookup server": {map[string]string{"DOOR_DNS_SERVERS": "1.1.1.1,dns.example"}, "DOOR_DNS_SERVERS entry"},
		"a setting of the app":   {map[string]string{"CAMERA_PASSWORD": "made-up-value"}, "CAMERA_PASSWORD is not a setting of this helper"},
		"a misspelt setting":     {map[string]string{"DOOR_ALLOWED_LOGIN": "owner@example.com"}, "DOOR_ALLOWED_LOGIN is not a setting of this helper"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := door.LoadSettings(writeSettings(t, state, tc.overrides))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error holding %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "made-up-value") {
				t.Errorf("the error repeats a value from the file: %v", err)
			}
		})
	}
}

func TestLoadSettingsRefusesAFileOthersCanRead(t *testing.T) {
	state := filepath.Join(t.TempDir(), "door-state")
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o660} {
		path := writeSettings(t, state, nil)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		_, err := door.LoadSettings(path)
		if err == nil || !strings.Contains(err.Error(), "readable by other users; run: chmod 600") {
			t.Errorf("mode %o: got %v", mode, err)
		}
	}
	if _, err := door.LoadSettings(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Error("a missing settings file was accepted")
	}
	if _, err := door.LoadSettings(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not a plain file") {
		t.Errorf("a folder as settings file: %v", err)
	}
}

func TestLoadSettingsRefusesALineThatIsNotASetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "door.env")
	if err := os.WriteFile(path, []byte("# note\nDOOR_TAILSCALE_HOSTNAME=spare-door\nmade-up-secret-text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := door.LoadSettings(path)
	if err == nil || !strings.Contains(err.Error(), "line 3 is not written as NAME=value") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "made-up-secret-text") {
		t.Errorf("the error repeats the line: %v", err)
	}
}

func TestLoadSettingsRefusesAStateFolderSharedWithTheApp(t *testing.T) {
	for _, marker := range []string{"argus.lock", "homecam.lock", "devices.json", "events.jsonl", "engine.pid", "cloud-queue.json"} {
		app := filepath.Join(t.TempDir(), "app-state")
		if err := os.MkdirAll(filepath.Join(app, "tailscale"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(app, marker), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "looks-separate")
		if err := os.Symlink(app, link); err != nil {
			t.Fatal(err)
		}
		for name, dir := range map[string]string{
			"the same folder":             app,
			"the app's Tailscale folder":  filepath.Join(app, "tailscale"),
			"a new folder inside":         filepath.Join(app, "door", "state"),
			"a link to the app's folder":  link,
			"inside a link to the folder": filepath.Join(link, "door"),
			"written the long way round":  filepath.Join(app, "tailscale", "..", "..", "app-state", "door"),
		} {
			_, err := door.LoadSettings(writeSettings(t, dir, nil))
			if err == nil || !strings.Contains(err.Error(), "is the app's own state folder, or inside it") || !strings.Contains(err.Error(), marker) {
				t.Errorf("%s with %s: got %v", name, marker, err)
			}
		}
		beside := filepath.Join(filepath.Dir(app), "door-state")
		if _, err := door.LoadSettings(writeSettings(t, beside, nil)); err != nil {
			t.Errorf("a folder beside the app's (%s): %v", marker, err)
		}
	}
}

func TestTheExampleSettingsFileLoads(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "..", "..", "door.env.example"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "door.env")
	if err := os.WriteFile(path, example, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := door.LoadSettings(path)
	if err != nil {
		t.Fatalf("door.env.example does not load: %v", err)
	}
	if s.Hostname != "argus-door" || !slices.Equal(s.AllowedLogins, []string{"owner@example.com"}) || s.Port != door.DefaultPort ||
		s.Target != door.DefaultTarget || s.LogFile != "" || s.LogMaxMB != door.DefaultLogMaxMB {
		t.Errorf("door.env.example gives %+v", s)
	}
}

func TestAppStateNear(t *testing.T) {
	root := t.TempDir()
	if found := door.AppStateNear(filepath.Join(root, "not", "made", "yet")); found != "" {
		t.Errorf("a clean folder: found %s", found)
	}
	if err := os.WriteFile(filepath.Join(root, "argus.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	found := door.AppStateNear(filepath.Join(root, "not", "made", "yet"))
	if filepath.Base(found) != "argus.lock" {
		t.Errorf("a folder under the app's: found %q", found)
	}
}
