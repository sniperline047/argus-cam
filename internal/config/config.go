// Package config loads the app's settings from the project .env file.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"argus/internal/lockbox"
)

// Camera is one camera. MAC is its factory-set network ID, lower case with colons; when set, the app follows the
// camera to whatever address it currently has.
// Router is the ID ("router<n>") of the router listed as ROUTER_n_* that the camera hangs off, or empty.
type Camera struct {
	ID     string
	Name   string
	IP     string
	MAC    string
	TuyaID string
	Router string
}

// Router is one router or access point the cameras hang off, listed as ROUTER_n_NAME and ROUTER_n_IP.
type Router struct {
	ID   string
	Name string
	IP   string
}

// Alert sender names accepted by ALERT_SENDER.
const (
	SenderLog     = "log"
	SenderNtfy    = "ntfy"
	SenderWebhook = "webhook"
)

// Alerts holds the alert sender settings. Sender is the default sender; the others are its connection details.
type Alerts struct {
	Sender     string
	NtfyURL    string
	NtfyTopic  string
	NtfyToken  string
	WebhookURL string
}

// Senders lists the senders that have the details they need, always starting with the log sender.
func (a Alerts) Senders() []string {
	out := []string{SenderLog}
	if a.NtfyURL != "" && a.NtfyTopic != "" {
		out = append(out, SenderNtfy)
	}
	if a.WebhookURL != "" {
		out = append(out, SenderWebhook)
	}
	return out
}

// Config holds every setting the app needs to reach the cameras and serve the page. PTZEnabled is false when
// PTZ_ENABLED=false, and then the app never asks a camera to pan or tilt. LocalHosts are the names the local page
// accepts when it listens on a unix socket. LogFile, when set, receives the log instead of standard error.
//
// Cameras holds the cameras listed as CAMERA_n_* in the settings file. They are optional and only a starting list:
// the app copies them into its own camera list (cameras.json in the state folder) on its first start and puts that
// list here from then on. CamerasListed says whether the file has any such line, and CamerasProblem what is wrong
// with them, which only matters while they still have to be copied.
type Config struct {
	Cameras        []Camera
	CamerasListed  bool
	CamerasProblem error
	Username       string
	Password       string
	RTSPPort       int
	RTSPPathHD     string
	RTSPPathSD     string
	ONVIFPort      int
	HomeGatewayIP  string
	HomeGatewayMAC string
	DNSServers     []string
	Listen         string
	Go2rtcBin      string
	StateDir       string
	TailscaleName  string
	PTZEnabled     bool
	LocalHosts     []string
	LogFile        string
	LogMaxMB       int
	Routers        []Router
	Alerts         Alerts
	EventsMaxMB    int
	// TimeZone is TIME_ZONE as written (empty for the system's zone); Location is that zone, used for every
	// local time the app shows or files by: days, quiet hours, recording folder names.
	TimeZone string
	Location *time.Location
	// ZoneName is the IANA name of Location reported to the page: TIME_ZONE, else the system zone's name. When the
	// system zone has no usable name it is "UTC", Location is UTC too, and ZoneGuessed is set so the app can say so.
	ZoneName    string
	ZoneGuessed bool
	// LocalRole is what the page on this computer may do: admin (the default), viewer or pending.
	LocalRole string
	// Maintenance is the SSH door over Tailscale for admin devices; off by default.
	Maintenance Maintenance
	// RecordStream is "sd" or "hd": which of each camera's streams is recorded. RecordMaxBytes caps recordings.
	RecordStream   string
	RecordAudio    bool
	RecordMaxBytes int64
	Cloud          Cloud
	// HomeCheckOff is set by HOME_NETWORK_CHECK=off: the owner chose to run without the home-network check.
	HomeCheckOff bool
}

// Maintenance holds the maintenance-door settings: On, the Tailscale port it listens on, and the local SSH server
// it forwards to, which is always a loopback address.
type Maintenance struct {
	On     bool
	Port   int
	Target string
}

func maintenance(vals map[string]string) (Maintenance, error) {
	m := Maintenance{Port: 2222, Target: "127.0.0.1:8022"}
	switch vals["MAINTENANCE_SSH"] {
	case "", "off":
	case "on":
		m.On = true
	default:
		return Maintenance{}, fmt.Errorf("settings file: MAINTENANCE_SSH must be on or off, not %q", vals["MAINTENANCE_SSH"])
	}
	if raw := vals["MAINTENANCE_SSH_PORT"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 || n == 443 {
			return Maintenance{}, fmt.Errorf("settings file: MAINTENANCE_SSH_PORT must be a port number other than 443, not %q", raw)
		}
		m.Port = n
	}
	if raw := vals["MAINTENANCE_SSH_TARGET"]; raw != "" {
		m.Target = raw
	}
	host, port, err := net.SplitHostPort(m.Target)
	ip := net.ParseIP(host)
	n, perr := strconv.Atoi(port)
	if err != nil || ip == nil || !ip.IsLoopback() || perr != nil || n < 1 || n > 65535 {
		return Maintenance{}, fmt.Errorf("settings file: MAINTENANCE_SSH_TARGET must be an address on this machine with a port, like 127.0.0.1:8022, not %q", m.Target)
	}
	return m, nil
}

// Cloud holds the S3-compatible storage settings. With Endpoint empty, cloud upload is off. LockKey is
// CLOUD_ENCRYPT_PUBLIC_KEY, the owner's locking key that every clip is locked with before it is uploaded; Unlocked is
// set by CLOUD_ENCRYPT=off, the owner's choice to upload clips as they are.
type Cloud struct {
	Endpoint  string
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
	Prefix    string
	LockKey   lockbox.PublicKey
	Unlocked  bool
}

// On reports whether cloud upload is set up.
func (c Cloud) On() bool { return c.Endpoint != "" }

// NoLockKey is what the app says when cloud upload is set up with neither a locking key nor CLOUD_ENCRYPT=off.
const NoLockKey = "settings file: cloud upload is set up but CLOUD_ENCRYPT_PUBLIC_KEY is empty, so clips would be stored where the storage company could watch them. " +
	"On your own computer, not on the hub, run: argus cloud keygen -out argus-unlocking-key.txt " +
	"Then paste the CLOUD_ENCRYPT_PUBLIC_KEY line it prints into this settings file, and keep the unlocking key it wrote in your password manager. " +
	"To upload clips without locking them on purpose, add the line CLOUD_ENCRYPT=off instead"

// UploadCheck refuses settings under which clips would leave the hub unlocked without the owner having asked for
// that: cloud upload set up, no locking key, and no CLOUD_ENCRYPT=off. Load accepts such a file so that "cloud test"
// can still check the storage settings; the app itself does not start with it.
func (c Cloud) UploadCheck() error {
	if c.On() && c.LockKey.IsZero() && !c.Unlocked {
		return errors.New(NoLockKey)
	}
	return nil
}

// NoHomeCheck is what the app says when remote access is on and the home router's hardware address is missing.
const NoHomeCheck = "settings file: remote access is on (TAILSCALE_HOSTNAME is set) but HOME_GATEWAY_MAC is empty, so the app cannot tell whether it is on the home network before it uses the camera password. " +
	"Set HOME_GATEWAY_IP to the home router's address (for example 192.168.1.1) and HOME_GATEWAY_MAC to the router's hardware address " +
	"(six pairs such as 02:00:00:00:00:01, printed on the router's label or shown on its status page). " +
	"To run without the home-network check on purpose, add the line HOME_NETWORK_CHECK=off instead"

// homeCheck reads HOME_NETWORK_CHECK and refuses remote access without a home router to check against, unless the
// owner switched the check off in so many words.
func homeCheck(vals map[string]string, cfg *Config) error {
	switch vals["HOME_NETWORK_CHECK"] {
	case "", "on":
	case "off":
		cfg.HomeCheckOff = true
	default:
		return fmt.Errorf("settings file: HOME_NETWORK_CHECK must be on or off, not %q", vals["HOME_NETWORK_CHECK"])
	}
	switch {
	case cfg.HomeCheckOff && cfg.HomeGatewayMAC != "":
		return errors.New("settings file: HOME_NETWORK_CHECK=off switches the home-network check off, but HOME_GATEWAY_MAC is set, which switches it on; remove one of the two lines")
	case cfg.TailscaleName != "" && cfg.HomeGatewayMAC == "" && !cfg.HomeCheckOff:
		return errors.New(NoHomeCheck)
	}
	return nil
}

// Load reads the settings file at path. It refuses a file that other users on the machine can read.
func Load(path string) (*Config, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("settings file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("settings file %s is readable by other users; run: chmod 600 %s", path, path)
	}
	vals, err := readEnv(path)
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		Username:       vals["CAMERA_USERNAME"],
		Password:       vals["CAMERA_PASSWORD"],
		RTSPPathHD:     vals["RTSP_PATH_HD"],
		RTSPPathSD:     vals["RTSP_PATH_SD"],
		HomeGatewayIP:  vals["HOME_GATEWAY_IP"],
		HomeGatewayMAC: vals["HOME_GATEWAY_MAC"],
		Listen:         vals["APP_LISTEN"],
		Go2rtcBin:      vals["GO2RTC_BIN"],
		StateDir:       vals["APP_STATE_DIR"],
		TailscaleName:  vals["TAILSCALE_HOSTNAME"],
		LogFile:        vals["LOG_FILE"],
	}
	if cfg.StateDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("APP_STATE_DIR is not set and no default folder is available: %w", err)
		}
		cfg.StateDir = filepath.Join(base, "argus")
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8080"
	}
	if err := homeCheck(vals, cfg); err != nil {
		return nil, err
	}
	dns := vals["DNS_SERVERS"]
	if dns == "" {
		dns = cfg.HomeGatewayIP + ",1.1.1.1"
	}
	for _, server := range strings.Split(dns, ",") {
		server = strings.TrimSpace(server)
		if server == "" {
			continue
		}
		if net.ParseIP(server) == nil {
			return nil, fmt.Errorf("settings file: DNS_SERVERS entry %q is not an address", server)
		}
		cfg.DNSServers = append(cfg.DNSServers, server)
	}
	if cfg.RTSPPort, err = port(vals, "RTSP_PORT"); err != nil {
		return nil, err
	}
	if cfg.ONVIFPort, err = port(vals, "ONVIF_PORT"); err != nil {
		return nil, err
	}
	local := vals["APP_LOCAL_HOSTS"]
	if local == "" {
		local = "127.0.0.1:8080,localhost:8080"
	}
	for _, host := range strings.Split(local, ",") {
		if host = strings.TrimSpace(host); host == "" {
			continue
		}
		name, port, err := net.SplitHostPort(host)
		if n, perr := strconv.Atoi(port); err != nil || name == "" || perr != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("settings file: APP_LOCAL_HOSTS entry %q must be a name and port, like localhost:8080", host)
		}
		cfg.LocalHosts = append(cfg.LocalHosts, host)
	}
	if cfg.LogFile != "" && !filepath.IsAbs(cfg.LogFile) {
		return nil, fmt.Errorf("settings file: LOG_FILE must be a full path starting with /, not %q", cfg.LogFile)
	}
	if cfg.LogMaxMB, err = megabytes(vals, "LOG_MAX_MB", 5, MaxMegabytes); err != nil {
		return nil, err
	}
	cfg.PTZEnabled = true
	if raw := vals["PTZ_ENABLED"]; raw != "" {
		if cfg.PTZEnabled, err = strconv.ParseBool(raw); err != nil {
			return nil, fmt.Errorf("settings file: PTZ_ENABLED must be true or false, not %q", raw)
		}
	}
	if cfg.EventsMaxMB, err = megabytes(vals, "EVENTS_MAX_MB", 5, MaxEventsMegabytes); err != nil {
		return nil, err
	}
	if cfg.Alerts, err = alerts(vals); err != nil {
		return nil, err
	}
	for n := 1; ; n++ {
		ip := vals[fmt.Sprintf("ROUTER_%d_IP", n)]
		if ip == "" {
			break
		}
		if net.ParseIP(ip) == nil {
			return nil, fmt.Errorf("settings file: ROUTER_%d_IP %q is not an address", n, ip)
		}
		name := vals[fmt.Sprintf("ROUTER_%d_NAME", n)]
		if name == "" {
			name = fmt.Sprintf("Router %d", n)
		}
		cfg.Routers = append(cfg.Routers, Router{ID: fmt.Sprintf("router%d", n), Name: name, IP: ip})
	}
	if cfg.RecordStream = vals["RECORD_STREAM"]; cfg.RecordStream == "" {
		cfg.RecordStream = "sd"
	}
	if cfg.RecordStream != "sd" && cfg.RecordStream != "hd" {
		return nil, fmt.Errorf("settings file: RECORD_STREAM must be sd or hd, not %q", cfg.RecordStream)
	}
	switch vals["RECORD_AUDIO"] {
	case "", "off":
	case "on":
		cfg.RecordAudio = true
	default:
		return nil, fmt.Errorf("settings file: RECORD_AUDIO must be on or off, not %q", vals["RECORD_AUDIO"])
	}
	cfg.RecordMaxBytes = 20 << 30
	if raw := vals["RECORD_MAX_GB"]; raw != "" {
		gb, err := strconv.ParseFloat(raw, 64)
		if err != nil || gb < 0.001 || gb > 100000 {
			return nil, fmt.Errorf("settings file: RECORD_MAX_GB must be a number of gigabytes from 0.001 to 100000, not %q", raw)
		}
		cfg.RecordMaxBytes = int64(gb * (1 << 30))
	}
	if cfg.Cloud, err = cloud(vals); err != nil {
		return nil, err
	}
	if cfg.Maintenance, err = maintenance(vals); err != nil {
		return nil, err
	}
	if err := gaps(vals, "ROUTER", len(cfg.Routers)); err != nil {
		return nil, err
	}
	cfg.Location, cfg.TimeZone = time.Local, vals["TIME_ZONE"]
	if cfg.TimeZone != "" {
		if cfg.Location, err = time.LoadLocation(cfg.TimeZone); err != nil {
			return nil, fmt.Errorf("settings file: TIME_ZONE %q is not a known time zone name, such as Europe/London or America/New_York", cfg.TimeZone)
		}
		cfg.ZoneName = cfg.TimeZone
	} else if name, ok := SystemZoneName(); ok {
		cfg.ZoneName = name
	} else {
		cfg.ZoneName, cfg.Location, cfg.ZoneGuessed = "UTC", time.UTC, true
	}
	switch cfg.LocalRole = vals["LOCAL_ROLE"]; cfg.LocalRole {
	case "":
		cfg.LocalRole = "admin"
	case "admin", "viewer", "pending":
	default:
		return nil, fmt.Errorf("settings file: LOCAL_ROLE must be admin, viewer or pending, not %q", cfg.LocalRole)
	}
	for _, key := range []string{"CAMERA_USERNAME", "CAMERA_PASSWORD", "RTSP_PATH_HD", "RTSP_PATH_SD"} {
		if vals[key] == "" {
			return nil, fmt.Errorf("settings file: %s is missing", key)
		}
	}

	cfg.Cameras, cfg.CamerasProblem = listedCameras(vals, cfg.Routers)
	for key, val := range vals {
		if m := numbered.FindStringSubmatch(key); m != nil && m[1] == "CAMERA" && val != "" {
			cfg.CamerasListed = true
		}
	}
	return cfg, nil
}

// MaxMegabytes is the largest size accepted for LOG_MAX_MB; MaxEventsMegabytes the largest for EVENTS_MAX_MB.
const (
	MaxMegabytes       = 1024
	MaxEventsMegabytes = 50
)

// listedCameras reads the CAMERA_n_* lines. They are only a starting list: the app copies them into its own camera
// list the first time it starts and does not read them again.
func listedCameras(vals map[string]string, routers []Router) ([]Camera, error) {
	var out []Camera
	for n := 1; ; n++ {
		ip := vals[fmt.Sprintf("CAMERA_%d_IP", n)]
		if ip == "" {
			break
		}
		name := vals[fmt.Sprintf("CAMERA_%d_NAME", n)]
		if name == "" {
			name = fmt.Sprintf("Camera %d", n)
		}
		mac := ""
		if raw := vals[fmt.Sprintf("CAMERA_%d_MAC", n)]; raw != "" {
			hw, err := net.ParseMAC(raw)
			if err != nil || len(hw) != 6 {
				return nil, fmt.Errorf("settings file: CAMERA_%d_MAC %q is not a hardware address", n, raw)
			}
			mac = hw.String()
		}
		router := ""
		if raw := vals[fmt.Sprintf("CAMERA_%d_ROUTER", n)]; raw != "" {
			r, err := strconv.Atoi(raw)
			if err != nil || r < 1 || r > len(routers) {
				return nil, fmt.Errorf("settings file: CAMERA_%d_ROUTER is %q, but there is no ROUTER_%s_IP", n, raw, raw)
			}
			router = routers[r-1].ID
		}
		out = append(out, Camera{
			ID:     fmt.Sprintf("cam%d", n),
			Name:   name,
			IP:     ip,
			MAC:    mac,
			TuyaID: vals[fmt.Sprintf("CAMERA_%d_TUYA_ID", n)],
			Router: router,
		})
	}
	if err := gaps(vals, "CAMERA", len(out)); err != nil {
		return nil, err
	}
	return out, nil
}

func megabytes(vals map[string]string, key string, def, max int) (int, error) {
	raw := vals[key]
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max {
		return 0, fmt.Errorf("settings file: %s must be a whole number of megabytes from 1 to %d, not %q", key, max, raw)
	}
	return n, nil
}

var ntfyTopic = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var numbered = regexp.MustCompile(`^(CAMERA|ROUTER)_(\d+)_([A-Z_]+)$`)

// gaps refuses numbered keys past the end of a list, which happen when the numbering skips a number or an entry
// has no address, so nothing is silently ignored.
func gaps(vals map[string]string, kind string, count int) error {
	var bad []int
	for key, val := range vals {
		m := numbered.FindStringSubmatch(key)
		if m == nil || m[1] != kind || val == "" {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if n > count {
			bad = append(bad, n)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	slices.Sort(bad)
	n := bad[0]
	if vals[fmt.Sprintf("%s_%d_IP", kind, n)] == "" {
		return fmt.Errorf("settings file: %s_%d has settings but no %s_%d_IP", kind, n, kind, n)
	}
	return fmt.Errorf("settings file: %s_%d_IP is set, but %s_%d_IP is missing; number them 1, 2, 3 with no gaps", kind, n, kind, count+1)
}

// SystemZoneName finds the IANA name of the system's time zone: the TZ variable if it names a zone, else the
// target of /etc/localtime. It reports false when neither gives a name that loads.
func SystemZoneName() (string, bool) {
	candidates := []string{strings.TrimPrefix(os.Getenv("TZ"), ":")}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(target, "zoneinfo/"); i >= 0 {
			candidates = append(candidates, target[i+len("zoneinfo/"):])
		}
	}
	for _, name := range candidates {
		if name == "" || name == "Local" || strings.HasPrefix(name, "/") {
			continue
		}
		if _, err := time.LoadLocation(name); err == nil {
			return name, true
		}
	}
	return "", false
}

func cloud(vals map[string]string) (Cloud, error) {
	c := Cloud{
		Endpoint:  vals["CLOUD_ENDPOINT"],
		Bucket:    vals["CLOUD_BUCKET"],
		Region:    vals["CLOUD_REGION"],
		AccessKey: vals["CLOUD_ACCESS_KEY"],
		SecretKey: vals["CLOUD_SECRET_KEY"],
		Prefix:    strings.Trim(vals["CLOUD_PREFIX"], "/"),
	}
	switch vals["CLOUD_ENCRYPT"] {
	case "", "on":
	case "off":
		c.Unlocked = true
	default:
		return Cloud{}, fmt.Errorf("settings file: CLOUD_ENCRYPT must be on or off, not %q", vals["CLOUD_ENCRYPT"])
	}
	if raw := vals["CLOUD_ENCRYPT_PUBLIC_KEY"]; raw != "" {
		key, err := lockbox.ParsePublicKey(raw)
		switch {
		case errors.Is(err, lockbox.ErrPrivateGiven):
			return Cloud{}, errors.New("settings file: CLOUD_ENCRYPT_PUBLIC_KEY holds the unlocking key. That key must never be on the hub: take it out of this file, and put in the line starting CLOUD_ENCRYPT_PUBLIC_KEY= that argus cloud keygen printed")
		case err != nil:
			return Cloud{}, errors.New("settings file: CLOUD_ENCRYPT_PUBLIC_KEY is not a locking key; paste the whole line that argus cloud keygen printed (it starts CLOUD_ENCRYPT_PUBLIC_KEY=" + lockbox.PublicPrefix + ")")
		case c.Unlocked:
			return Cloud{}, errors.New("settings file: CLOUD_ENCRYPT=off asks for clips to be uploaded unlocked, but CLOUD_ENCRYPT_PUBLIC_KEY is set, which locks them; remove one of the two lines")
		}
		c.LockKey = key
	}
	keys := map[string]string{"CLOUD_ENDPOINT": c.Endpoint, "CLOUD_BUCKET": c.Bucket, "CLOUD_REGION": c.Region,
		"CLOUD_ACCESS_KEY": c.AccessKey, "CLOUD_SECRET_KEY": c.SecretKey}
	var set, empty []string
	for k, v := range keys {
		if v == "" {
			empty = append(empty, k)
		} else {
			set = append(set, k)
		}
	}
	if len(set) == 0 {
		if c.Prefix != "" {
			return Cloud{}, errors.New("settings file: CLOUD_PREFIX is set but the other CLOUD_ keys are empty")
		}
		return Cloud{LockKey: c.LockKey, Unlocked: c.Unlocked}, nil
	}
	if len(empty) > 0 {
		slices.Sort(empty)
		return Cloud{}, fmt.Errorf("settings file: cloud upload needs every CLOUD_ key; these are empty: %s", strings.Join(empty, ", "))
	}
	if err := webAddress("CLOUD_ENDPOINT", c.Endpoint); err != nil {
		return Cloud{}, err
	}
	if u, _ := url.Parse(c.Endpoint); u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(c.Endpoint, "?") {
		return Cloud{}, errors.New("settings file: CLOUD_ENDPOINT must be only the address of the storage service, with no path; put the bucket name in CLOUD_BUCKET")
	}
	if !bucketName.MatchString(c.Bucket) {
		return Cloud{}, errors.New("settings file: CLOUD_BUCKET may hold only lower-case letters, digits, dots and dashes (3 to 63)")
	}
	return c, nil
}

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// webAddress checks an alert address: https, or http only for this machine or a home-network address, and no
// user name or password in it.
func webAddress(key, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("settings file: %s must be a web address starting with https://", key)
	}
	if u.User != nil {
		switch {
		case strings.HasPrefix(key, "ALERT_NTFY"):
			return fmt.Errorf("settings file: %s must not hold a user name or password; put the ntfy access token in ALERT_NTFY_TOKEN", key)
		case strings.HasPrefix(key, "CLOUD_"):
			return fmt.Errorf("settings file: %s must not hold a user name or password; put the keys in CLOUD_ACCESS_KEY and CLOUD_SECRET_KEY", key)
		}
		return fmt.Errorf("settings file: %s must not hold a user name or password", key)
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !(ip.IsLoopback() || ip.IsPrivate())) {
			return fmt.Errorf("settings file: %s must start with https:// (http:// is allowed only for this machine or an address on the home network)", key)
		}
	}
	return nil
}

func alerts(vals map[string]string) (Alerts, error) {
	a := Alerts{
		Sender:     vals["ALERT_SENDER"],
		NtfyURL:    vals["ALERT_NTFY_URL"],
		NtfyTopic:  vals["ALERT_NTFY_TOPIC"],
		NtfyToken:  vals["ALERT_NTFY_TOKEN"],
		WebhookURL: vals["ALERT_WEBHOOK_URL"],
	}
	for key, raw := range map[string]string{"ALERT_NTFY_URL": a.NtfyURL, "ALERT_WEBHOOK_URL": a.WebhookURL} {
		if raw == "" {
			continue
		}
		if err := webAddress(key, raw); err != nil {
			return Alerts{}, err
		}
	}
	if a.NtfyTopic != "" && !ntfyTopic.MatchString(a.NtfyTopic) {
		return Alerts{}, errors.New("settings file: ALERT_NTFY_TOPIC may hold only letters, digits, - and _ (at most 64)")
	}
	switch {
	case a.NtfyURL != "" && a.NtfyTopic == "":
		return Alerts{}, errors.New("settings file: ALERT_NTFY_URL is set but ALERT_NTFY_TOPIC is empty; ntfy needs both")
	case a.NtfyURL == "" && a.NtfyTopic != "":
		return Alerts{}, errors.New("settings file: ALERT_NTFY_TOPIC is set but ALERT_NTFY_URL is empty; ntfy needs both")
	case a.NtfyToken != "" && a.NtfyURL == "":
		return Alerts{}, errors.New("settings file: ALERT_NTFY_TOKEN is set but ALERT_NTFY_URL and ALERT_NTFY_TOPIC are empty")
	}
	if a.Sender == "" {
		a.Sender = SenderLog
	}
	if !slices.Contains(a.Senders(), a.Sender) {
		switch a.Sender {
		case SenderNtfy:
			return Alerts{}, fmt.Errorf("settings file: ALERT_SENDER is ntfy, but ALERT_NTFY_URL or ALERT_NTFY_TOPIC is empty")
		case SenderWebhook:
			return Alerts{}, fmt.Errorf("settings file: ALERT_SENDER is webhook, but ALERT_WEBHOOK_URL is empty")
		default:
			return Alerts{}, fmt.Errorf("settings file: ALERT_SENDER must be log, ntfy or webhook, not %q", a.Sender)
		}
	}
	return a, nil
}

func port(vals map[string]string, key string) (int, error) {
	n, err := strconv.Atoi(vals[key])
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("settings file: %s must be a port number", key)
	}
	return n, nil
}

func readEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("settings file: %w", err)
	}
	defer f.Close()

	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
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
