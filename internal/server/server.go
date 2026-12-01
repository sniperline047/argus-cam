// Package server serves the web page, the camera API and the video proxy.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"argus/internal/access"
	"argus/internal/config"
	"argus/internal/engine"
	"argus/internal/netguard"
	"argus/internal/onvif"
	"argus/internal/streams"
	"argus/web"
)

const (
	ptzSpeed    = 0.5
	ptzStep     = 400 * time.Millisecond
	watchPeriod = 15 * time.Second
)

// PTZSwitchedOff is the error the pan and tilt endpoint answers with when PTZ_ENABLED=false.
const PTZSwitchedOff = "moving is switched off"

var directions = map[string][2]float64{
	"left":  {-ptzSpeed, 0},
	"right": {ptzSpeed, 0},
	"up":    {0, ptzSpeed},
	"down":  {0, -ptzSpeed},
}

// Caller is who is making a request, as established by the site it arrived on.
type Caller struct {
	Local      bool
	DeviceID   string
	DeviceName string
	User       string
}

// Site is one way of reaching the app: the addresses it answers to and how its callers are identified.
type Site struct {
	Scheme   string
	Hosts    []string
	Identify func(r *http.Request) (Caller, error)
	// LocalRole is the role local callers get (admin when empty); it can only be lower than admin. LocalCode is
	// the approval code shown when LocalRole is pending.
	LocalRole access.Role
	LocalCode string
}

type session struct {
	caller Caller
	role   access.Role
	code   string
}

type sessionKey struct{}

type camera struct {
	cfg   config.Camera
	onvif *onvif.Client
	ip    atomic.Pointer[string]

	mu    sync.Mutex
	token string
}

// Server ties the cameras, the video engine, the device list and the home-network guard to HTTP handlers.
type Server struct {
	cfg     *config.Config
	guard   *netguard.Guard
	devices *access.Store
	logf    func(format string, args ...any)
	proxy   atomic.Pointer[http.Handler]
	lineup  atomic.Pointer[lineup]

	parts atomic.Pointer[Parts]

	mu        sync.Mutex
	home      bool
	live      map[int]liveConn
	nextLive  int
	downloads map[int]download
	checks    map[string]time.Time
	testing   map[string]bool
}

// lineup is the camera list the server works from. It is never changed, only replaced as a whole, so a request
// always sees one consistent list.
type lineup struct {
	cams    map[string]*camera
	list    []config.Camera
	streams map[string]bool
}

// New builds a Server for the cameras in cfg.
func New(cfg *config.Config, eng *engine.Engine, guard *netguard.Guard, devices *access.Store, logf func(string, ...any)) *Server {
	s := &Server{
		cfg:       cfg,
		guard:     guard,
		devices:   devices,
		logf:      logf,
		live:      map[int]liveConn{},
		downloads: map[int]download{},
		checks:    map[string]time.Time{},
		testing:   map[string]bool{},
	}
	s.SetCameras(cfg.Cameras)
	s.UseEngine(eng)
	return s
}

// SetCameras replaces the camera list, each camera at the address given. A camera no longer listed is unknown to
// every route from then on, and its video streams are refused.
func (s *Server) SetCameras(cams []config.Camera) {
	next := &lineup{cams: map[string]*camera{}, list: slices.Clone(cams), streams: map[string]bool{}}
	for _, c := range cams {
		next.cams[c.ID] = &camera{cfg: c}
		next.streams[streams.SD(c.ID)] = true
		next.streams[streams.HD(c.ID)] = true
	}
	s.lineup.Store(next)
	for _, c := range cams {
		s.SetAddress(c.ID, c.IP)
	}
}

func (s *Server) cameras() *lineup { return s.lineup.Load() }

// SetAddress points a camera at a new network address. An empty address means the camera cannot be reached.
func (s *Server) SetAddress(id, ip string) {
	c, ok := s.cameras().cams[id]
	if !ok {
		return
	}
	c.ip.Store(&ip)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
	c.onvif = nil
	if ip != "" {
		c.onvif = onvif.New(ip, s.cfg.ONVIFPort, s.cfg.Username, s.cfg.Password)
	}
}

// UseEngine switches video to eng and ends live video still running on the previous engine.
func (s *Server) UseEngine(eng *engine.Engine) {
	proxy := eng.Proxy()
	s.proxy.Store(&proxy)
	s.dropAllLive()
}

func (s *Server) video() http.Handler { return *s.proxy.Load() }

// Handler returns the app's HTTP handler for one site, with that site's request checks and roles applied.
func (s *Server) Handler(site Site) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.Handle("GET /api/cameras", s.need(access.Viewer, s.handleCameras))
	mux.Handle("POST /api/cameras/{id}/ptz", s.need(access.Admin, s.handlePTZ))
	mux.Handle("POST /api/cameras/{id}/check", s.need(access.Viewer, s.handleCheck))
	s.cameraRoutes(mux)
	mux.Handle("GET /rtc/video-rtc.js", s.need(access.Viewer, s.handleEngineScript))
	mux.Handle("GET /rtc/api/ws", s.need(access.Viewer, s.handleStream))
	mux.Handle("GET /api/events", s.need(access.Viewer, s.handleEvents))
	mux.Handle("GET /api/settings", s.need(access.Viewer, s.handleGetSettings))
	mux.Handle("PUT /api/settings", s.need(access.Admin, s.handlePutSettings))
	mux.Handle("GET /api/system", s.need(access.Admin, s.handleSystem))
	s.recordingRoutes(mux)
	mux.Handle("GET /api/devices", s.need(access.Admin, s.handleDevices))
	mux.Handle("POST /api/devices/{id}/role", s.need(access.Admin, s.handleSetRole))
	mux.Handle("DELETE /api/devices/{id}", s.need(access.Admin, s.handleRemoveDevice))
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		mux.HandleFunc(method+" /api/", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "there is nothing at this address")
		})
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		pages := s.usedParts().Pages
		if pages == nil {
			pages = web.FS
		}
		http.FileServerFS(pages).ServeHTTP(w, r)
	})
	return s.checked(site, mux)
}

// Watch tracks whether the machine is on the home network and drops live video when it leaves. It also drops
// live video when the device list is changed from outside the app, for example by the devices command, so a device
// that lost its access stops watching. The two checks run separately, so a slow device list never delays the
// home-network check. Watch returns when ctx ends and both have stopped.
func (s *Server) Watch(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchDevices(ctx)
	}()
	defer func() { <-done }()

	s.reconcile()
	t := time.NewTicker(watchPeriod)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reconcile()
		}
	}
}

func (s *Server) watchDevices(ctx context.Context) {
	list := time.NewTicker(access.RefreshEvery)
	defer list.Stop()
	generation := s.devices.Generation()
	for {
		select {
		case <-ctx.Done():
			return
		case <-list.C:
			s.devices.Refresh()
			if g := s.devices.Generation(); g != generation {
				generation = g
				s.dropAllLive()
				s.accessChanged()
				s.logf("argus: the device list was changed outside the app, live video restarted")
			}
		}
	}
}

func (s *Server) reconcile() {
	home := s.guard.AtHome()
	s.mu.Lock()
	was := s.home
	s.home = home
	if !home {
		s.dropLiveLocked(nil)
	}
	s.mu.Unlock()

	switch {
	case home && !was:
		s.logf("argus: back on the home network; %d cameras set up", len(s.cameras().list))
	case !home && was:
		s.logf("argus: left the home network, camera connections dropped")
	}
}

// liveConn is one live video connection and the device it belongs to (see deviceKey).
type liveConn struct {
	cancel context.CancelFunc
	device string
}

// MinLive is how many live video connections one device may always have open at once, however few cameras there
// are; LiveSpare is how many it may have open beyond one per camera.
const (
	MinLive   = 8
	LiveSpare = 4
)

// LiveLimit is how many live video connections one device may have open at once when the list holds cameras
// cameras: one per camera and LiveSpare more, and never fewer than MinLive.
func LiveLimit(cameras int) int { return max(cameras+LiveSpare, MinLive) }

func (s *Server) dropLiveLocked(match func(c liveConn) bool) {
	for id, c := range s.live {
		if match == nil || match(c) {
			c.cancel()
			delete(s.live, id)
		}
	}
}

// dropDevice ends the live video and recording downloads of one device, whose access was lowered or removed.
func (s *Server) dropDevice(deviceID string) {
	device := deviceKey(session{caller: Caller{DeviceID: deviceID}})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLiveLocked(func(c liveConn) bool { return c.device == device })
	for id, d := range s.downloads {
		if d.device == device {
			d.cancel()
			delete(s.downloads, id)
		}
	}
}

func (s *Server) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.home
}

func (s *Server) checked(site Site, next http.Handler) http.Handler {
	origins := map[string]bool{}
	connect := []string{"'self'"}
	for _, host := range site.Hosts {
		origins[site.Scheme+"://"+host] = true
		connect = append(connect, strings.Replace(site.Scheme, "http", "ws", 1)+"://"+host)
	}
	csp := "default-src 'self'; media-src 'self' blob:; style-src 'self'; connect-src " +
		strings.Join(connect, " ") + "; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		self := site.Scheme + "://" + r.Host
		if !origins[self] {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && !topLevelPage(r) {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || upgrade {
			if r.Header.Get("Origin") != self {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}

		caller, err := site.Identify(r)
		if err != nil {
			http.Error(w, "could not identify this device", http.StatusForbidden)
			return
		}
		sess := session{caller: caller, role: access.Admin}
		if caller.Local && site.LocalRole != "" {
			sess.role = site.LocalRole
			if sess.role == access.Pending {
				sess.code = site.LocalCode
			}
		}
		if !caller.Local {
			dev, isNew, err := s.devices.Seen(caller.DeviceID, caller.DeviceName, caller.User)
			if err != nil {
				s.logf("argus: device list: %v", err)
				http.Error(w, "device list unavailable", http.StatusServiceUnavailable)
				return
			}
			if isNew {
				s.logf("argus: new device waiting for approval: %s", dev.Name)
			}
			sess.role, sess.code = dev.Role, dev.Code
		}
		if sess.role == access.Blocked && !blockedMayLoad(r) {
			http.Error(w, "this device is blocked", http.StatusForbidden)
			return
		}

		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if site.Scheme == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess)))
	})
}

func (s *Server) need(minimum access.Role, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !current(r).role.Allows(minimum) {
			writeError(w, http.StatusForbidden, "this device is not allowed to do that")
			return
		}
		h(w, r)
	})
}

func current(r *http.Request) session {
	sess, _ := r.Context().Value(sessionKey{}).(session)
	if sess.role == "" {
		sess.role = access.Blocked
	}
	return sess
}

// handleMe tells the caller who it is. A device that may not watch learns nothing about the home: a blocked one
// gets only its role, a waiting one its role, its own name and its approval code.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess := current(r)
	if sess.role == access.Blocked {
		writeJSON(w, http.StatusOK, map[string]any{"role": sess.role})
		return
	}
	if !sess.role.Allows(access.Viewer) {
		out := map[string]any{"role": sess.role, "device": sess.caller.DeviceName}
		if sess.code != "" {
			out["code"] = sess.code
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"local":    sess.caller.Local,
		"role":     sess.role,
		"device":   sess.caller.DeviceName,
		"id":       sess.caller.DeviceID,
		"timeZone": s.zoneName(),
		"now":      time.Now().UTC().Truncate(time.Second),
	})
}

func (s *Server) handlePTZ(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.PTZEnabled {
		writeError(w, http.StatusForbidden, PTZSwitchedOff)
		return
	}
	c, ok := s.cameras().cams[r.PathValue("id")]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown camera")
		return
	}
	var in struct {
		Direction string `json:"direction"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request")
		return
	}
	v, ok := directions[in.Direction]
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown direction")
		return
	}
	if !s.ready() {
		writeError(w, http.StatusServiceUnavailable, "not on the home network")
		return
	}
	if !c.mu.TryLock() {
		writeError(w, http.StatusTooManyRequests, "camera is still moving")
		return
	}
	defer c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
	defer cancel()

	if c.onvif == nil {
		writeError(w, http.StatusBadGateway, "camera is not on the network right now")
		return
	}
	if c.token == "" {
		token, err := c.onvif.ProfileToken(ctx)
		if err != nil {
			s.logf("argus: %s: %v", c.cfg.ID, err)
			writeError(w, http.StatusBadGateway, "camera did not answer")
			return
		}
		c.token = token
	}
	if err := c.onvif.Move(ctx, c.token, v[0], v[1]); err != nil {
		s.logf("argus: %s: %v", c.cfg.ID, err)
		writeError(w, http.StatusBadGateway, "camera refused the move")
		return
	}
	time.Sleep(ptzStep)
	if err := c.onvif.Stop(ctx, c.token); err != nil {
		s.logf("argus: %s: %v", c.cfg.ID, err)
		writeError(w, http.StatusBadGateway, "camera did not confirm the stop")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleEngineScript(w http.ResponseWriter, r *http.Request) {
	out := r.Clone(r.Context())
	out.URL.Path = strings.TrimPrefix(r.URL.Path, "/rtc")
	out.URL.RawQuery = ""
	s.video().ServeHTTP(w, out)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("src")
	if !s.cameras().streams[name] {
		http.Error(w, "unknown stream", http.StatusNotFound)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket required", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.mu.Lock()
	if !s.home {
		s.mu.Unlock()
		http.Error(w, "not on the home network", http.StatusServiceUnavailable)
		return
	}
	device := deviceKey(current(r))
	open := 0
	for _, c := range s.live {
		if c.device == device {
			open++
		}
	}
	if open >= LiveLimit(len(s.cameras().list)) {
		s.mu.Unlock()
		http.Error(w, "too many live videos open on this device", http.StatusTooManyRequests)
		return
	}
	id := s.nextLive
	s.nextLive++
	s.live[id] = liveConn{cancel: cancel, device: device}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.live, id)
		s.mu.Unlock()
	}()

	out := r.Clone(ctx)
	out.URL.Path = "/api/ws"
	out.URL.RawQuery = url.Values{"src": {name}}.Encode()
	s.video().ServeHTTP(w, out)
}

func (s *Server) handleDevices(w http.ResponseWriter, _ *http.Request) {
	list := s.devices.List()
	for i := range list {
		list[i].FirstSeen = list[i].FirstSeen.UTC().Truncate(time.Second)
		list[i].LastSeen = list[i].LastSeen.UTC().Truncate(time.Second)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": list})
}

func (s *Server) handleSetRole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Role access.Role `json:"role"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || !in.Role.Valid() {
		writeError(w, http.StatusBadRequest, "unknown role; send {\"role\": \"admin\"}, \"viewer\", \"pending\" or \"blocked\"")
		return
	}
	id := r.PathValue("id")
	sess := current(r)
	if !sess.caller.Local && sess.caller.DeviceID == id {
		writeError(w, http.StatusBadRequest, "a device cannot change its own role")
		return
	}
	var err error
	if sess.caller.Local {
		err = s.devices.SetRole(id, in.Role)
	} else {
		err = s.devices.SetRoleAs(sess.caller.DeviceID, id, in.Role)
	}
	if err != nil {
		writeError(w, deviceChangeStatus(err), err.Error())
		return
	}
	if !in.Role.Allows(access.Viewer) {
		s.dropDevice(id)
	}
	s.accessChanged()
	s.logf("argus: device %s set to %s by %s", id, in.Role, describe(current(r)))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRemoveDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess := current(r)
	if !sess.caller.Local && sess.caller.DeviceID == id {
		writeError(w, http.StatusBadRequest, "a device cannot remove itself")
		return
	}
	var err error
	if sess.caller.Local {
		err = s.devices.Remove(id)
	} else {
		err = s.devices.RemoveAs(sess.caller.DeviceID, id)
	}
	if err != nil {
		writeError(w, deviceChangeStatus(err), err.Error())
		return
	}
	s.dropDevice(id)
	s.accessChanged()
	s.logf("argus: device %s removed by %s", id, describe(current(r)))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// deviceChangeStatus is the HTTP status for a refused change to the device list: 403 when the caller may not make
// it (it is not an admin, or the other admin is not newer than it), 404 for anything else.
func deviceChangeStatus(err error) int {
	if errors.Is(err, access.ErrSenior) || errors.Is(err, access.ErrNotAdmin) {
		return http.StatusForbidden
	}
	return http.StatusNotFound
}

func (s *Server) dropAllLive() {
	s.mu.Lock()
	s.dropLiveLocked(nil)
	for id, d := range s.downloads {
		d.cancel()
		delete(s.downloads, id)
	}
	s.mu.Unlock()
}

// blockedMayLoad reports whether a blocked device may make request r: only GET of the page's own files and of
// /api/me, so it can show its "this device has been blocked" screen. Everything else stays refused.
func blockedMayLoad(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	return p == "/api/me" || p != "/api" && !strings.HasPrefix(p, "/api/") && p != "/rtc" && !strings.HasPrefix(p, "/rtc/")
}

// topLevelPage reports whether r opens the page itself in a browser tab, the only thing another site may lead to.
func topLevelPage(r *http.Request) bool {
	p := r.URL.Path
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" &&
		r.Header.Get("Sec-Fetch-Dest") == "document" && !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/rtc/")
}

func describe(sess session) string {
	if sess.caller.Local {
		return "this computer"
	}
	return sess.caller.DeviceName
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) zoneName() string {
	if s.cfg.ZoneName != "" {
		return s.cfg.ZoneName
	}
	return "UTC"
}

func (s *Server) accessChanged() {
	if f := s.usedParts().OnAccessChanged; f != nil {
		f()
	}
}
