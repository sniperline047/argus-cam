package recorder

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxClip is the longest span a clip may cover.
const MaxClip = 10 * time.Minute

var (
	idPattern   = regexp.MustCompile(`^([a-z0-9]+)-([0-9]{8}T[0-9]{6}(?:\.[0-9]{3})?Z)$`)
	dayPattern  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	filePattern = regexp.MustCompile(`^([0-9]{8}T[0-9]{6}Z)-([0-9]{1,4})\.mp4$`)
	// exactPattern names a segment by its first frame, to the millisecond, and its play length in milliseconds.
	exactPattern = regexp.MustCompile(`^([0-9]{8}T[0-9]{6}\.[0-9]{3}Z)-([0-9]{1,6})ms\.mp4$`)
)

// MaxLength is the longest a segment may be, in seconds; a file name claiming more is not believed.
const MaxLength = 120

// utcName is the start part of a segment's file name: its start in UTC, so names never repeat, even when the
// clocks go back and a local hour happens twice. The full name is <start>-<length in seconds>.mp4; the end is
// taken from the name, never from the file's modification time.
const utcName = "20060102T150405Z"

// exactName is the start part of a segment named by its first frame.
const exactName = "20060102T150405.000Z"

// ErrNotFound means no segment has the given id.
var ErrNotFound = errors.New("there is no such recording")

func segmentID(camera, name string) string { return camera + "-" + name }

// rebuild reads the recordings folder into the index and removes half-written segments. It never follows a
// symbolic link and ignores anything that is not a camera/day/HHMMSS.mp4 regular file.
func (r *Recorder) rebuild() {
	root := r.folder()
	if root == nil {
		return
	}
	index := map[string][]Segment{}
	for _, cam := range r.cameraIDs() {
		days, err := fs.ReadDir(root.FS(), cam)
		if err != nil {
			continue
		}
		for _, d := range days {
			if !d.IsDir() || !dayPattern.MatchString(d.Name()) {
				continue
			}
			dir := filepath.Join(cam, d.Name())
			files, err := fs.ReadDir(root.FS(), dir)
			if err != nil {
				continue
			}
			for _, f := range files {
				rel := filepath.Join(dir, f.Name())
				if !f.Type().IsRegular() {
					continue
				}
				if strings.HasSuffix(f.Name(), ".mp4.part") {
					_ = root.Remove(rel)
					continue
				}
				if !strings.HasSuffix(f.Name(), ".mp4") {
					continue
				}
				start, length, exact, ok := parseName(f.Name())
				if !ok {
					r.badName(rel)
					continue
				}
				info, err := f.Info()
				if err != nil {
					continue
				}
				index[cam] = append(index[cam], Segment{ID: segmentID(cam, f.Name()[:strings.Index(f.Name(), "-")]), Camera: cam,
					Day: start.In(r.opt.Location).Format(time.DateOnly), Start: start,
					End: start.Add(length), Bytes: info.Size(), file: f.Name(), dir: dir, exact: exact})
			}
		}
		slices.SortFunc(index[cam], func(a, b Segment) int { return a.Start.Compare(b.Start) })
	}
	r.mu.Lock()
	r.index = index
	r.mu.Unlock()
}

// badName reports once a file in the recordings whose name does not say when it starts and how long it is.
func (r *Recorder) badName(rel string) {
	r.mu.Lock()
	seen := r.badNames[rel]
	r.badNames[rel] = true
	r.mu.Unlock()
	if !seen {
		r.opt.Logf("argus: %s in the recordings is not a recording file this app wrote (its name gives no start and length); it is left out", rel)
	}
}

// Days lists the days with recordings for camera, newest first.
func (r *Recorder) Days(camera string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.index[camera] {
		if len(out) == 0 || out[len(out)-1] != s.Day {
			out = append(out, s.Day)
		}
	}
	slices.Reverse(out)
	return out
}

// Segments lists camera's segments on day, oldest first.
func (r *Recorder) Segments(camera, day string) []Segment {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Segment{}
	var covered time.Time
	for i, s := range r.index[camera] {
		if i > 0 && s.exact && covered.After(s.Start) {
			s.Skip = min(covered.Sub(s.Start), s.End.Sub(s.Start))
		}
		if s.End.After(covered) {
			covered = s.End
		}
		if s.Day == day {
			out = append(out, s)
		}
	}
	return out
}

// parseName reads a segment file name: the exact form "<first frame, UTC, ms>-<length>ms.mp4" written now, or the
// older "<request start, UTC>-<whole seconds>.mp4", whose times are only to the second.
func parseName(name string) (start time.Time, length time.Duration, exact, ok bool) {
	if m := exactPattern.FindStringSubmatch(name); m != nil {
		t, err := time.Parse(exactName, m[1])
		ms, _ := strconv.Atoi(m[2])
		if err != nil || ms < 1 || ms > MaxLength*1000 {
			return time.Time{}, 0, false, false
		}
		return t, time.Duration(ms) * time.Millisecond, true, true
	}
	if m := filePattern.FindStringSubmatch(name); m != nil {
		t, err := time.Parse(utcName, m[1])
		secs, _ := strconv.Atoi(m[2])
		if err != nil || secs < 1 || secs > MaxLength {
			return time.Time{}, 0, false, false
		}
		return t, time.Duration(secs) * time.Second, false, true
	}
	return time.Time{}, 0, false, false
}

// Lookup finds the segment with id.
func (r *Recorder) Lookup(id string) (Segment, error) {
	m := idPattern.FindStringSubmatch(id)
	if m == nil {
		return Segment{}, ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.index[m[1]] {
		if s.ID == id {
			return s, nil
		}
	}
	return Segment{}, ErrNotFound
}

// Open opens the segment with id for reading. The file is opened through the recordings folder itself, so no id
// and no symbolic link can reach a file outside it.
func (r *Recorder) Open(id string) (*os.File, Segment, error) {
	s, err := r.Lookup(id)
	if err != nil {
		return nil, Segment{}, err
	}
	root := r.folder()
	if root == nil {
		return nil, Segment{}, ErrNotFound
	}
	rel := r.Path(s)
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		r.forget([]Segment{s})
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, Segment{}, ErrNotFound
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, Segment{}, ErrNotFound
	}
	return f, s, nil
}

// Clip returns the segments of camera that overlap from..to, oldest first. The span must be positive and at most
// MaxClip.
func (r *Recorder) Clip(camera string, from, to time.Time) ([]Segment, error) {
	if !to.After(from) {
		return nil, errors.New("the end of a clip must come after its start")
	}
	if to.Sub(from) > MaxClip {
		return nil, fmt.Errorf("a clip can cover at most %d minutes", int(MaxClip/time.Minute))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Segment
	for _, s := range r.index[camera] {
		if s.End.After(from) && s.Start.Before(to) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

// Prune keeps every camera within its equal share of the space for recordings (ShareBytes): while a camera's
// recordings pass its share, its own oldest files are deleted. There is no time limit. A camera's newest file, the
// one being written (never in the index) and files still waiting for their motion-mode decision are never deleted.
func (r *Recorder) Prune() {
	share := r.ShareBytes()
	r.mu.Lock()
	pending := r.pendingLocked()
	var drop []Segment
	tooSmall := false
	for _, id := range r.cameraIDs() {
		list := r.index[id]
		var total int64
		for _, s := range list {
			total += s.Bytes
		}
		if share <= 0 || total <= share {
			continue
		}
		gone := map[string]bool{}
		for i, s := range list {
			if total <= share {
				break
			}
			if i == len(list)-1 || pending[s.ID] {
				continue
			}
			drop = append(drop, s)
			gone[s.ID] = true
			total -= s.Bytes
		}
		tooSmall = tooSmall || total > share
		if len(gone) > 0 {
			r.index[id] = slices.DeleteFunc(list, func(x Segment) bool { return gone[x.ID] })
		}
	}
	warnNow := tooSmall && !r.capWarn
	r.capWarn = tooSmall
	r.mu.Unlock()
	if warnNow {
		r.opt.Logf("argus: the space for recordings is too small for one recording file per camera; only the newest file of each camera is kept")
	}
	if len(drop) > 0 {
		r.remove(drop)
		r.opt.Logf("argus: deleted %d old recording file(s) to keep each camera within its share of the space", len(drop))
	}
}

// freeUp deletes the oldest recording files of all cameras together until at least need bytes are freed, for when
// the drive itself runs short. It keeps the same files Prune keeps. It returns how many files and bytes it deleted.
func (r *Recorder) freeUp(need uint64) (int, uint64) {
	r.mu.Lock()
	pending := r.pendingLocked()
	var all []Segment
	for _, list := range r.index {
		if len(list) > 1 {
			all = append(all, list[:len(list)-1]...)
		}
	}
	slices.SortFunc(all, func(a, b Segment) int { return a.Start.Compare(b.Start) })
	var drop []Segment
	var freed uint64
	gone := map[string]bool{}
	for _, s := range all {
		if freed >= need {
			break
		}
		if pending[s.ID] {
			continue
		}
		drop = append(drop, s)
		gone[s.ID] = true
		freed += uint64(s.Bytes)
	}
	for id, list := range r.index {
		r.index[id] = slices.DeleteFunc(list, func(x Segment) bool { return gone[x.ID] })
	}
	r.mu.Unlock()
	r.remove(drop)
	return len(drop), freed
}

// remove deletes files already taken out of the index, and their day folders once empty, except today's.
func (r *Recorder) remove(drop []Segment) {
	root := r.folder()
	if root == nil {
		return
	}
	today := r.opt.Now().In(r.opt.Location).Format(time.DateOnly)
	for _, s := range drop {
		_ = root.Remove(r.Path(s))
		if filepath.Base(s.dir) != today {
			_ = root.Remove(s.dir)
		}
	}
}

// ReconcileEvery is how often the regular pass looks for recording files that went missing from the drive.
const ReconcileEvery = 10 * time.Minute

// Reconcile takes recording files that are no longer on the drive out of the list and the space figures. It only
// asks the drive whether each file still exists, so it is cheap, but it is still run at most every ReconcileEvery.
func (r *Recorder) Reconcile() {
	root := r.folder()
	if root == nil {
		return
	}
	r.mu.Lock()
	var all []Segment
	for _, list := range r.index {
		all = append(all, list...)
	}
	r.mu.Unlock()
	var gone []Segment
	for _, s := range all {
		if _, err := root.Lstat(r.Path(s)); errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, s)
		}
	}
	r.forget(gone)
}

// forget takes segments whose files are gone out of the index, with one log line.
func (r *Recorder) forget(gone []Segment) {
	if len(gone) == 0 {
		return
	}
	drop := map[string]bool{}
	for _, s := range gone {
		drop[s.ID] = true
	}
	n := 0
	r.mu.Lock()
	for id, list := range r.index {
		before := len(list)
		r.index[id] = slices.DeleteFunc(list, func(x Segment) bool { return drop[x.ID] })
		n += before - len(r.index[id])
	}
	r.mu.Unlock()
	if n > 0 {
		r.opt.Logf("argus: %d recording file(s) had gone from the drive; they are no longer listed", n)
	}
}

// Path returns the path of a segment relative to the recordings folder.
func (r *Recorder) Path(s Segment) string {
	return filepath.Join(s.dir, s.file)
}

// OpenSegment opens s, as Open does for an id.
func (r *Recorder) OpenSegment(s Segment) (*os.File, error) {
	f, _, err := r.Open(s.ID)
	return f, err
}

// Covers reports whether a finished segment of camera id holds the moment t.
func (r *Recorder) Covers(id string, t time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.index[id]
	i, _ := slices.BinarySearchFunc(list, t, func(x Segment, t time.Time) int { return x.Start.Compare(t) })
	if i < len(list) && list[i].Start.Equal(t) {
		return true
	}
	for j := i - 1; j >= 0 && j >= i-2; j-- {
		if !list[j].Start.After(t) && t.Before(list[j].End) {
			return true
		}
	}
	return false
}
