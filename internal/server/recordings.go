package server

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"

	"argus/internal/access"
	"argus/internal/events"
	"argus/internal/motion"
	"argus/internal/recorder"
	"argus/internal/settings"
)

func (s *Server) recordingRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/recordings/status", s.need(access.Viewer, s.handleRecordingStatus))
	mux.Handle("GET /api/recordings/days", s.need(access.Viewer, s.handleRecordingDays))
	mux.Handle("GET /api/recordings/segments", s.need(access.Viewer, s.handleRecordingSegments))
	mux.Handle("GET /api/recordings/segments/{id}/video", s.need(access.Viewer, s.handleSegmentVideo))
	mux.Handle("GET /api/recordings/clip", s.need(access.Viewer, s.handleClip))
	mux.Handle("GET /api/motion/debug", s.need(access.Admin, s.handleMotionDebug))
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		mux.HandleFunc(method+" /api/recordings/", methodNotAllowed)
		mux.HandleFunc(method+" /api/motion/", methodNotAllowed)
	}
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "GET, HEAD")
	writeError(w, http.StatusMethodNotAllowed, "this address can only be read")
}

// MaxDownloads is how many recording downloads one device may have running at once.
const MaxDownloads = 3

type download struct {
	cancel context.CancelFunc
	device string
}

// startDownload registers a recording download so lowering or removing devices ends it, as with live video.
// It refuses with 429 when the device already has MaxDownloads running.
func (s *Server) startDownload(w http.ResponseWriter, r *http.Request) (context.Context, func(), bool) {
	device := deviceKey(current(r))
	ctx, cancel := context.WithCancel(r.Context())
	s.mu.Lock()
	n := 0
	for _, d := range s.downloads {
		if d.device == device {
			n++
		}
	}
	if n >= MaxDownloads {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("this device is already downloading %d recordings; wait for one to finish", MaxDownloads))
		return nil, nil, false
	}
	id := s.nextLive
	s.nextLive++
	s.downloads[id] = download{cancel: cancel, device: device}
	s.mu.Unlock()
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.downloads, id)
		s.mu.Unlock()
	}, true
}

// deviceKey names the device a session belongs to, for limits kept per device.
func deviceKey(sess session) string {
	if sess.caller.Local {
		return "this computer"
	}
	return "device " + sess.caller.DeviceID
}

// cutOff is a file that stops reading once its download was ended. It offers only Read and Seek, so the copy
// cannot be handed to the kernel (sendfile) past this check.
type cutOff struct {
	f   *os.File
	ctx context.Context
}

func (c cutOff) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.f.Read(p)
}

func (c cutOff) Seek(offset int64, whence int) (int64, error) { return c.f.Seek(offset, whence) }

func (s *Server) handleMotionDebug(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	cam := r.URL.Query().Get("camera")
	if !s.knownCamera(w, cam) {
		return
	}
	points := rec.MotionDebug(cam)
	stats := rec.MotionStats(cam)
	if points == nil {
		points = []motion.Point{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"camera": cam, "watching": rec.MotionWanted(cam), "motion": rec.MotionActive(cam),
		"points": points, "note": s.motionNote(cam),
		"events24h": s.motionEvents24h(cam), "maxRatio24h": stats.MaxRatio24h, "noFramesFor": stats.NoFramesFor,
	})
}

func (s *Server) recorderOr404(w http.ResponseWriter) *recorder.Recorder {
	rec := s.usedParts().Recorder
	if rec == nil {
		writeError(w, http.StatusNotFound, "recording is not set up yet")
	}
	return rec
}

func (s *Server) knownCamera(w http.ResponseWriter, id string) bool {
	if _, ok := s.cameras().cams[id]; !ok {
		writeError(w, http.StatusBadRequest, "unknown camera")
		return false
	}
	return true
}

// viewerRecording is what a viewer may know about one camera's recording: whether it is failing, never how much is
// kept or how far back it goes.
type viewerRecording struct {
	ID               string `json:"id"`
	RecordingProblem bool   `json:"recordingProblem"`
}

func (s *Server) handleRecordingStatus(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	st := rec.Status()
	cloudState, cloudDetail := "off", ""
	if f := s.usedParts().Cloud; f != nil {
		cloudState, cloudDetail = f()
	}
	out := map[string]any{
		"enabled": st.Enabled, "mode": st.Mode, "recordingNow": st.RecordingNow, "hasRecordings": st.HasRecordings,
		"cloud": cloudState, "diskLow": st.DiskLow,
	}
	admin := current(r).role.Allows(access.Admin)
	byID := map[string]recorder.CameraStatus{}
	for _, c := range st.Cameras {
		byID[c.ID] = c
	}
	cams := []recorder.CameraStatus{}
	seen := []viewerRecording{}
	for _, named := range s.cameraOrder() {
		c, ok := byID[named.ID]
		if !ok {
			continue
		}
		c.Oldest = timeOrNil(derefTime(c.Oldest))
		cams = append(cams, c)
		seen = append(seen, viewerRecording{ID: c.ID, RecordingProblem: c.RecordingProblem})
	}
	out["cameras"] = seen
	if admin {
		out["capBytes"], out["cameras"] = st.CapBytes, cams
		out["detail"], out["cloudDetail"] = st.Detail, cloudDetail
		out["usedBytes"], out["oldest"] = st.UsedBytes, timeOrNil(derefTime(st.Oldest))
		var free, total uint64
		if f := s.usedParts().Disk; f != nil {
			free, total = f()
		}
		out["diskFreeBytes"], out["diskTotalBytes"] = free, total
		room, ok := rec.Room()
		if !ok {
			room = 0
		}
		out["maxCapGB"] = room
		if f := s.usedParts().CloudUploads; f != nil && cloudState != "off" {
			last, waiting := f()
			out["cloudWaiting"] = waiting
			if at := timeOrNil(last); at != nil {
				out["cloudLastUpload"] = at
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRecordingDays(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	cam := r.URL.Query().Get("camera")
	if !s.knownCamera(w, cam) {
		return
	}
	days := rec.Days(cam)
	if days == nil {
		days = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": days})
}

var dayParam = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

type motionMark struct {
	ID   uint64    `json:"id"`
	Time time.Time `json:"time"`
}

type offlineSpan struct {
	Start time.Time  `json:"start"`
	End   *time.Time `json:"end"`
}

func (s *Server) handleRecordingSegments(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	q := r.URL.Query()
	cam, day := q.Get("camera"), q.Get("day")
	if !s.knownCamera(w, cam) {
		return
	}
	if _, err := time.Parse(time.DateOnly, day); err != nil || !dayParam.MatchString(day) {
		writeError(w, http.StatusBadRequest, "day must be a date like 2026-11-30")
		return
	}
	motion, offline := []motionMark{}, []offlineSpan{}
	if store := s.usedParts().Events; store != nil {
		list, _ := store.Query(events.Query{Day: day, Camera: cam, Limit: events.MaxLimit})
		for i := len(list) - 1; i >= 0; i-- {
			e := list[i]
			switch e.Kind {
			case events.Motion:
				motion = append(motion, motionMark{ID: e.ID, Time: e.Time})
			case events.Offline:
				offline = append(offline, offlineSpan{Start: e.Time})
			case events.Online:
				if n := len(offline); n > 0 && offline[n-1].End == nil {
					end := e.Time
					offline[n-1].End = &end
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"segments": rec.Segments(cam, day), "motion": motion, "offline": offline})
}

func (s *Server) handleSegmentVideo(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	f, seg, err := rec.Open(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "there is no such recording")
		return
	}
	defer f.Close()
	ctx, done, ok := s.startDownload(w, r)
	if !ok {
		return
	}
	defer done()
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r.WithContext(ctx), seg.ID+".mp4", seg.End, cutOff{f, ctx})
}

func (s *Server) handleClip(w http.ResponseWriter, r *http.Request) {
	rec := s.recorderOr404(w)
	if rec == nil {
		return
	}
	q := r.URL.Query()
	cam := q.Get("camera")
	if !s.knownCamera(w, cam) {
		return
	}
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "from and to must be times like 2026-11-30T04:00:00Z")
		return
	}
	segs, err := rec.Clip(cam, from, to)
	switch {
	case errors.Is(err, recorder.ErrNotFound):
		writeError(w, http.StatusNotFound, "nothing was recorded in that time")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, done, ok := s.startDownload(w, r)
	if !ok {
		return
	}
	defer done()
	if len(segs) == 1 {
		f, seg, err := rec.Open(segs[0].ID)
		if err != nil {
			s.logf("argus: a clip's recording %s could not be opened", segs[0].ID)
			writeError(w, http.StatusNotFound, "nothing was recorded in that time")
			return
		}
		defer f.Close()
		name := fmt.Sprintf("%s-%s.mp4", cam, seg.Start.In(s.loc()).Format("2006-01-02-150405"))
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeContent(w, r.WithContext(ctx), name, seg.End, cutOff{f, ctx})
		return
	}
	files := make([]*os.File, 0, len(segs))
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for _, seg := range segs {
		f, _, err := rec.Open(seg.ID)
		if err != nil {
			s.logf("argus: a clip's recording %s could not be opened, so the clip was not sent", seg.ID)
			writeError(w, http.StatusNotFound, "part of that time can no longer be read")
			return
		}
		files = append(files, f)
	}
	name := fmt.Sprintf("%s-%s.zip", cam, segs[0].Start.In(s.loc()).Format("2006-01-02-150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	zw := zip.NewWriter(w)
	for i, seg := range segs {
		local := seg.Start.In(s.loc())
		hdr := &zip.FileHeader{Name: local.Format("2006-01-02-150405") + ".mp4", Method: zip.Store, Modified: local}
		part, err := zw.CreateHeader(hdr)
		if err == nil {
			_, err = io.Copy(part, cutOff{files[i], ctx})
		}
		if err != nil {
			s.logf("argus: writing a clip stopped part-way: %v", err)
			panic(http.ErrAbortHandler)
		}
	}
	if err := zw.Close(); err != nil {
		s.logf("argus: writing a clip stopped part-way: %v", err)
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) loc() *time.Location {
	if s.cfg.Location != nil {
		return s.cfg.Location
	}
	return time.Local
}

// motionEvents24h counts camera cam's motion events of the last 24 hours, or nil when there is no event list.
func (s *Server) motionEvents24h(cam string) *int {
	h := s.usedParts().Events
	if h == nil {
		return nil
	}
	since := time.Now().Add(-24 * time.Hour)
	n := 0
	q := events.Query{Camera: cam, Kind: events.Motion, Limit: events.MaxLimit}
	for {
		list, more, err := h.Page(q)
		if err != nil {
			return nil
		}
		for _, e := range list {
			if e.Time.Before(since) {
				return &n
			}
			n++
		}
		if !more || len(list) == 0 {
			return &n
		}
		q.Before = list[len(list)-1].ID
	}
}

// motionNote says in the owner's words whether movement is looked for on camera cam and how it is guessed.
func (s *Server) motionNote(cam string) string {
	set := s.usedParts().Settings
	if set == nil {
		return motion.NoteFor(false, false)
	}
	cur := set.Get()
	c := cur.Cameras[cam]
	return motion.NoteFor(c.MotionAlerts, cur.Recording.Mode == settings.RecordOnMotion && c.Recording)
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
