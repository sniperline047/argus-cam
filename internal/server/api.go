package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"time"

	"argus/internal/access"
	"argus/internal/cameras"
	"argus/internal/events"
	"argus/internal/recorder"
	"argus/internal/settings"
	"argus/internal/streams"
)

// SystemInfo is what GET /api/system reports. The server fills in AtHome itself.
type SystemInfo struct {
	Version        string `json:"version"`
	UptimeSeconds  int64  `json:"uptimeSeconds"`
	AtHome         bool   `json:"atHome"`
	StateFreeBytes uint64 `json:"stateFreeBytes"`
	LogFile        string `json:"logFile"`
	AlertSender    string `json:"alertSender"`
	RemoteAccess   bool   `json:"remoteAccess"`
	// Warnings lists problems the owner should know about, in plain words, such as a damaged file that was set
	// aside or an alert sender that is no longer set up. It is never null.
	Warnings []string `json:"warnings"`
	// MotionNote says in plain words what the motion settings do.
	MotionNote string `json:"motionNote"`
}

// Parts are the pieces behind the status, events, settings and system endpoints. Any may be nil; the endpoint
// then answers that the feature is not available.
type Parts struct {
	Statuses func() []cameras.Status
	Events   *events.Store
	Settings *settings.Store
	System   func() SystemInfo
	// Recorder serves the recordings; without it the recording endpoints answer 404 "not set up yet".
	Recorder *recorder.Recorder
	// Cloud reports the upload state ("off", "ok" or "error") and a plain detail.
	Cloud func() (state, detail string)
	// Disk reports the free and total bytes of the drive holding the recordings, 0 when unknown.
	Disk func() (free, total uint64)
	// Check looks for the cameras now, sharing a search already running, and returns once it is done or ctx ends.
	Check func(ctx context.Context)
	// Pages are the page files to serve; the built-in page when nil.
	Pages fs.FS
	// Cameras adds, changes and removes cameras; without it those routes answer that this is not available.
	Cameras CameraAdmin
	// OnSettings, if set, runs after every saved settings change, so recording can stop at once.
	OnSettings func()
	// OnAccessChanged, if set, runs after every change to the device list (a role set, a device forgotten, or a
	// change made from outside), so the maintenance door can drop connections that lost admin.
	OnAccessChanged func()
}

// Use hands the server its Parts. Call it before serving requests.
func (s *Server) Use(p Parts) { s.parts.Store(&p) }

func (s *Server) usedParts() Parts {
	if p := s.parts.Load(); p != nil {
		return *p
	}
	return Parts{}
}

type routerItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type cameraItem struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	SD           string      `json:"sd"`
	HD           string      `json:"hd"`
	State        string      `json:"state"`
	OfflineSince *time.Time  `json:"offlineSince"`
	LastSeen     *time.Time  `json:"lastSeen"`
	CheckedAt    *time.Time  `json:"checkedAt"`
	AddressKnown bool        `json:"addressKnown"`
	Recording    bool        `json:"recording"`
	Router       *routerItem `json:"router"`
	Address      *string     `json:"address,omitempty"`
	// RecordedBytes is the space the camera's recordings use now; for admins only.
	RecordedBytes *int64 `json:"recordedBytes,omitempty"`
}

// cameraOrder returns the cameras in their effective order with their effective names.
func (s *Server) cameraOrder() []settings.Named { return s.orderOf(s.cameras()) }

func (s *Server) orderOf(list *lineup) []settings.Named {
	cur := settings.Settings{}
	if store := s.usedParts().Settings; store != nil {
		cur = store.Get()
	}
	return settings.Effective(cur, list.list)
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

// cameraItems lists the cameras as GET /api/cameras gives them, in their effective order; admin adds addresses.
// With home false every camera is reported as away, whatever was last known about it.
func (s *Server) cameraItems(admin, home bool) []cameraItem {
	statuses := map[string]cameras.Status{}
	if f := s.usedParts().Statuses; f != nil {
		for _, st := range f() {
			statuses[st.ID] = st
		}
	}
	routers := map[string]routerItem{}
	for _, r := range s.cfg.Routers {
		routers[r.ID] = routerItem{ID: r.ID, Name: r.Name}
	}
	out := []cameraItem{}
	list := s.cameras()
	for _, named := range s.orderOf(list) {
		id := named.ID
		c := list.cams[id].cfg
		st, ok := statuses[id]
		if !ok {
			st = cameras.Status{State: cameras.StateStarting, AddressKnown: c.IP != ""}
		}
		st = st.Reported(home)
		item := cameraItem{
			ID: id, Name: named.Name, SD: streams.SD(id), HD: streams.HD(id),
			State: st.State, OfflineSince: timeOrNil(st.OfflineSince), LastSeen: timeOrNil(st.LastSeen),
			CheckedAt:    timeOrNil(st.CheckedAt),
			AddressKnown: st.AddressKnown,
		}
		if rec := s.usedParts().Recorder; rec != nil {
			item.Recording = rec.Recording(id)
		}
		if rt, ok := routers[c.Router]; ok {
			item.Router = &rt
		}
		if admin {
			addr := ""
			if p := list.cams[id].ip.Load(); p != nil {
				addr = *p
			}
			item.Address = &addr
			var used int64
			if rec := s.usedParts().Recorder; rec != nil {
				used = rec.UsedBytes(id)
			}
			item.RecordedBytes = &used
		}
		out = append(out, item)
	}
	return out
}

func (s *Server) handleCameras(w http.ResponseWriter, r *http.Request) {
	home := s.ready()
	out := struct {
		AtHome     bool         `json:"atHome"`
		PTZEnabled bool         `json:"ptzEnabled"`
		Cameras    []cameraItem `json:"cameras"`
	}{AtHome: home, PTZEnabled: s.cfg.PTZEnabled, Cameras: s.cameraItems(current(r).role.Allows(access.Admin), home)}
	writeJSON(w, http.StatusOK, out)
}

// CheckEvery is how often one device may ask for the cameras to be looked for now.
const CheckEvery = 5 * time.Second

// checkWait bounds how long a request to look for the cameras now waits for the search.
const checkWait = 30 * time.Second

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.cameras().cams[id]; !ok {
		writeError(w, http.StatusNotFound, "unknown camera")
		return
	}
	device := deviceKey(current(r))
	now := time.Now()
	s.mu.Lock()
	if last, ok := s.checks[device]; ok && now.Sub(last) < CheckEvery {
		s.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "the cameras were just checked; try again in a few seconds")
		return
	}
	s.checks[device] = now
	for d, at := range s.checks {
		if now.Sub(at) >= CheckEvery {
			delete(s.checks, d)
		}
	}
	s.mu.Unlock()
	if f := s.usedParts().Check; f != nil {
		ctx, cancel := context.WithTimeout(r.Context(), checkWait)
		f(ctx)
		cancel()
	}
	for _, item := range s.cameraItems(current(r).role.Allows(access.Admin), s.ready()) {
		if item.ID == id {
			writeJSON(w, http.StatusOK, item)
			return
		}
	}
	writeError(w, http.StatusNotFound, "unknown camera")
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	store := s.usedParts().Events
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "the event list is not available")
		return
	}
	q := r.URL.Query()
	query := events.Query{Day: q.Get("day"), Camera: q.Get("camera"), Kind: events.Kind(q.Get("kind"))}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > events.MaxLimit {
			writeError(w, http.StatusBadRequest, "limit must be a number from 1 to "+strconv.Itoa(events.MaxLimit))
			return
		}
		query.Limit = n
	}
	if raw := q.Get("before"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || n == 0 {
			writeError(w, http.StatusBadRequest, "before must be an event id")
			return
		}
		query.Before = n
	}
	if query.Camera != "" {
		if _, ok := s.cameras().cams[query.Camera]; !ok {
			writeError(w, http.StatusBadRequest, "unknown camera")
			return
		}
	}
	list, more, err := store.Page(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	type answered struct {
		events.Event
		Recorded bool `json:"recorded"`
	}
	rec := s.usedParts().Recorder
	admin := current(r).role.Allows(access.Admin)
	shown := make([]answered, len(list))
	for i, e := range list {
		if !admin {
			e.Detail = ""
		}
		shown[i] = answered{Event: e, Recorded: rec != nil && e.Camera != "" && rec.Covers(e.Camera, e.Time)}
	}
	out := map[string]any{"events": shown}
	if more && len(list) > 0 {
		out["next"] = list[len(list)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

// viewerCamera is the part of a camera's settings a viewer may see.
type viewerCamera struct {
	MotionAlerts bool   `json:"motionAlerts"`
	Recording    bool   `json:"recording"`
	Name         string `json:"name"`
	Order        int    `json:"order"`
}

type viewerSettings struct {
	Cameras    map[string]viewerCamera `json:"cameras"`
	Problems   settings.Problems       `json:"problems"`
	QuietHours settings.QuietHours     `json:"quietHours"`
	Recording  struct {
		Mode string `json:"mode"`
	} `json:"recording"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	store := s.usedParts().Settings
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "settings are not available")
		return
	}
	cur := settings.WithEffective(store.Get(), s.cameras().list)
	if current(r).role.Allows(access.Admin) {
		writeJSON(w, http.StatusOK, map[string]any{"settings": cur, "senders": store.Senders()})
		return
	}
	v := viewerSettings{Cameras: map[string]viewerCamera{}, Problems: cur.Problems, QuietHours: cur.QuietHours}
	for id, c := range cur.Cameras {
		v.Cameras[id] = viewerCamera{MotionAlerts: c.MotionAlerts, Recording: c.Recording, Name: c.Name, Order: c.Order}
	}
	v.Recording.Mode = cur.Recording.Mode
	writeJSON(w, http.StatusOK, map[string]any{"settings": v})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	store := s.usedParts().Settings
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "settings are not available")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "settings not accepted: send the change as JSON with Content-Type: application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "settings not accepted: the change is too large (at most 64 KB)")
		return
	}
	next, err := store.Apply(body)
	if errors.Is(err, settings.ErrInvalid) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.logf("argus: %v", err)
		writeError(w, http.StatusInternalServerError, "the settings could not be saved")
		return
	}
	if f := s.usedParts().OnSettings; f != nil {
		f()
	}
	s.logf("argus: settings changed by %s", describe(current(r)))
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings.WithEffective(next, s.cameras().list), "senders": store.Senders()})
}

func (s *Server) handleSystem(w http.ResponseWriter, _ *http.Request) {
	var info SystemInfo
	if f := s.usedParts().System; f != nil {
		info = f()
	}
	info.AtHome = s.ready()
	if info.Warnings == nil {
		info.Warnings = []string{}
	}
	writeJSON(w, http.StatusOK, info)
}
