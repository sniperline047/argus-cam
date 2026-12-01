// Package events keeps an append-only record of what happened: motion, cameras going quiet and coming back,
// routers not answering. It is one JSON line per event in a private file that never grows past a size cap.
package events

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"argus/internal/aside"
)

// Kind is what sort of thing happened.
type Kind string

const (
	Motion     Kind = "motion"
	Offline    Kind = "offline"
	Online     Kind = "online"
	RouterDown Kind = "router_down"
	RouterUp   Kind = "router_up"
	// DiskLow means recording stopped because the state folder's drive is nearly full; DiskOK that it resumed.
	DiskLow Kind = "disk_low"
	DiskOK  Kind = "disk_ok"
	// RecordingProblem means a camera's recording failed several times in a row; RecordingOK that it works again.
	RecordingProblem Kind = "recording_problem"
	RecordingOK      Kind = "recording_ok"
	// CameraAdded, CameraChanged and CameraRemoved record an admin adding a camera, changing its address by hand
	// and removing it.
	CameraAdded   Kind = "camera_added"
	CameraChanged Kind = "camera_changed"
	CameraRemoved Kind = "camera_removed"
)

// Kinds lists every kind, in a fixed order.
var Kinds = []Kind{Motion, Offline, Online, RouterDown, RouterUp, DiskLow, DiskOK, RecordingProblem, RecordingOK,
	CameraAdded, CameraChanged, CameraRemoved}

// Valid reports whether k is one of the known kinds.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// Event is one thing that happened. Camera and Router are IDs from the settings file and may be empty. Detail is
// meant for the owner (it may give a cause in technical words) and is shown to admins only.
type Event struct {
	ID     uint64    `json:"id"`
	Time   time.Time `json:"time"`
	Kind   Kind      `json:"kind"`
	Camera string    `json:"camera,omitempty"`
	// CameraName is the camera's name when an admin added, changed or removed it, so the event can still be read
	// after the camera has left the list. Unlike Detail it is not private.
	CameraName string `json:"cameraName,omitempty"`
	Router     string `json:"router,omitempty"`
	Detail     string `json:"detail,omitempty"`
	// End is when an event that lasts, such as motion, finished; nil while it goes on or for instant events.
	End *time.Time `json:"end,omitempty"`
	// EndUnknown is set on a motion event that was still going on when the app stopped; its End is then its start.
	EndUnknown bool `json:"endUnknown,omitempty"`
}

// DefaultLimit and MaxLimit bound how many events one Query returns.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// Query selects events. Zero fields match everything. Day is a local date such as "2026-11-30".
// Before, when not zero, returns only events older than that ID, for reading page after page.
type Query struct {
	Day    string
	Camera string
	Kind   Kind
	Limit  int
	Before uint64
}

// Unresolved reads, from the events kept, what was still wrong when the app last stopped: each camera whose latest
// offline, online, router_down or router_up event (its own, or its router's) says it is offline, with the time of
// that event, and each router whose latest router event is router_down. routers maps camera ids to router ids.
func (s *Store) Unresolved(routers map[string]string) (offline map[string]time.Time, routersDown []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latestRouter := map[string]Event{}
	latestCamera := map[string]Event{}
	for _, e := range s.events {
		switch e.Kind {
		case RouterDown, RouterUp:
			if e.Router != "" {
				latestRouter[e.Router] = e
			}
		case Offline, Online:
			if e.Camera != "" {
				latestCamera[e.Camera] = e
			}
		}
	}
	offline = map[string]time.Time{}
	for cam, router := range routers {
		last, ok := latestCamera[cam]
		if r, rok := latestRouter[router]; rok && router != "" && (!ok || r.ID > last.ID) {
			last, ok = r, true
		}
		if ok && (last.Kind == Offline || last.Kind == RouterDown) {
			offline[cam] = last.Time
		}
	}
	for id, e := range latestRouter {
		if e.Kind == RouterDown {
			routersDown = append(routersDown, id)
		}
	}
	slices.Sort(routersDown)
	return offline, routersDown
}

// Store is the event file and an in-memory copy of it. It is safe for concurrent use.
type Store struct {
	path string
	max  int64
	loc  *time.Location

	logf func(format string, args ...any)

	mu       sync.Mutex
	events   []Event
	size     int64
	nextID   uint64
	warnings []string
}

// Open is OpenLogged without a log.
func Open(path string, maxBytes int64, loc *time.Location) (*Store, error) {
	return OpenLogged(path, maxBytes, loc, nil)
}

var idInLine = regexp.MustCompile(`"id"\s*:\s*(\d+)`)

// OpenLogged loads the events at path, creating the file when it is missing. maxBytes caps the file: when it is
// reached, the oldest half of the events is dropped, at open as well as when adding. Dates in queries are read in
// loc (time.Local if nil). Opening never rewrites good data: if any line cannot be read, such as a half-written
// last line after a power cut, the original file is kept as <path>.damaged-<time>, a clean file goes in its
// place and a warning is kept for /api/system. Ids keep counting up from the highest id seen, even in such lines.
func OpenLogged(path string, maxBytes int64, loc *time.Location, logf func(format string, args ...any)) (*Store, error) {
	if maxBytes < 1 {
		return nil, fmt.Errorf("event list size limit must be at least 1 byte, not %d", maxBytes)
	}
	if loc == nil {
		loc = time.Local
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := &Store{path: path, max: maxBytes, loc: loc, nextID: 1, logf: logf}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading the event list: %w", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			return nil, fmt.Errorf("creating the event list: %w", err)
		}
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0o600 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("making the event list private: %w", err)
		}
		logf("argus: the event list could be read by other users; it is now private")
	}
	skipped := 0
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e Event
		if json.Unmarshal(line, &e) != nil || e.ID == 0 || !e.Kind.Valid() {
			skipped++
			for _, m := range idInLine.FindAllSubmatch(line, -1) {
				if n, err := strconv.ParseUint(string(m[1]), 10, 64); err == nil && n >= s.nextID {
					s.nextID = n + 1
				}
			}
			continue
		}
		s.events = append(s.events, e)
		if e.ID >= s.nextID {
			s.nextID = e.ID + 1
		}
	}
	sort.SliceStable(s.events, func(i, j int) bool { return s.events[i].ID < s.events[j].ID })
	s.events = lastPerID(s.events)
	s.size = int64(len(data))
	switch {
	case skipped > 0:
		kept, err := aside.Move(path)
		if err != nil {
			return nil, err
		}
		if err := s.rewrite(s.events); err != nil {
			return nil, err
		}
		msg := fmt.Sprintf("the event list had %d unreadable %s; the original was kept as %s and the rest is in use", skipped, plural(skipped, "line", "lines"), filepath.Base(kept))
		s.warnings = append(s.warnings, msg)
		logf("argus: %s", msg)
	case len(data) > 0 && data[len(data)-1] != '\n':
		if err := s.appendBytes([]byte{'\n'}); err != nil {
			return nil, err
		}
	}
	for s.size > s.max && len(s.events) > 0 {
		if err := s.rewrite(s.events[(len(s.events)+1)/2:]); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// CloseUnended ends every motion event left open by an earlier run, and is called once when the app starts: nothing
// is watching such an event any more, so it would otherwise show as going on for ever. Its end is set to its start
// and marked as not known.
func (s *Store) CloseUnended() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.events {
		if e := &s.events[i]; e.Kind == Motion && e.End == nil {
			t := e.Time
			e.End, e.EndUnknown = &t, true
			n++
		}
	}
	if n == 0 {
		return nil
	}
	if err := s.rewrite(s.events); err != nil {
		return err
	}
	for s.size > s.max && len(s.events) > 1 {
		if err := s.rewrite(s.events[(len(s.events)+1)/2:]); err != nil {
			return err
		}
	}
	s.logf("argus: %d %s still going on when the app last stopped; %s marked as ended at %s start, end not known",
		n, plural(n, "motion event was", "motion events were"), plural(n, "it is", "they are"), plural(n, "its", "their"))
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Warnings lists problems found when opening, in plain words.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

func (s *Store) appendBytes(b []byte) error {
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("opening the event list: %w", err)
	}
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return fmt.Errorf("writing the event list: %w", errors.Join(werr, cerr))
	}
	s.size += int64(len(b))
	return nil
}

// lastPerID keeps, for each id, the last line written for it, in id order.
func lastPerID(list []Event) []Event {
	out := list[:0]
	for _, e := range list {
		if n := len(out); n > 0 && out[n-1].ID == e.ID {
			out[n-1] = e
			continue
		}
		out = append(out, e)
	}
	return out
}

// SetEnd records when the event with id ended, by appending its line again with End set; the file stays
// append-only and readers take the last line for an id.
func (s *Store) SetEnd(id uint64, end time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := slices.BinarySearchFunc(s.events, id, func(e Event, id uint64) int { return cmp.Compare(e.ID, id) })
	if !ok {
		return fmt.Errorf("recording the end of event %d: there is no such event", id)
	}
	e := s.events[i]
	t := end.UTC().Truncate(time.Second)
	e.End = &t
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("recording the end of an event: %w", err)
	}
	line = append(line, '\n')
	s.events[i] = e
	if s.size+int64(len(line)) <= s.max {
		return s.appendBytes(line)
	}
	if err := s.rewrite(s.events); err != nil {
		return err
	}
	for s.size > s.max && len(s.events) > 1 {
		if err := s.rewrite(s.events[(len(s.events)+1)/2:]); err != nil {
			return err
		}
	}
	return nil
}

// Add records e, filling in its ID, and its time when e.Time is zero, and returns the stored event.
func (s *Store) Add(e Event) (Event, error) {
	if !e.Kind.Valid() {
		return Event{}, fmt.Errorf("recording an event: unknown kind %q", e.Kind)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Time = e.Time.UTC().Truncate(time.Second)
	e.ID = s.nextID
	line, err := json.Marshal(e)
	if err != nil {
		return Event{}, fmt.Errorf("recording an event: %w", err)
	}
	line = append(line, '\n')
	for s.size+int64(len(line)) > s.max && len(s.events) > 0 {
		if err := s.rewrite(s.events[(len(s.events)+1)/2:]); err != nil {
			return Event{}, err
		}
	}
	if err := s.appendBytes(line); err != nil {
		return Event{}, err
	}
	s.nextID++
	s.events = append(s.events, e)
	return e, nil
}

// Query returns matching events, newest first by id, at most q.Limit (DefaultLimit when zero, never past MaxLimit).
func (s *Store) Query(q Query) ([]Event, error) {
	list, _, err := s.Page(q)
	return list, err
}

// Page is Query that also reports whether older matching events exist beyond the ones returned.
func (s *Store) Page(q Query) ([]Event, bool, error) {
	if q.Kind != "" && !q.Kind.Valid() {
		return nil, false, fmt.Errorf("unknown kind %q", q.Kind)
	}
	var day time.Time
	if q.Day != "" {
		d, err := time.ParseInLocation(time.DateOnly, q.Day, s.loc)
		if err != nil {
			return nil, false, fmt.Errorf("the day %q is not a date like 2026-11-30", q.Day)
		}
		day = d
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)

	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Event{}
	for i := len(s.events) - 1; i >= 0 && len(out) <= limit; i-- {
		e := s.events[i]
		switch {
		case q.Before != 0 && e.ID >= q.Before:
			continue
		case q.Camera != "" && e.Camera != q.Camera:
			continue
		case q.Kind != "" && e.Kind != q.Kind:
			continue
		case !day.IsZero():
			y, m, d := e.Time.In(s.loc).Date()
			if !time.Date(y, m, d, 0, 0, 0, 0, s.loc).Equal(day) {
				continue
			}
		}
		out = append(out, e)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// rewrite replaces the file with keep, atomically, and makes keep the in-memory list.
func (s *Store) rewrite(keep []Event) error {
	var buf bytes.Buffer
	for _, e := range keep {
		line, err := json.Marshal(e)
		if err != nil {
			return fmt.Errorf("rewriting the event list: %w", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".events-*")
	if err != nil {
		return fmt.Errorf("rewriting the event list: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("rewriting the event list: %w", err)
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return fmt.Errorf("rewriting the event list: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flushing the event list to disk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("rewriting the event list: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("rewriting the event list: %w", err)
	}
	if d, err := os.Open(filepath.Dir(s.path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	s.events = append([]Event(nil), keep...)
	s.size = int64(buf.Len())
	return nil
}
