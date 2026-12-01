// Package app wires the settings, the video engine, the camera tracker and the web server together and runs them.
package app

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"argus/internal/access"
	"argus/internal/alerts"
	"argus/internal/cameras"
	"argus/internal/certroots"
	"argus/internal/cloud"
	"argus/internal/config"
	"argus/internal/disk"
	"argus/internal/dnsfix"
	"argus/internal/engine"
	"argus/internal/events"
	"argus/internal/listen"
	"argus/internal/logfile"
	"argus/internal/maintenance"
	"argus/internal/motion"
	"argus/internal/recorder"
	"argus/internal/roster"
	"argus/internal/server"
	"argus/internal/settings"
	"argus/internal/streams"
	"argus/web"
)

// Version is the app version reported by GET /api/system.
const Version = "0.3.0"

// Run loads the settings file at envPath and serves the app until it is interrupted or something fails.
// With LOG_FILE set, logger writes to that file while the app runs, and the error that ends the run is
// written there too before logger goes back to standard error.
func Run(envPath string, logger *log.Logger) (failure error) {
	started := time.Now()
	failureLogged := false
	cfg, err := config.Load(envPath)
	if err != nil {
		return err
	}
	if err := cfg.Cloud.UploadCheck(); err != nil {
		return err
	}
	local, err := listen.Parse(cfg.Listen, cfg.LocalHosts, cfg.TailscaleName != "")
	if err != nil {
		return err
	}
	secrets := slices.Concat(SecretForms(cfg.Password), SecretForms(cfg.Cloud.SecretKey), SecretForms(cfg.Alerts.NtfyToken),
		SecretForms(cfg.Alerts.WebhookURL))
	logger.SetOutput(Scrubbed(os.Stderr, secrets))
	if cfg.LogFile != "" {
		file, err := logfile.Open(cfg.LogFile, int64(cfg.LogMaxMB)<<20)
		if err != nil {
			logger.SetOutput(os.Stderr)
			return err
		}
		logger.SetOutput(Scrubbed(file, secrets))
		defer func() {
			if failure != nil && !failureLogged {
				logger.Printf("argus: %v", failure)
			}
			logger.SetOutput(os.Stderr)
			_ = file.Close()
		}()
	}
	// Before any goroutine starts: a unix socket briefly changes the process umask.
	ln, err := listen.Open(local)
	if err != nil {
		return err
	}
	defer func() {
		if ln != nil {
			_ = ln.Close()
		}
		if failure != nil && cfg.LogFile != "" {
			logger.Printf("argus: %v", failure)
			failureLogged = true
		}
		logger.Printf("argus: stopped")
	}()
	if path := certroots.Apply(); path != "" {
		logger.Printf("argus: trusting the certificate authorities listed in %s", path)
	}
	if dnsfix.Apply(cfg.DNSServers) {
		logger.Printf("argus: this system has no name-lookup settings, using %s", strings.Join(cfg.DNSServers, ", "))
	}
	guard, err := HomeGuard(cfg)
	if err != nil {
		return fmt.Errorf("setting up the home-network check: %w", err)
	}
	switch {
	case cfg.HomeCheckOff:
		logger.Printf("argus: warning: the home-network check is switched off (HOME_NETWORK_CHECK=off), so the camera password is used on whatever network this machine is on")
	case !guard.Enabled():
		logger.Printf("argus: warning: HOME_GATEWAY_MAC is not set, so the home-network check is off")
	}
	if cfg.Maintenance.On && cfg.TailscaleName == "" {
		logger.Printf("argus: MAINTENANCE_SSH is on but remote access is off (TAILSCALE_HOSTNAME is empty), so the maintenance door stays closed")
	}
	if !cfg.PTZEnabled {
		logger.Printf("argus: moving the cameras is switched off (PTZ_ENABLED=false)")
	}
	bin, err := engine.FindBinary(cfg.Go2rtcBin)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("creating the state folder: %w", err)
	}
	if err := os.Chmod(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("making the state folder private: %w", err)
	}
	unlock, err := LockState(cfg.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	devices, err := access.OpenLogged(filepath.Join(cfg.StateDir, "devices.json"), logger.Printf)
	if err != nil {
		return fmt.Errorf("opening the device list: %w", err)
	}
	switch {
	case cfg.ZoneGuessed:
		logger.Printf("argus: this system does not say which time zone it is in, so UTC is used; set TIME_ZONE in the settings file, for example TIME_ZONE=Europe/London")
	case cfg.TimeZone == "":
		logger.Printf("argus: local times use this system's time zone, %s (set TIME_ZONE to choose another)", cfg.ZoneName)
	default:
		logger.Printf("argus: local times use the time zone %s", cfg.TimeZone)
	}
	history, err := events.OpenLogged(filepath.Join(cfg.StateDir, "events.jsonl"), int64(cfg.EventsMaxMB)<<20, cfg.Location, logger.Printf)
	if err != nil {
		return fmt.Errorf("opening the event list: %w", err)
	}
	if err := history.CloseUnended(); err != nil {
		return fmt.Errorf("ending motion events left open by the last run: %w", err)
	}
	list, err := roster.Open(roster.Options{
		Path:          filepath.Join(cfg.StateDir, "cameras.json"),
		Listed:        cfg.Cameras,
		ListedProblem: cfg.CamerasProblem,
		StillListed:   cfg.CamerasListed,
		Routers:       cfg.Routers,
		Taken: func(id string) bool {
			_, err := os.Lstat(filepath.Join(cfg.StateDir, "recordings", id))
			return err == nil
		},
		Logf: logger.Printf,
	})
	if err != nil {
		return err
	}
	cfg.Cameras = list.Cameras()
	var cameraIDs []string
	for _, c := range cfg.Cameras {
		cameraIDs = append(cameraIDs, c.ID)
	}
	var rec *recorder.Recorder
	choices, err := settings.OpenWith(settings.Options{
		Path:    filepath.Join(cfg.StateDir, "settings.json"),
		Cameras: cameraIDs,
		Senders: cfg.Alerts.Senders(),
		Default: cfg.Alerts.Sender,
		CapGB:   CapGB(cfg.RecordMaxBytes),
		Room: func() (int, bool) {
			if rec == nil {
				return 0, false
			}
			return rec.Room()
		},
		Logf: logger.Printf,
	})
	if err != nil {
		return fmt.Errorf("opening the settings: %w", err)
	}
	engineDir := filepath.Join(cfg.StateDir, "engine")
	pidFile := filepath.Join(cfg.StateDir, "engine.pid")
	stopped, err := engine.StopOrphan(pidFile, engineDir)
	if err != nil {
		return err
	}
	if stopped {
		logger.Printf("argus: stopped a video engine that an earlier run left behind")
	}
	if err := os.RemoveAll(engineDir); err != nil {
		return fmt.Errorf("clearing the video engine folder: %w", err)
	}
	if err := os.MkdirAll(engineDir, 0o700); err != nil {
		return fmt.Errorf("creating the video engine folder: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	dispatch := alerts.NewDispatcher(choices.Get, alerts.Senders(cfg.Alerts, logger.Printf), logger.Printf)
	dispatch.Now = func() time.Time { return time.Now().In(cfg.Location) }
	alerting := make(chan struct{})
	go func() {
		defer close(alerting)
		dispatch.Run(ctx)
	}()
	logger.Printf("argus: alerts go to: %s", choices.Get().AlertSender)

	var track *cameras.Tracker
	names := func() map[string]string {
		out := map[string]string{}
		for _, n := range settings.Effective(choices.Get(), track.Cameras()) {
			out[n.ID] = n.Name
		}
		return out
	}
	handOver, recordChanges, finishChanges := Queued(Renamed(ChangeRecorder(cfg, history, dispatch.Notify, logger.Printf), names))
	defer finishChanges()
	recording := make(chan struct{})
	go func() {
		defer close(recording)
		recordChanges()
	}()
	startVideo := func(cams []config.Camera) (*engine.Engine, error) {
		return engine.Start(ctx, engine.Options{
			Bin:     bin,
			Dir:     engineDir,
			Streams: streams.Sources(cfg, cams),
			Secrets: secrets,
			Logf:    logger.Printf,
			PIDFile: pidFile,
		})
	}
	following := guard.Enabled()
	track, err = cameras.NewTracker(cameras.Options{
		Config: cfg,
		Home:   guard,
		Via:    cfg.HomeGatewayIP,
		Logf:   logger.Printf,
		Start:  startVideo,
		Follow: following,

		OnChange: handOver,
	})
	if err != nil {
		return err
	}
	cameraRouters := map[string]string{}
	for _, c := range cfg.Cameras {
		cameraRouters[c.ID] = c.Router
	}
	track.Seed(history.Unresolved(cameraRouters))
	for _, r := range track.CheckRouters(ctx) {
		logger.Printf("argus: warning: %s (%s) did not answer on port 80, 443 or 53, so it is not used to tell a router problem from camera problems", r.Name, r.IP)
	}
	if !following {
		logger.Printf("argus: cameras are used at their fixed addresses (following a camera to a new address needs the home-network check, HOME_GATEWAY_MAC)")
	}
	track.Update(ctx)
	cfg.Cameras = track.Cameras()

	eng, err := startVideo(cfg.Cameras)
	if err != nil {
		return fmt.Errorf("starting the video engine: %w", err)
	}
	vid := engine.NewHolder()
	vid.Use(eng)
	defer vid.Stop()

	uploader, err := cloud.NewUploader(cfg.Cloud, cfg.StateDir)
	if err != nil {
		return err
	}
	if notice := cloud.UploadNotice(cfg.Cloud); notice != "" {
		logger.Print(notice)
	}
	uploads, err := cloud.OpenQueueIn(filepath.Join(cfg.StateDir, "cloud-queue.json"), filepath.Join(cfg.StateDir, "recordings"), uploader, logger.Printf)
	if err != nil {
		return err
	}
	rec, err = recorder.New(recorder.Options{
		Root:     filepath.Join(cfg.StateDir, "recordings"),
		Cameras:  cfg.Cameras,
		Location: cfg.Location,
		Stream:   cfg.RecordStream,
		Audio:    cfg.RecordAudio,
		Settings: choices.Get,
		AtHome:   guard.AtHome,
		Live: func(id string) bool {
			for _, st := range track.Statuses() {
				if st.ID == id {
					return st.State != cameras.StateOffline
				}
			}
			return true
		},
		Fetch: func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			eng := vid.Current()
			if eng == nil {
				return nil, errors.New("the video engine is not running")
			}
			return eng.Get(ctx, path, q)
		},
		Free: disk.Free,
		OnDisk: func(low bool, free uint64) {
			ev := events.Event{Kind: events.DiskOK, Detail: fmt.Sprintf("recording resumed, %d MB free", free>>20)}
			if low {
				ev = events.Event{Kind: events.DiskLow, Detail: fmt.Sprintf("recording stopped, only %d MB free", free>>20)}
			}
			if _, err := history.Add(ev); err != nil {
				logger.Printf("argus: %v", err)
			}
		},
		Logf:     logger.Printf,
		Name:     func(id string) string { return names()[id] },
		OnMotion: MotionRecorder(history, func(id string) string { return names()[id] }, dispatch.Notify, logger.Printf),
		OnProblem: func(id, reason string) {
			name := names()[id]
			ev := events.Event{Kind: events.RecordingProblem, Camera: id, Detail: "recording " + name + " keeps failing: " + reason}
			if reason == "" {
				logger.Printf("argus: recording %s works again", name)
				ev = events.Event{Kind: events.RecordingOK, Camera: id, Detail: "recording " + name + " works again"}
			}
			if _, err := history.Add(ev); err != nil {
				logger.Printf("argus: %v", err)
			}
		},
		OnMotionSegment: func(seg recorder.Segment, path string) {
			key := seg.Camera + "/" + seg.Day + "/" + filepath.Base(path)
			if err := uploads.Add(path, key); err != nil {
				logger.Printf("argus: %v", err)
			}
		},
	})
	if err != nil {
		return err
	}
	defer rec.Close()

	pages := PageFiles(os.Getenv("ARGUS_WEB_DIR"), cfg.TailscaleName != "", logger.Printf)
	var door *maintenance.Door
	if cfg.Maintenance.On && cfg.TailscaleName != "" {
		door = &maintenance.Door{Target: cfg.Maintenance.Target, Lookup: devices.Lookup, Logf: logger.Printf}
	}
	srv := server.New(cfg, eng, guard, devices, logger.Printf)
	track.Attach(srv, vid)
	manager, err := CameraManager(cfg, guard, list, track, choices, rec, uploads, history, func(id string) string { return names()[id] }, logger.Printf)
	if err != nil {
		return err
	}
	srv.Use(server.Parts{
		Cameras:  manager,
		Statuses: track.Statuses,
		Events:   history,
		Settings: choices,
		Recorder: rec,
		Cloud:    uploads.Status,
		Disk: func() (uint64, uint64) {
			free, _ := disk.Free(cfg.StateDir)
			total, _ := disk.Total(cfg.StateDir)
			return free, total
		},
		Check:      track.Search,
		OnSettings: rec.Reconsider,
		OnAccessChanged: func() {
			if door != nil {
				door.Recheck()
			}
		},
		Pages: pages,
		System: func() server.SystemInfo {
			free, _ := disk.Free(cfg.StateDir)
			return server.SystemInfo{
				Version:        Version,
				UptimeSeconds:  int64(time.Since(started).Seconds()),
				StateFreeBytes: free,
				LogFile:        cfg.LogFile,
				AlertSender:    choices.Get().AlertSender,
				RemoteAccess:   cfg.TailscaleName != "",
				Warnings:       slices.Concat(devices.Warnings(), list.Warnings(), history.Warnings(), choices.Warnings(), rec.Warnings(), uploads.Warnings()),
				MotionNote:     motion.Note,
			}
		},
	})
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		srv.Watch(ctx)
	}()

	recorderDone := make(chan struct{})
	go func() {
		defer close(recorderDone)
		rec.Run(ctx)
	}()
	uploading := make(chan struct{})
	go func() {
		defer close(uploading)
		uploads.Run(ctx)
	}()

	tracking := make(chan struct{})
	go func() {
		defer close(tracking)
		track.Run(ctx)
	}()

	localSite := server.Site{
		Scheme:    "http",
		Hosts:     local.Hosts,
		Identify:  func(*http.Request) (server.Caller, error) { return server.Caller{Local: true}, nil },
		LocalRole: access.Role(cfg.LocalRole),
	}
	if cfg.LocalRole == "pending" {
		n, err := rand.Int(rand.Reader, big.NewInt(10000))
		if err != nil {
			return fmt.Errorf("making an approval code for the local page: %w", err)
		}
		localSite.LocalCode = fmt.Sprintf("%04d", n.Int64())
	}
	if cfg.LocalRole != "admin" {
		logger.Printf("argus: the page on this computer acts as a %s device (LOCAL_ROLE=%s)", cfg.LocalRole, cfg.LocalRole)
	}
	page := &http.Server{
		Handler:           srv.Handler(localSite),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 2)
	switch local.Kind {
	case listen.Off:
		logger.Printf("argus: the page on this computer is switched off (APP_LISTEN=off)")
	case listen.Unix:
		go func() { errc <- page.Serve(ln) }()
		logger.Printf("argus: the page on this computer is on the private socket %s", local.Address)
	default:
		go func() { errc <- page.Serve(ln) }()
		logger.Printf("argus: on this computer, open http://%s", local.Address)
	}

	remote := &http.Server{ReadHeaderTimeout: 10 * time.Second}
	remoteDone := make(chan struct{})
	if cfg.TailscaleName != "" {
		go func() {
			defer close(remoteDone)
			keepRemote(ctx, cfg, srv, door, remote, logger)
		}()
	} else {
		close(remoteDone)
	}

	select {
	case <-ctx.Done():
	case failure = <-errc:
	case <-vid.Died():
		if ctx.Err() == nil {
			failure = errors.New("the video engine stopped unexpectedly")
		}
	}
	logger.Printf("argus: stopping")
	stop()
	<-tracking
	finishChanges()
	<-recording
	<-recorderDone
	<-uploading
	<-alerting

	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = page.Shutdown(shutdown)
	_ = remote.Shutdown(shutdown)
	_ = page.Close()
	_ = remote.Close()
	select {
	case <-remoteDone:
	case <-shutdown.Done():
		logger.Printf("argus: Tailscale did not close in time; stopping anyway")
	}
	select {
	case <-watching:
	case <-shutdown.Done():
	}
	return failure
}

// CapGB turns RECORD_MAX_GB, in bytes, into the default whole number of gigabytes for recordings, at least one.
func CapGB(maxBytes int64) int {
	return max(int(math.Round(float64(maxBytes)/(1<<30))), settings.MinCapGB)
}

// SecretForms returns the camera password in every spelling it can take inside a camera address,
// so each one can be scrubbed from the video engine's log lines.
func SecretForms(password string) []string {
	userinfo := url.UserPassword("x", password).String()
	return []string{
		password,
		url.QueryEscape(password),
		url.PathEscape(password),
		strings.TrimPrefix(userinfo, "x:"),
	}
}

// LockState holds an exclusive lock on <state>/argus.lock until the returned function is called, so two copies of
// the app never share a state folder (the second would stop the first one's video engine). The devices and cloud
// commands do not take it.
func LockState(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "argus.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the state folder lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another copy of argus is already running with this state folder")
		}
		return nil, fmt.Errorf("locking the state folder: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// PageFiles returns the page files to serve: the built-in page, or for development the folder devDir, which is
// never used while remote access is on, so other devices can never be served files from disk.
func PageFiles(devDir string, remote bool, logf func(format string, args ...any)) fs.FS {
	pages := web.Files(devDir, !remote)
	if _, builtIn := pages.(embed.FS); devDir != "" && !builtIn {
		logf("argus: serving the page from %s for development", devDir)
	}
	return pages
}
