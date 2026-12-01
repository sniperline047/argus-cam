// Package roster keeps the list of cameras in a private JSON file in the state folder, so cameras are added,
// changed and removed in the app instead of in the settings file. The first time the app starts, the cameras
// listed in the settings file are copied in; after that the file is the only list.
package roster

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"argus/internal/aside"
	"argus/internal/config"
)

// MaxCameras is how many cameras the list may hold.
const MaxCameras = 16

// ErrFull is returned by Add when the list already holds MaxCameras cameras.
var ErrFull = fmt.Errorf("there are already %d cameras", MaxCameras)

// ErrUnknown is returned for a camera id that is not in the list.
var ErrUnknown = errors.New("unknown camera")

// Options describe the camera list. Path is required.
//
// Listed are the cameras the settings file lists, used only when there is no list yet, or the list cannot be read;
// ListedProblem is what is wrong with those lines, and StillListed whether the settings file has any such line.
// Routers are the routers a camera may hang off. Taken, if set, reports whether a camera id still has something
// left on disk (recordings), so that id is skipped when a new camera is numbered.
type Options struct {
	Path          string
	Listed        []config.Camera
	ListedProblem error
	StillListed   bool
	Routers       []config.Router
	Taken         func(id string) bool
	Logf          func(format string, args ...any)
}

// Store is the camera list. It is safe for concurrent use.
type Store struct {
	opt Options

	mu       sync.Mutex
	cams     []config.Camera
	next     int
	warnings []string
}

type entry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	HardwareID string `json:"hardwareId,omitempty"`
	TuyaID     string `json:"tuyaId,omitempty"`
	Router     string `json:"router,omitempty"`
}

type file struct {
	Next    int     `json:"next"`
	Cameras []entry `json:"cameras"`
}

var idPattern = regexp.MustCompile(`^cam([1-9][0-9]{0,8})$`)

// Number returns n for the camera id "cam<n>", and false for anything else.
func Number(id string) (int, bool) {
	m := idPattern.FindStringSubmatch(id)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// Open loads the camera list. With no file yet, the cameras listed in the settings file are copied in under the
// same ids and the file is written; that is refused when those lines have a mistake in them. A file that cannot be
// read is kept aside as <path>.damaged-<time>; the cameras listed in the settings file are then used again, or none
// when it lists none, and either way a warning is kept for Warnings, so the list is never emptied silently.
func Open(opt Options) (*Store, error) {
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	s := &Store{opt: opt, next: 1}
	data, err := os.ReadFile(opt.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if opt.ListedProblem != nil {
			return nil, opt.ListedProblem
		}
		s.adopt(opt.Listed)
		if err := s.saveLocked(s.cams, s.next); err != nil {
			return nil, err
		}
		if len(s.cams) > 0 {
			opt.Logf("argus: the %d %s listed in the settings file %s copied into the app's own camera list; from now on cameras are added, changed and removed in the app, and the CAMERA_ lines in the settings file are no longer read",
				len(s.cams), plural(len(s.cams), "camera", "cameras"), plural(len(s.cams), "was", "were"))
		} else {
			opt.Logf("argus: there are no cameras yet; an admin can add the first one in the app")
		}
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("reading the camera list: %w", err)
	}
	if info, err := os.Stat(opt.Path); err == nil && info.Mode().Perm() != 0o600 {
		if err := os.Chmod(opt.Path, 0o600); err != nil {
			return nil, fmt.Errorf("making the camera list private: %w", err)
		}
		opt.Logf("argus: the camera list could be read by other users; it is now private")
	}
	cams, next, err := s.parse(data)
	if err == nil {
		s.cams, s.next = cams, next
		if opt.StillListed {
			opt.Logf("argus: the settings file still has CAMERA_ lines; they are no longer read, because the cameras are now kept in the app. You can delete those lines")
		}
		return s, nil
	}
	kept, aerr := aside.Move(opt.Path)
	if aerr != nil {
		return nil, aerr
	}
	switch {
	case opt.ListedProblem != nil:
		s.warn("the camera list could not be read (%v); it was kept as %s. The cameras in the settings file could not be used either (%v), so there are no cameras now; add them again in the app",
			err, filepath.Base(kept), opt.ListedProblem)
	case len(opt.Listed) > 0:
		s.adopt(opt.Listed)
		s.warn("the camera list could not be read (%v); it was kept as %s. The %d %s listed in the settings file %s in use again; a camera added in the app since then has to be added again",
			err, filepath.Base(kept), len(s.cams), plural(len(s.cams), "camera", "cameras"), plural(len(s.cams), "is", "are"))
	default:
		s.warn("the camera list could not be read (%v); it was kept as %s. There are no cameras now; add them again in the app", err, filepath.Base(kept))
	}
	if err := s.saveLocked(s.cams, s.next); err != nil {
		return nil, err
	}
	return s, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (s *Store) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.warnings = append(s.warnings, msg)
	s.opt.Logf("argus: %s", msg)
}

// adopt takes the cameras listed in the settings file as the list, under the ids they have there.
func (s *Store) adopt(listed []config.Camera) {
	s.cams, s.next = nil, 1
	for _, c := range listed {
		n, ok := Number(c.ID)
		if !ok || slices.ContainsFunc(s.cams, func(x config.Camera) bool { return x.ID == c.ID }) {
			continue
		}
		s.cams = append(s.cams, c)
		s.next = max(s.next, n+1)
	}
}

// parse reads the file's contents, refusing anything that does not hold together as a camera list.
func (s *Store) parse(data []byte) ([]config.Camera, int, error) {
	var f file
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&f); err != nil {
		return nil, 0, errors.New("it is not a complete list")
	}
	if dec.More() {
		return nil, 0, errors.New("it holds more than one list")
	}
	next := max(f.Next, 1)
	var cams []config.Camera
	for _, e := range f.Cameras {
		n, ok := Number(e.ID)
		if !ok {
			return nil, 0, fmt.Errorf("%q is not a camera id", e.ID)
		}
		if slices.ContainsFunc(cams, func(c config.Camera) bool { return c.ID == e.ID }) {
			return nil, 0, fmt.Errorf("%s is listed twice", e.ID)
		}
		name := strings.TrimSpace(e.Name)
		if name == "" || len(name) > 200 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, 0, fmt.Errorf("%s has no usable name", e.ID)
		}
		if e.Address == "" || len(e.Address) > 253 || strings.IndexFunc(e.Address, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return nil, 0, fmt.Errorf("%s has no usable address", e.ID)
		}
		mac := ""
		if e.HardwareID != "" {
			hw, err := net.ParseMAC(e.HardwareID)
			if err != nil || len(hw) != 6 {
				return nil, 0, fmt.Errorf("%s has an unreadable hardware address", e.ID)
			}
			mac = hw.String()
		}
		router := e.Router
		if router != "" && !slices.ContainsFunc(s.opt.Routers, func(r config.Router) bool { return r.ID == router }) {
			s.opt.Logf("argus: %s was linked to a router that the settings file no longer lists; the link is dropped", name)
			router = ""
		}
		cams = append(cams, config.Camera{ID: e.ID, Name: name, IP: e.Address, MAC: mac, TuyaID: e.TuyaID, Router: router})
		next = max(next, n+1)
	}
	return cams, next, nil
}

// Cameras returns a copy of the list, with each camera's saved address.
func (s *Store) Cameras() []config.Camera {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cams)
}

// Warnings lists problems found when opening, in plain words.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.warnings)
}

// NextID returns the id the next added camera gets. Ids count up and are never used twice.
func (s *Store) NextID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return "cam" + strconv.Itoa(s.freeLocked())
}

func (s *Store) freeLocked() int {
	n := s.next
	for s.opt.Taken != nil && s.opt.Taken("cam"+strconv.Itoa(n)) {
		n++
	}
	return n
}

// Add appends a camera and saves the list. Its ID must be the one NextID gives, so the caller can set the rest of
// the app up for that id before the list is saved. When saving fails the list is unchanged.
func (s *Store) Add(c config.Camera) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cams) >= MaxCameras {
		return ErrFull
	}
	n := s.freeLocked()
	if c.ID != "cam"+strconv.Itoa(n) {
		return fmt.Errorf("saving the camera list: the new camera must be %s, not %q", "cam"+strconv.Itoa(n), c.ID)
	}
	next := append(slices.Clone(s.cams), c)
	if err := s.saveLocked(next, n+1); err != nil {
		return err
	}
	s.cams, s.next = next, n+1
	return nil
}

// SetAddress changes the saved address of camera id and saves the list. When saving fails the list is unchanged.
func (s *Store) SetAddress(id, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.cams, func(c config.Camera) bool { return c.ID == id })
	if i < 0 {
		return ErrUnknown
	}
	next := slices.Clone(s.cams)
	next[i].IP = address
	if err := s.saveLocked(next, s.next); err != nil {
		return err
	}
	s.cams = next
	return nil
}

// Remove takes camera id out of the list and saves it. Its id is not given out again. When saving fails the list
// is unchanged.
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.cams, func(c config.Camera) bool { return c.ID == id })
	if i < 0 {
		return ErrUnknown
	}
	next := slices.Delete(slices.Clone(s.cams), i, i+1)
	if err := s.saveLocked(next, s.next); err != nil {
		return err
	}
	s.cams = next
	return nil
}

// saveLocked writes the list to a temporary file, flushes it and renames it over the old one, so a power cut
// leaves either the old list or the new one.
func (s *Store) saveLocked(cams []config.Camera, next int) error {
	f := file{Next: next, Cameras: []entry{}}
	for _, c := range cams {
		f.Cameras = append(f.Cameras, entry{ID: c.ID, Name: c.Name, Address: c.IP, HardwareID: c.MAC, TuyaID: c.TuyaID, Router: c.Router})
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("saving the camera list: %w", err)
	}
	dir := filepath.Dir(s.opt.Path)
	tmp, err := os.CreateTemp(dir, ".cameras-*")
	if err != nil {
		return fmt.Errorf("saving the camera list: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the camera list: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the camera list: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flushing the camera list to disk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("saving the camera list: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.opt.Path); err != nil {
		return fmt.Errorf("saving the camera list: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
