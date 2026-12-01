// Package recorder saves each camera's video in fixed-length MP4 segments, keeps an index of them and deletes old
// ones. It reads the video engine's MP4 stream over its private socket; nothing is decoded or re-encoded.
package recorder

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"argus/internal/config"
	"argus/internal/fmp4"
	"argus/internal/settings"
)

// Defaults for Options left at zero.
const (
	DefaultSegment = 60 * time.Second
	DefaultMinFree = 1 << 30
)

// Fetch asks the video engine for path with query and returns the response body. A status other than 200 is an error.
type Fetch func(ctx context.Context, path string, query url.Values) (io.ReadCloser, error)

// Options configure a Recorder. Root, Cameras, Location, Settings, AtHome, Live, Fetch and Logf are required.
type Options struct {
	// Root is the recordings folder: <Root>/<camera>/<YYYY-MM-DD>/<HHMMSS>.mp4, local time in the names.
	Root     string
	Cameras  []config.Camera
	Location *time.Location
	// Stream is "sd" or "hd". Audio keeps the cameras' sound, repacked by the engine as FLAC.
	Stream  string
	Audio   bool
	Segment time.Duration
	// CapBytes, when not zero, replaces the space all recordings may use; otherwise it is the settings' capGB.
	CapBytes int64
	// MinFree is the free space kept on the drive (DefaultMinFree when zero): under it the oldest recordings of
	// all cameras are deleted, and recording stops while that cannot free enough.
	MinFree  uint64
	Settings func() settings.Settings
	AtHome   func() bool
	// Live reports whether a camera may be recorded now; false while it is known to be offline.
	Live  func(cameraID string) bool
	Fetch Fetch
	// Free reports free bytes on the drive holding a folder.
	Free func(path string) (uint64, error)
	// OnMotion, if set, hears when movement starts (true) and ends (false) at a camera.
	OnMotion func(cameraID string, started bool, at time.Time)
	// OnMotionSegment, if set, gets each kept segment that has movement in it, with its full path.
	OnMotionSegment func(s Segment, path string)
	// OnProblem, if set, hears once when a camera's segments keep failing (with a plain reason), and once with an
	// empty reason when recording it works again.
	OnProblem func(cameraID, reason string)
	// OnDisk, if set, hears when recording stops for lack of space (true) and when it resumes (false).
	OnDisk func(low bool, free uint64)
	Logf   func(format string, args ...any)
	Now    func() time.Time
	// Name, if set, gives a camera's name for log lines; the id is used otherwise.
	Name func(cameraID string) string
	// Grace is how far past its length a segment request may run (SegmentGrace when zero); MaxBytes caps one
	// segment (MaxSegmentBytes when zero).
	Grace    time.Duration
	MaxBytes int64
	// Overlap is how long before a request ends the next one starts (DefaultOverlap when zero; at most a
	// quarter of the request's length).
	Overlap time.Duration
	// Retry is the wait after a failed segment, and Poll the wait while there is nothing to record.
	Retry time.Duration
	Poll  time.Duration
	// CloseWait is the longest Close waits for motion changes still to be handed to OnMotion (DefaultCloseWait
	// when zero).
	CloseWait time.Duration
}

// Segment is one saved piece of video. Start and End are UTC; ID names it in the API.
type Segment struct {
	ID     string
	Camera string
	Day    string
	Start  time.Time
	End    time.Time
	Bytes  int64
	// Skip is how much of the start the camera's previous segment already holds (segments overlap by a few
	// seconds); filled in by Segments, zero for older segments whose times are only to the second.
	Skip time.Duration

	file  string
	dir   string
	exact bool
}

// MarshalJSON writes a segment as the API gives it: times to the millisecond and skip in seconds.
func (s Segment) MarshalJSON() ([]byte, error) {
	const stamp = "2006-01-02T15:04:05.000Z"
	return json.Marshal(struct {
		ID    string  `json:"id"`
		Start string  `json:"start"`
		End   string  `json:"end"`
		Bytes int64   `json:"bytes"`
		Skip  float64 `json:"skip"`
	}{s.ID, s.Start.UTC().Format(stamp), s.End.UTC().Format(stamp), s.Bytes, math.Round(s.Skip.Seconds()*1000) / 1000})
}

// MinKept is the least video kept from a recording stopped part-way (switched off, or the app stopping).
const MinKept = 2 * time.Second

// Status is what GET /api/recordings/status reports, apart from the cloud and drive fields.
type Status struct {
	// Enabled is Mode != off; kept for the page, replaced by RecordingNow and HasRecordings.
	Enabled       bool       `json:"enabled"`
	RecordingNow  bool       `json:"recordingNow"`
	HasRecordings bool       `json:"hasRecordings"`
	Mode          string     `json:"mode"`
	Detail        string     `json:"detail"`
	UsedBytes     int64      `json:"usedBytes"`
	CapBytes      int64      `json:"capBytes"`
	Oldest        *time.Time `json:"oldest"`
	DiskLow       bool       `json:"diskLow"`
	Cameras       []CameraStatus
}

// CameraStatus is one camera's part of the recordings: what it uses of its equal share of the space, its oldest
// recording, and how long its share holds at the rate it has recorded at lately (nil until that is known).
// RecordingProblem is set while its recording is wanted but not working; ProblemDetail says why, for the owner.
type CameraStatus struct {
	ID               string     `json:"id"`
	UsedBytes        int64      `json:"usedBytes"`
	ShareBytes       int64      `json:"shareBytes"`
	Oldest           *time.Time `json:"oldest"`
	HoldsSeconds     *int64     `json:"holdsSeconds"`
	RecordingProblem bool       `json:"recordingProblem"`
	ProblemDetail    string     `json:"problemDetail,omitempty"`
}

// Recorder records the cameras whose settings ask for it. It is safe for concurrent use.
type Recorder struct {
	opt  Options
	root *os.Root

	mu       sync.Mutex
	index    map[string][]Segment
	active   map[string]bool
	diskLow  bool
	failing  map[string]string
	failures map[string]int
	lastErr  map[string]string
	reported map[string]bool
	requests map[string]map[*request]bool
	capWarn  bool
	badNames map[string]bool
	motion   map[string]*motionState
	waits    map[string]time.Duration

	// ids is the camera list in use; SetCameras replaces it.
	ids atomic.Pointer[[]string]
	// held counts Hold calls not yet released; idle is closed, and replaced, when the last one is.
	held int
	idle chan struct{}

	loopMu  sync.Mutex
	running context.Context
	loops   map[string]*cameraLoop

	notesMu     sync.Mutex
	notesClosed bool
	notesOpen   map[string]bool
	notes       chan motionNote
	notesDone   chan struct{}
}

// NotesQueue is how many motion changes may wait for OnMotion before new ones are dropped with a log line.
const NotesQueue = 256

// Limits on one segment request: it may last the segment length plus SegmentGrace, and bring at most
// MaxSegmentBytes; going past either counts as a failed segment.
const (
	SegmentGrace    = 30 * time.Second
	MaxSegmentBytes = 200 << 20
	// FailuresBeforeEvent is how many failed segments in a row make one "recording problem" event.
	FailuresBeforeEvent = 3
)

// New prepares the recordings folder (mode 700), removes half-written segments left by a crash and builds the
// index from the files there. Nothing is recorded until Run.
func New(opt Options) (*Recorder, error) {
	switch {
	case opt.Root == "" || opt.Location == nil || opt.Settings == nil || opt.AtHome == nil || opt.Live == nil ||
		opt.Fetch == nil || opt.Logf == nil:
		return nil, errors.New("recorder: options are missing")
	case opt.Stream != "sd" && opt.Stream != "hd":
		return nil, fmt.Errorf("recorder: stream must be sd or hd, not %q", opt.Stream)
	}
	if opt.Segment <= 0 {
		opt.Segment = DefaultSegment
	}
	if opt.MinFree == 0 {
		opt.MinFree = DefaultMinFree
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Grace <= 0 {
		opt.Grace = SegmentGrace
	}
	if opt.Overlap <= 0 {
		opt.Overlap = DefaultOverlap
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = MaxSegmentBytes
	}
	if opt.Retry <= 0 {
		opt.Retry = 10 * time.Second
	}
	if opt.Poll <= 0 {
		opt.Poll = 5 * time.Second
	}
	if opt.CloseWait <= 0 {
		opt.CloseWait = DefaultCloseWait
	}
	r := &Recorder{opt: opt, index: map[string][]Segment{}, active: map[string]bool{}, failing: map[string]string{},
		failures: map[string]int{}, lastErr: map[string]string{}, reported: map[string]bool{}, requests: map[string]map[*request]bool{}, badNames: map[string]bool{}, waits: map[string]time.Duration{},
		motion: map[string]*motionState{}, notesOpen: map[string]bool{}, notes: make(chan motionNote, NotesQueue), notesDone: make(chan struct{}),
		idle: make(chan struct{}), loops: map[string]*cameraLoop{}}
	ids := make([]string, 0, len(opt.Cameras))
	for _, c := range opt.Cameras {
		ids = append(ids, c.ID)
	}
	r.ids.Store(&ids)

	if info, err := os.Lstat(opt.Root); err == nil && info.IsDir() {
		if err := r.openRoot(); err != nil {
			return nil, err
		}
		r.rebuild()
	} else if err == nil {
		return nil, fmt.Errorf("recorder: %s is not a folder", opt.Root)
	}
	go func() {
		defer close(r.notesDone)
		for n := range r.notes {
			if opt.OnMotion != nil {
				opt.OnMotion(n.id, n.started, n.at)
			}
		}
	}()
	return r, nil
}

// openRoot creates the recordings folder (mode 700) if needed and opens it. It is called when recording is first
// wanted, so a copy that never records never makes the folder.
func (r *Recorder) openRoot() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.root != nil {
		return nil
	}
	if err := os.MkdirAll(r.opt.Root, 0o700); err != nil {
		return fmt.Errorf("creating the recordings folder: %w", err)
	}
	if err := os.Chmod(r.opt.Root, 0o700); err != nil {
		return fmt.Errorf("making the recordings folder private: %w", err)
	}
	root, err := os.OpenRoot(r.opt.Root)
	if err != nil {
		return fmt.Errorf("opening the recordings folder: %w", err)
	}
	r.root = root
	return nil
}

func (r *Recorder) folder() *os.Root {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.root
}

// Reconsider applies a settings change to every running request at once: a recording no longer wanted stops (and
// is thrown away), handing over to watching first when movement is still wanted, so the camera stays connected.
func (r *Recorder) Reconsider() {
	for _, id := range r.cameraIDs() {
		r.mu.Lock()
		var running []*request
		for q := range r.requests[id] {
			running = append(running, q)
		}
		r.mu.Unlock()
		for _, q := range running {
			r.check(id, q)
		}
	}
}

// Warnings lists recording problems in plain words, for /api/system.
func (r *Recorder) Warnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, id := range r.cameraIDs() {
		if r.failures[id] >= FailuresBeforeEvent {
			out = append(out, fmt.Sprintf("recording %s keeps failing: %s", r.name(id), r.failing[id]))
		}
	}
	if r.capWarn {
		out = append(out, "the space for recordings is too small for one recording file per camera, so only the newest file of each camera is kept")
	}
	return out
}

func (r *Recorder) name(id string) string {
	if r.opt.Name != nil {
		if n := r.opt.Name(id); n != "" {
			return n
		}
	}
	return id
}

func (r *Recorder) cameraIDs() []string { return *r.ids.Load() }

// Run records until ctx ends: one loop per camera, and one that watches free space and deletes old segments.
// SetCameras starts and stops camera loops while it runs.
func (r *Recorder) Run(ctx context.Context) {
	r.loopMu.Lock()
	r.running = ctx
	for _, id := range r.cameraIDs() {
		r.startLocked(id)
	}
	r.loopMu.Unlock()
	defer func() {
		r.loopMu.Lock()
		r.running = nil
		loops := r.loops
		r.loops = map[string]*cameraLoop{}
		r.loopMu.Unlock()
		for _, l := range loops {
			<-l.done
		}
	}()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		var reconciled time.Time
		for {
			if time.Since(reconciled) >= ReconcileEvery {
				reconciled = time.Now()
				r.Reconcile()
			}
			r.CheckSpace()
			r.Prune()
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	wg.Wait()
}

// CheckSpace stops recording when free space on the recordings drive is under MinFree, and lets it resume once
// there is a tenth more than that again.
func (r *Recorder) CheckSpace() {
	if r.opt.Free == nil {
		return
	}
	free, err := r.opt.Free(r.opt.Root)
	if err != nil {
		return
	}
	if free < r.opt.MinFree {
		n, removed := r.freeUp(r.opt.MinFree + r.opt.MinFree/10 - free)
		if n > 0 {
			r.opt.Logf("argus: the drive was nearly full; deleted the %d oldest recording files (%d MB) to make room", n, removed>>20)
			if again, err := r.opt.Free(r.opt.Root); err == nil {
				free = again
			} else {
				free += removed
			}
		}
	}
	r.mu.Lock()
	was := r.diskLow
	switch {
	case !was && free < r.opt.MinFree:
		r.diskLow = true
	case was && free >= r.opt.MinFree+r.opt.MinFree/10:
		r.diskLow = false
	}
	now := r.diskLow
	r.mu.Unlock()
	if now == was {
		return
	}
	if now {
		r.opt.Logf("argus: recording stopped: only %d MB is free on the drive holding the recordings, and no older recordings are left to delete", free>>20)
	} else {
		r.opt.Logf("argus: recording resumed: %d MB is free again", free>>20)
	}
	if r.opt.OnDisk != nil {
		r.opt.OnDisk(now, free)
	}
}

// Wanted reports whether camera id should be recorded right now, and why not when it should not.
func (r *Recorder) Wanted(id string) (bool, string) {
	s := r.opt.Settings()
	r.mu.Lock()
	low := r.diskLow
	r.mu.Unlock()
	switch {
	case s.Recording.Mode == settings.RecordOff:
		return false, "recording is off"
	case !s.Cameras[id].Recording:
		return false, "recording is switched off for this camera"
	case r.onHold():
		return false, "the camera list is being changed"
	case low:
		return false, "the drive is nearly full"
	case !r.opt.AtHome():
		return false, "not on the home network"
	case !r.opt.Live(id):
		return false, "the camera is not answering"
	}
	return true, ""
}

// Recording reports whether camera id is being recorded now.
func (r *Recorder) Recording(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[id]
}

func (r *Recorder) setActive(id string, on bool) {
	r.mu.Lock()
	r.active[id] = on
	r.mu.Unlock()
}

// clearProblem forgets camera id's failed segments without reporting a recovery, for when its recording is no
// longer wanted.
func (r *Recorder) clearProblem(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.failing, id)
	delete(r.lastErr, id)
	r.failures[id], r.reported[id] = 0, false
}

// noteResult keeps count of failed segments: the first of a run of the same failure is logged, the
// FailuresBeforeEvent-th in a row is reported once through OnProblem, and a success clears it all.
func (r *Recorder) noteResult(id string, err error) {
	r.mu.Lock()
	if err == nil {
		recovered := r.reported[id]
		delete(r.failing, id)
		delete(r.lastErr, id)
		r.failures[id], r.reported[id] = 0, false
		r.mu.Unlock()
		if recovered && r.opt.OnProblem != nil {
			r.opt.OnProblem(id, "")
		}
		return
	}
	last := r.lastErr[id]
	r.lastErr[id] = err.Error()
	r.failing[id] = plainReason(err)
	r.failures[id]++
	r.active[id] = false
	report := r.failures[id] == FailuresBeforeEvent && !r.reported[id]
	if report {
		r.reported[id] = true
	}
	who := r.name(id)
	r.mu.Unlock()
	if err.Error() != last {
		r.opt.Logf("argus: recording %s: %v; trying again", who, err)
	}
	if report && r.opt.OnProblem != nil {
		r.opt.OnProblem(id, plainReason(err))
	}
}

// plainReason turns a segment failure into a short phrase for the owner.
func plainReason(err error) string {
	switch {
	case errors.Is(err, errStalled):
		return "the video stopped arriving part-way through"
	case errors.Is(err, errTooBig):
		return "a recording file grew far larger than expected"
	case errors.Is(err, errNoVideo):
		return "no video arrived from the camera"
	}
	return "the video could not be fetched or saved"
}

var (
	errStalled = errors.New("the video stopped arriving before the segment was complete")
	errTooBig  = errors.New("the recording file grew past the size limit")
	errNoVideo = errors.New("the video engine sent no video")
	// errStopped is a recording we stopped ourselves that kept nothing: neither a success nor a failure.
	errStopped = errors.New("stopped")
)

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// recordOne saves one segment of camera id. The segment is written to a hidden .part file and given its final
// name, which holds its UTC start and length, only once the engine ended the response cleanly. A stop part-way
// (settings, leaving home, the camera going quiet, shutdown) throws the part away; a stop that comes after the
// segment ended cleanly keeps it. A request may last the segment length plus SegmentGrace and bring at most
// MaxSegmentBytes.
func (r *Recorder) recordOne(qctx, ctx context.Context, id string, q *request, gate <-chan struct{}) error {
	defer close(q.copied)
	if err := r.openRoot(); err != nil {
		return err
	}
	root := r.folder()
	start := r.opt.Now()
	name := start.UTC().Format(exactName)
	dir := filepath.Join(id, start.In(r.opt.Location).Format(time.DateOnly))
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating the folder for %s: %w", dir, err)
	}
	part := filepath.Join(dir, "."+name+".mp4.part")
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		sleep(qctx, 10*time.Millisecond)
		return errStopped
	}
	if err != nil {
		return fmt.Errorf("creating a new recording file: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
			_ = root.Remove(part)
		}
	}()

	seg, cancel := context.WithTimeout(qctx, r.opt.Segment+r.opt.Grace)
	defer cancel()
	if ok, _ := r.Wanted(id); !ok {
		return errStopped
	}
	go r.watchSettings(seg, id, q, nil)
	query := url.Values{
		"src":      {id + "_" + r.opt.Stream},
		"duration": {fmt.Sprint(int(r.opt.Segment / time.Second))},
	}
	if r.opt.Audio {
		query.Set("mp4", "flac")
	}
	asked := time.Now()
	body, err := r.opt.Fetch(seg, "/api/stream.mp4", query)
	if err != nil {
		if q.stopped.Load() || ctx.Err() != nil {
			return nil
		}
		return err
	}
	handover := r.handOverAt(id, q, asked, r.opt.Segment)
	defer handover.Stop()
	var src io.Reader = firstVideo(&capped{r: body, left: r.opt.MaxBytes}, func() {
		r.videoArrived(id, asked)
		if !q.leaving.Load() {
			r.setActive(id, true)
		}
		q.arrived()
	})
	feed := r.newFeeder(id, r.opt.Stream, gate, func() bool { return r.MotionWanted(id) })
	src = io.TeeReader(src, feed)
	out := &stampedWriter{f: f, now: r.opt.Now, off: &q.leaving}
	n, copyErr := io.Copy(out, src)
	body.Close()
	feed.close()
	ours := q.stopped.Load() || q.leaving.Load() || ctx.Err() != nil
	switch {
	case ours:
	case errors.Is(copyErr, errTooBig):
		return errTooBig
	case copyErr != nil && seg.Err() != nil:
		return errStalled
	case copyErr != nil:
		return fmt.Errorf("reading the video: %w", copyErr)
	case n == 0:
		return errNoVideo
	}
	info, err := measure(root, part)
	if err != nil || info.Frames == 0 || info.Length <= 0 {
		if ours {
			return errStopped
		}
		return errNoVideo
	}
	if ours && info.Length < MinKept {
		return errStopped
	}
	if err := f.Truncate(info.Complete); err != nil {
		return fmt.Errorf("saving the recording file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("saving the recording file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("saving the recording file: %w", err)
	}
	keep = true
	length := min(info.Length.Truncate(time.Millisecond), MaxLength*time.Second)
	first := out.last.Add(-length).UTC().Round(time.Millisecond)
	var file string
	for {
		file = fmt.Sprintf("%s-%dms.mp4", first.Format(exactName), length.Milliseconds())
		if _, err := root.Lstat(filepath.Join(dir, file)); errors.Is(err, os.ErrNotExist) {
			break
		}
		first = first.Add(time.Millisecond)
	}
	if err := root.Rename(part, filepath.Join(dir, file)); err != nil {
		_ = root.Remove(part)
		return fmt.Errorf("saving the recording file: %w", err)
	}
	syncDir(r.opt.Root, dir)
	saved := Segment{ID: segmentID(id, first.Format(exactName)), Camera: id, Day: first.In(r.opt.Location).Format(time.DateOnly),
		Start: first, End: first.Add(length), Bytes: info.Complete, file: file, dir: dir, exact: true}
	r.add(saved)
	r.finished(id, saved)
	r.Prune()
	return nil
}

// stampedWriter writes to f and notes when it last did; once off is set, it throws bytes away, so a recording
// switched off keeps nothing from after that moment while its stream is held open for the handover.
type stampedWriter struct {
	f    *os.File
	now  func() time.Time
	off  *atomic.Bool
	last time.Time
}

func (w *stampedWriter) Write(p []byte) (int, error) {
	if w.off.Load() {
		return len(p), nil
	}
	n, err := w.f.Write(p)
	if n > 0 {
		w.last = w.now()
	}
	return n, err
}

// measure reads the part file written so far and reports its real play length and where its whole fragments end.
func measure(root *os.Root, part string) (fmp4.Info, error) {
	f, err := root.Open(part)
	if err != nil {
		return fmp4.Info{}, err
	}
	defer f.Close()
	return fmp4.Measure(bufio.NewReaderSize(f, 64<<10))
}

// capped reads at most left bytes, failing with errTooBig past that.
type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errTooBig
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// syncDir flushes a folder inside the recordings to disk, so a rename in it survives a power cut.
func syncDir(root, dir string) {
	if d, err := os.Open(filepath.Join(root, dir)); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func (r *Recorder) add(s Segment) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.index[s.Camera]
	i, _ := slices.BinarySearchFunc(list, s.Start, func(x Segment, t time.Time) int { return x.Start.Compare(t) })
	r.index[s.Camera] = slices.Insert(list, i, s)
}

// capBytes is the space all recordings together may use.
func (r *Recorder) capBytes() int64 {
	if r.opt.CapBytes != 0 {
		return r.opt.CapBytes
	}
	return int64(r.opt.Settings().Recording.CapGB) << 30
}

// ShareBytes is each camera's equal share of the space for recordings.
func (r *Recorder) ShareBytes() int64 {
	n := len(r.cameraIDs())
	if n == 0 {
		return 0
	}
	return r.capBytes() / int64(n)
}

// rateWindow is how many of a camera's newest recording files its recent recording rate is worked out from.
const rateWindow = 30

// holdsLocked returns how many seconds share holds at the rate camera id's newest recordings were made at, or nil
// while fewer than a minute of them exist. The caller holds r.mu.
func (r *Recorder) holdsLocked(id string, share int64) *int64 {
	list := r.index[id]
	if share <= 0 || len(list) == 0 {
		return nil
	}
	recent := list[max(0, len(list)-rateWindow):]
	var bytes int64
	var covered time.Duration
	var reach time.Time
	for _, s := range recent {
		bytes += s.Bytes
		from := s.Start
		if from.Before(reach) {
			from = reach
		}
		if s.End.After(from) {
			covered += s.End.Sub(from)
		}
		if s.End.After(reach) {
			reach = s.End
		}
	}
	if bytes <= 0 || covered < time.Minute {
		return nil
	}
	secs := int64(float64(share) / float64(bytes) * covered.Seconds())
	return &secs
}

// Room returns the largest capGB the drive holding the recordings can take now: the recordings kept plus the free
// space, less MinFree, in whole gigabytes. It is false when the free space cannot be read.
func (r *Recorder) Room() (int, bool) {
	if r.opt.Free == nil {
		return 0, false
	}
	free, err := r.opt.Free(r.opt.Root)
	if err != nil {
		if free, err = r.opt.Free(filepath.Dir(r.opt.Root)); err != nil {
			return 0, false
		}
	}
	r.mu.Lock()
	var used int64
	for _, list := range r.index {
		for _, s := range list {
			used += s.Bytes
		}
	}
	r.mu.Unlock()
	room := int64(free) + used - int64(r.opt.MinFree)
	return int(max(room, 0) >> 30), true
}

// Status reports the recording settings and how much is stored.
func (r *Recorder) Status() Status {
	s := r.opt.Settings()
	capBytes := r.capBytes()
	share := r.ShareBytes()
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Mode: s.Recording.Mode, CapBytes: capBytes, DiskLow: r.diskLow, Cameras: []CameraStatus{}}
	var oldest time.Time
	anySwitch := false
	var failing []string
	for _, id := range r.cameraIDs() {
		cs := CameraStatus{ID: id, ShareBytes: share, HoldsSeconds: r.holdsLocked(id, share)}
		list := r.index[id]
		for _, seg := range list {
			cs.UsedBytes += seg.Bytes
		}
		if len(list) > 0 {
			first := list[0].Start
			cs.Oldest = &first
			if oldest.IsZero() || first.Before(oldest) {
				oldest = first
			}
		}
		st.UsedBytes += cs.UsedBytes
		wanted := s.Recording.Mode != settings.RecordOff && s.Cameras[id].Recording
		switch {
		case wanted && r.diskLow:
			cs.RecordingProblem, cs.ProblemDetail = true, "the drive is nearly full"
		case wanted && r.failures[id] >= FailuresBeforeEvent:
			cs.RecordingProblem, cs.ProblemDetail = true, r.failing[id]
			failing = append(failing, fmt.Sprintf("Recording %s keeps failing: %s.", r.name(id), r.failing[id]))
		}
		if r.active[id] {
			st.RecordingNow = true
		}
		if s.Cameras[id].Recording {
			anySwitch = true
		}
		st.Cameras = append(st.Cameras, cs)
	}
	if !oldest.IsZero() {
		st.Oldest = &oldest
	}
	st.Enabled = s.Recording.Mode != settings.RecordOff
	st.HasRecordings = st.UsedBytes > 0 || !oldest.IsZero()
	switch {
	case r.diskLow:
		st.Detail = "Recording has stopped because the drive is nearly full."
	case len(failing) > 0:
		st.Detail = strings.Join(failing, " ")
	case s.Recording.Mode != settings.RecordOff && !anySwitch:
		st.Detail = "No camera is set to record."
	}
	return st
}
