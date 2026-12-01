package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"argus/internal/access"
	"argus/internal/camadmin"
	"argus/internal/camcheck"
	"argus/internal/config"
)

// CameraAdmin adds, changes and removes cameras while the app runs; *camadmin.Manager is one. Its errors are
// camadmin's: ErrAway, ErrUnknown, ErrFull, ErrSearch, *Refused and *Failed.
type CameraAdmin interface {
	Search(ctx context.Context) ([]camadmin.Found, error)
	Test(ctx context.Context, address string) (camcheck.Result, error)
	Add(ctx context.Context, address, name, by string) (config.Camera, camcheck.Result, error)
	Move(ctx context.Context, id, address, by string) (camcheck.Result, error)
	Remove(ctx context.Context, id, by string) (int64, error)
}

// cameraWait bounds one search, test, add or address change.
const cameraWait = 60 * time.Second

// Sentences the camera routes answer with.
const (
	CamerasNotSetUp = "cameras cannot be added or removed in this copy of the app"
	CameraBusy      = "this device is already looking for a camera or checking one; wait for that to finish"
	CameraNotSaved  = "the change could not be made, and nothing was changed; try again"
)

func (s *Server) cameraRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/cameras/search", s.need(access.Admin, s.handleCameraSearch))
	mux.Handle("POST /api/cameras/test", s.need(access.Admin, s.handleCameraTest))
	mux.Handle("POST /api/cameras", s.need(access.Admin, s.handleCameraAdd))
	mux.Handle("PATCH /api/cameras/{id}", s.need(access.Admin, s.handleCameraMove))
	mux.Handle("DELETE /api/cameras/{id}", s.need(access.Admin, s.handleCameraRemove))
}

// cameraAdmin returns the camera manager, or answers that there is none.
func (s *Server) cameraAdmin(w http.ResponseWriter) CameraAdmin {
	admin := s.usedParts().Cameras
	if admin == nil {
		writeError(w, http.StatusServiceUnavailable, CamerasNotSetUp)
	}
	return admin
}

// oneAtATime lets a device run one search or camera test at a time; a second one is answered with 429.
func (s *Server) oneAtATime(w http.ResponseWriter, r *http.Request) (done func(), ok bool) {
	device := deviceKey(current(r))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.testing[device] {
		writeError(w, http.StatusTooManyRequests, CameraBusy)
		return nil, false
	}
	s.testing[device] = true
	return func() {
		s.mu.Lock()
		delete(s.testing, device)
		s.mu.Unlock()
	}, true
}

// cameraContext is a request's context for camera work: bounded, and not ended by the page going away, so a change
// that has begun is always finished.
func cameraContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), cameraWait)
}

// cameraError answers a refused camera request.
func (s *Server) cameraError(w http.ResponseWriter, err error) {
	var refused *camadmin.Refused
	var failed *camadmin.Failed
	switch {
	case errors.Is(err, camadmin.ErrAway):
		writeError(w, http.StatusConflict, camadmin.Away)
	case errors.Is(err, camadmin.ErrUnknown):
		writeError(w, http.StatusNotFound, "unknown camera")
	case errors.Is(err, camadmin.ErrFull):
		writeError(w, http.StatusConflict, camadmin.ErrFull.Error())
	case errors.Is(err, camadmin.ErrSearch):
		writeError(w, http.StatusBadGateway, camadmin.ErrSearch.Error())
	case errors.As(err, &failed):
		writeJSON(w, http.StatusConflict, map[string]any{"error": failed.Error(), "checks": failed.Result.Checks})
	case errors.As(err, &refused) && refused.Conflict:
		writeError(w, http.StatusConflict, refused.Reason)
	case errors.As(err, &refused):
		writeError(w, http.StatusBadRequest, refused.Reason)
	default:
		s.logf("argus: %v", err)
		writeError(w, http.StatusInternalServerError, CameraNotSaved)
	}
}

// cameraBody reads a request's JSON into v, refusing unknown fields.
func cameraBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, `send the camera's address as JSON, like {"address": "192.168.1.20"}`)
		return false
	}
	return true
}

func (s *Server) handleCameraSearch(w http.ResponseWriter, r *http.Request) {
	admin := s.cameraAdmin(w)
	if admin == nil {
		return
	}
	done, ok := s.oneAtATime(w, r)
	if !ok {
		return
	}
	defer done()
	ctx, cancel := cameraContext(r)
	defer cancel()
	found, err := admin.Search(ctx)
	if err != nil {
		s.cameraError(w, err)
		return
	}
	if found == nil {
		found = []camadmin.Found{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": found})
}

func (s *Server) handleCameraTest(w http.ResponseWriter, r *http.Request) {
	admin := s.cameraAdmin(w)
	if admin == nil {
		return
	}
	var in struct {
		Address string `json:"address"`
	}
	if !cameraBody(w, r, &in) {
		return
	}
	done, ok := s.oneAtATime(w, r)
	if !ok {
		return
	}
	defer done()
	ctx, cancel := cameraContext(r)
	defer cancel()
	res, err := admin.Test(ctx, in.Address)
	if err != nil {
		s.cameraError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// cameraEntry answers with camera id as GET /api/cameras lists it for an admin.
func (s *Server) cameraEntry(w http.ResponseWriter, status int, id string) {
	for _, item := range s.cameraItems(true, s.ready()) {
		if item.ID == id {
			writeJSON(w, status, item)
			return
		}
	}
	writeError(w, http.StatusNotFound, "unknown camera")
}

func (s *Server) handleCameraAdd(w http.ResponseWriter, r *http.Request) {
	admin := s.cameraAdmin(w)
	if admin == nil {
		return
	}
	var in struct {
		Address string `json:"address"`
		Name    string `json:"name"`
	}
	if !cameraBody(w, r, &in) {
		return
	}
	done, ok := s.oneAtATime(w, r)
	if !ok {
		return
	}
	defer done()
	ctx, cancel := cameraContext(r)
	defer cancel()
	cam, _, err := admin.Add(ctx, in.Address, in.Name, describe(current(r)))
	if err != nil {
		s.cameraError(w, err)
		return
	}
	s.cameraEntry(w, http.StatusCreated, cam.ID)
}

func (s *Server) handleCameraMove(w http.ResponseWriter, r *http.Request) {
	admin := s.cameraAdmin(w)
	if admin == nil {
		return
	}
	id := r.PathValue("id")
	if _, ok := s.cameras().cams[id]; !ok {
		writeError(w, http.StatusNotFound, "unknown camera")
		return
	}
	var in struct {
		Address string `json:"address"`
	}
	if !cameraBody(w, r, &in) {
		return
	}
	done, ok := s.oneAtATime(w, r)
	if !ok {
		return
	}
	defer done()
	ctx, cancel := cameraContext(r)
	defer cancel()
	if _, err := admin.Move(ctx, id, in.Address, describe(current(r))); err != nil {
		s.cameraError(w, err)
		return
	}
	s.cameraEntry(w, http.StatusOK, id)
}

func (s *Server) handleCameraRemove(w http.ResponseWriter, r *http.Request) {
	admin := s.cameraAdmin(w)
	if admin == nil {
		return
	}
	id := r.PathValue("id")
	ctx, cancel := cameraContext(r)
	defer cancel()
	deleted, err := admin.Remove(ctx, id, describe(current(r)))
	if err != nil {
		s.cameraError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": id, "recordingsDeletedBytes": deleted})
}
