// Package door is the spare way in: a small helper, separate from the app, that joins Tailscale as a device of
// its own and passes connections from the owner's own Tailscale sign-in to the SSH server on this machine. It
// never looks inside a connection; the SSH server's own key check stays the real lock.
package door

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Defaults for settings left out of the settings file.
const (
	DefaultPort     = 2222
	DefaultTarget   = "127.0.0.1:8022"
	DefaultLogMaxMB = 5
	DefaultDNS      = "1.1.1.1,8.8.8.8"
	// MaxLogMegabytes is the largest size accepted for DOOR_LOG_MAX_MB.
	MaxLogMegabytes = 1024
)

// Settings is everything the helper reads from its own settings file.
type Settings struct {
	// Hostname is the helper's own name on Tailscale (DOOR_TAILSCALE_HOSTNAME).
	Hostname string
	// StateDir is the helper's own folder for its Tailscale keys (DOOR_STATE_DIR).
	StateDir string
	// AllowedLogins are the Tailscale sign-in names let through, matched exactly (DOOR_ALLOWED_LOGINS).
	AllowedLogins []string
	// Port is the port on the helper's Tailscale name (DOOR_PORT).
	Port int
	// Target is the SSH server on this machine, always a loopback address with a port (DOOR_TARGET).
	Target string
	// LogFile, when set, receives the log instead of standard error (DOOR_LOG_FILE, DOOR_LOG_MAX_MB).
	LogFile  string
	LogMaxMB int
	// DNSServers are used for name lookups only on systems with no resolver settings file (DOOR_DNS_SERVERS).
	DNSServers []string
}

var settingNames = []string{
	"DOOR_TAILSCALE_HOSTNAME", "DOOR_STATE_DIR", "DOOR_ALLOWED_LOGINS", "DOOR_PORT", "DOOR_TARGET",
	"DOOR_LOG_FILE", "DOOR_LOG_MAX_MB", "DOOR_DNS_SERVERS",
}

var hostnameForm = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// LoadSettings reads the helper's settings file at path. It refuses a file that other users on the machine can
// read, a setting it does not know, an empty allowed list, a target that is not on this machine, and a state
// folder shared with the app.
func LoadSettings(path string) (*Settings, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("settings file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("settings file %s is not a plain file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("settings file %s is readable by other users; run: chmod 600 %s", path, path)
	}
	vals, err := readSettings(path)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for key := range vals {
		if !slices.Contains(settingNames, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, fmt.Errorf("settings file: %s is not a setting of this helper; it has its own settings file, separate from the app's, and knows only: %s",
			unknown[0], strings.Join(settingNames, ", "))
	}

	s := &Settings{
		Hostname: vals["DOOR_TAILSCALE_HOSTNAME"],
		StateDir: vals["DOOR_STATE_DIR"],
		Port:     DefaultPort,
		Target:   DefaultTarget,
		LogFile:  vals["DOOR_LOG_FILE"],
		LogMaxMB: DefaultLogMaxMB,
	}
	if s.Hostname == "" {
		return nil, errors.New("settings file: DOOR_TAILSCALE_HOSTNAME is missing; give this helper a Tailscale name of its own, different from the app's")
	}
	if !hostnameForm.MatchString(s.Hostname) {
		return nil, fmt.Errorf("settings file: DOOR_TAILSCALE_HOSTNAME may hold only lower-case letters, digits and dashes (at most 63), not %q", s.Hostname)
	}
	if s.StateDir == "" {
		return nil, errors.New("settings file: DOOR_STATE_DIR is missing; give this helper a folder of its own for its Tailscale keys")
	}
	if !filepath.IsAbs(s.StateDir) {
		return nil, fmt.Errorf("settings file: DOOR_STATE_DIR must be a full path starting with /, not %q", s.StateDir)
	}
	s.StateDir = filepath.Clean(s.StateDir)
	if found := AppStateNear(s.StateDir); found != "" {
		return nil, fmt.Errorf("settings file: DOOR_STATE_DIR %s is the app's own state folder, or inside it (found %s); this helper must have a folder of its own, outside the app's",
			s.StateDir, found)
	}
	if s.AllowedLogins, err = logins(vals["DOOR_ALLOWED_LOGINS"]); err != nil {
		return nil, err
	}
	if raw := vals["DOOR_PORT"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("settings file: DOOR_PORT must be a port number from 1 to 65535, not %q", raw)
		}
		s.Port = n
	}
	if raw := vals["DOOR_TARGET"]; raw != "" {
		s.Target = raw
	}
	host, port, err := net.SplitHostPort(s.Target)
	ip := net.ParseIP(host)
	n, perr := strconv.Atoi(port)
	if err != nil || ip == nil || !ip.IsLoopback() || perr != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("settings file: DOOR_TARGET must be an address on this machine with a port, like 127.0.0.1:8022, not %q", s.Target)
	}
	if s.LogFile != "" && !filepath.IsAbs(s.LogFile) {
		return nil, fmt.Errorf("settings file: DOOR_LOG_FILE must be a full path starting with /, not %q", s.LogFile)
	}
	if raw := vals["DOOR_LOG_MAX_MB"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxLogMegabytes {
			return nil, fmt.Errorf("settings file: DOOR_LOG_MAX_MB must be a whole number of megabytes from 1 to %d, not %q", MaxLogMegabytes, raw)
		}
		s.LogMaxMB = n
	}
	dns := vals["DOOR_DNS_SERVERS"]
	if dns == "" {
		dns = DefaultDNS
	}
	for _, server := range strings.Split(dns, ",") {
		if server = strings.TrimSpace(server); server == "" {
			continue
		}
		if net.ParseIP(server) == nil {
			return nil, fmt.Errorf("settings file: DOOR_DNS_SERVERS entry %q is not an address", server)
		}
		s.DNSServers = append(s.DNSServers, server)
	}
	return s, nil
}

func logins(raw string) ([]string, error) {
	var out []string
	for _, login := range strings.Split(raw, ",") {
		if login = strings.TrimSpace(login); login == "" {
			continue
		}
		name, provider, ok := strings.Cut(login, "@")
		bad := !ok || name == "" || provider == "" || len(login) > 254 || strings.ContainsAny(login, "*?[]\\\"' \t")
		for _, r := range login {
			bad = bad || r < 0x21 || r == 0x7f
		}
		if bad {
			return nil, fmt.Errorf("settings file: DOOR_ALLOWED_LOGINS entry %q is not a full Tailscale sign-in name; write each one out exactly as the Tailscale admin page shows it, like owner@example.com (no wildcards)", login)
		}
		if !slices.Contains(out, login) {
			out = append(out, login)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("settings file: DOOR_ALLOWED_LOGINS is empty; list the Tailscale sign-in names that may use this helper, or nobody could and it would be pointless to run")
	}
	return out, nil
}

// appStateFiles are files the app keeps in its state folder; finding one marks a folder as the app's.
var appStateFiles = []string{"argus.lock", "homecam.lock", "devices.json", "events.jsonl", "engine.pid", "cloud-queue.json"}

// AppStateNear reports the app state file that shows dir is the app's state folder or lies inside it, or "" when
// there is none. Links in the path are followed first, so a link into the app's folder is caught too.
func AppStateNear(dir string) string {
	at := resolve(dir)
	for {
		for _, name := range appStateFiles {
			file := filepath.Join(at, name)
			if _, err := os.Lstat(file); err == nil {
				return file
			}
		}
		parent := filepath.Dir(at)
		if parent == at {
			return ""
		}
		at = parent
	}
}

// resolve follows links in the part of dir that exists and keeps the rest as written.
func resolve(dir string) string {
	dir = filepath.Clean(dir)
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Join(dir, rest)
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func readSettings(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("settings file: %w", err)
	}
	defer f.Close()

	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for number := 1; sc.Scan(); number++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("settings file: line %d is not written as NAME=value", number)
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		vals[strings.TrimSpace(key)] = val
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("settings file: %w", err)
	}
	return vals, nil
}
