package recorder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"argus/internal/fmp4"
	"argus/internal/motion"
	"argus/internal/settings"
)

// span is one stretch of movement; end is zero while it goes on.
type span struct{ start, end time.Time }

// motionState is what the recorder keeps per camera for motion.
type motionState struct {
	det        *motion.FrameSize
	spans      []span
	pending    []Segment
	prevFlag   bool
	fresh      bool
	source     string
	lastSample time.Time
	hourly     [24]hourMax
}

// hourMax is the highest short/limit ratio seen in one hour.
type hourMax struct {
	hour  int64
	ratio float64
}

// Limits of the motion side of the recorder.
const (
	// FeedBuffer is how many chunks of stream the frame reader may fall behind before it gives up on the request.
	FeedBuffer = 256
	// StaleAfter is how long without a frame before the detector starts over instead of carrying on.
	StaleAfter = 30 * time.Second
	// NoFramesFor is how long a watched stream may send no frame before it is asked for again.
	NoFramesFor = 20 * time.Second
	// HoldDecision is how long a pending motion-mode segment waits for its successor before it is decided alone.
	HoldDecision = 90 * time.Second
)

// MotionStats is what the motion check reports beyond the detector's points.
type MotionStats struct {
	MaxRatio24h float64 `json:"maxRatio24h"`
	NoFramesFor *int    `json:"noFramesFor"`
}

// MotionStats returns the highest short/limit ratio of the last 24 hours and how many seconds have passed since the
// last frame (nil when none has been seen).
func (r *Recorder) MotionStats(id string) MotionStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.state(id)
	now := r.opt.Now()
	var out MotionStats
	for _, h := range st.hourly {
		if now.Unix()/3600-h.hour < 24 && h.ratio > out.MaxRatio24h {
			out.MaxRatio24h = h.ratio
		}
	}
	out.MaxRatio24h = float64(int(out.MaxRatio24h*100)) / 100
	if !st.lastSample.IsZero() {
		n := int(now.Sub(st.lastSample) / time.Second)
		out.NoFramesFor = &n
	}
	return out
}

func (r *Recorder) state(id string) *motionState {
	st, ok := r.motion[id]
	if !ok {
		st = &motionState{det: motion.NewFrameSize(motion.Options{}), fresh: true}
		r.motion[id] = st
	}
	return st
}

// MotionWanted reports whether movement should be watched for on camera id now: its motion alerts are on or the
// recording mode is "motion", at home, and the camera not known to be offline.
func (r *Recorder) MotionWanted(id string) bool {
	s := r.opt.Settings()
	c := s.Cameras[id]
	return (c.MotionAlerts || s.Recording.Mode == settings.RecordOnMotion && c.Recording) && !r.onHold() && r.opt.AtHome() && r.opt.Live(id)
}

// MotionActive reports whether movement is going on at camera id.
func (r *Recorder) MotionActive(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.motion[id]
	return ok && st.det.Active()
}

// MotionDebug returns the detector's last few minutes for camera id: baseline, short-term average and threshold,
// about one point a second.
func (r *Recorder) MotionDebug(id string) []motion.Point {
	r.mu.Lock()
	st := r.state(id)
	r.mu.Unlock()
	return st.det.Debug()
}

// feeder hands copies of stream bytes to the frame reader through a bounded buffer, so the copy to the file never
// waits on motion: if the reader falls behind by more than FeedBuffer chunks, the rest of this request is not
// looked at and the detector starts over. Each chunk carries the time it arrived, so frames are timed by when they
// came in, not by when the reader got to them.
type feeder struct {
	ch      chan chunk
	done    chan struct{}
	dropped atomic.Bool
	now     func() time.Time
	cur     []byte
	at      time.Time
}

type chunk struct {
	b  []byte
	at time.Time
}

func (f *feeder) Write(p []byte) (int, error) {
	if f.dropped.Load() {
		return len(p), nil
	}
	select {
	case f.ch <- chunk{append([]byte(nil), p...), f.now()}:
	default:
		f.dropped.Store(true)
	}
	return len(p), nil
}

// Read is the frame reader's side of the buffer.
func (f *feeder) Read(p []byte) (int, error) {
	for len(f.cur) == 0 {
		c, ok := <-f.ch
		if !ok {
			return 0, io.EOF
		}
		if f.dropped.Load() {
			return 0, errors.New("the frame reader fell behind")
		}
		f.cur, f.at = c.b, c.at
	}
	n := copy(p, f.cur)
	f.cur = f.cur[n:]
	return n, nil
}

func (f *feeder) close() {
	close(f.ch)
	<-f.done
}

// newFeeder starts the frame reader for one request of camera id's stream source. The detector starts over when
// the stream is new, a different one than last time (small or sharp), or silent for more than StaleAfter;
// otherwise it carries on across the request boundary.
func (r *Recorder) newFeeder(id, source string, gate <-chan struct{}, wanted func() bool) *feeder {
	f := &feeder{ch: make(chan chunk, FeedBuffer), done: make(chan struct{}), now: r.opt.Now}
	r.mu.Lock()
	st := r.state(id)
	det := st.det
	r.mu.Unlock()
	open, want := false, true
	var asked time.Time
	resume := func() {
		now := r.opt.Now()
		r.mu.Lock()
		ended := false
		if st.fresh || st.source != source || !st.lastSample.IsZero() && now.Sub(st.lastSample) > StaleAfter {
			ended = st.det.Active()
			st.det.Restart()
		} else {
			st.det.Continue()
		}
		st.fresh, st.source = false, source
		st.det.SetSensitivity(r.opt.Settings().Cameras[id].Sensitivity)
		last := st.lastSample
		r.mu.Unlock()
		if ended {
			if last.IsZero() {
				last = now
			}
			r.NoteMotion(id, false, last)
		}
	}
	go func() {
		defer close(f.done)
		defer func() {
			for range f.ch {
			}
		}()
		rd := fmp4.NewReader(f)
		for {
			samples, err := rd.Next()
			if err != nil {
				if f.dropped.Load() {
					r.mu.Lock()
					st.fresh = true
					r.mu.Unlock()
				}
				return
			}
			if wanted != nil && time.Since(asked) >= time.Second {
				asked = time.Now()
				now := wanted()
				if want && !now && open {
					open = false
					r.pause(id)
				}
				want = now
			}
			if !want {
				continue
			}
			if !open {
				select {
				case <-gate:
					open = true
					resume()
				default:
					if gate != nil {
						continue
					}
					open = true
					resume()
				}
			}
			now := f.at
			for _, s := range samples {
				change := det.Feed(motion.Sample{Time: now, Size: s.Size, Key: s.Sync})
				ratio := det.Ratio()
				r.mu.Lock()
				st.lastSample = now
				h := now.Unix() / 3600
				slot := &st.hourly[h%24]
				if slot.hour != h {
					*slot = hourMax{hour: h}
				}
				slot.ratio = max(slot.ratio, ratio)
				r.mu.Unlock()
				switch change {
				case motion.Started:
					r.NoteMotion(id, true, now)
				case motion.Ended:
					r.NoteMotion(id, false, now)
				}
			}
		}
	}()
	return f
}

type motionNote struct {
	id      string
	started bool
	at      time.Time
}

// NoteMotion records that movement started or ended at camera id, as the frame reader does when the detector says
// so. The change is kept at once and handed to the delivery goroutine, so neither the frame reader nor the recording
// waits on what the owner's callback does (saving an event, sending an alert). After Close it is not delivered.
func (r *Recorder) NoteMotion(id string, started bool, at time.Time) {
	r.mu.Lock()
	st := r.state(id)
	if started {
		st.spans = append(st.spans, span{start: at})
	} else if n := len(st.spans); n > 0 && st.spans[n-1].end.IsZero() {
		st.spans[n-1].end = at
	}
	cut := 0
	for cut < len(st.spans)-1 && !st.spans[cut].end.IsZero() && at.Sub(st.spans[cut].end) > time.Hour {
		cut++
	}
	st.spans = st.spans[cut:]
	r.mu.Unlock()
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	if r.notesClosed {
		return
	}
	select {
	case r.notes <- motionNote{id, started, at}:
		r.notesOpen[id] = started
	default:
		r.opt.Logf("argus: too many motion changes waiting; one for %s was dropped", r.name(id))
	}
}

// pause marks camera id's stream as stopped, so the detector warms up again when it restarts.
func (r *Recorder) pause(id string) {
	r.mu.Lock()
	st := r.state(id)
	st.fresh = true
	ended := st.det.Active()
	if ended {
		st.det.Restart()
	}
	r.mu.Unlock()
	if ended {
		r.NoteMotion(id, false, r.opt.Now())
	}
}

func (r *Recorder) hasMotion(id string, s Segment) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sp := range r.state(id).spans {
		if sp.start.Before(s.End.Add(time.Second)) && (sp.end.IsZero() || !sp.end.Before(s.Start)) {
			return true
		}
	}
	return false
}

// finished decides about a segment just saved. In "motion" mode a segment is kept when movement happened in it
// or in the segment before or after it, so the decision waits for the next segment. Kept segments with movement
// in them go to OnMotionSegment.
func (r *Recorder) finished(id string, s Segment) {
	if r.opt.Settings().Recording.Mode != settings.RecordOnMotion {
		r.flush(id, true)
		if r.hasMotion(id, s) {
			r.motionSegment(s)
		}
		return
	}
	r.mu.Lock()
	st := r.state(id)
	st.pending = append(st.pending, s)
	r.mu.Unlock()
	r.decide(id, false)
}

// flush decides every waiting segment of camera id; with keepAll they are all kept.
func (r *Recorder) flush(id string, keepAll bool) { r.decideAll(id, keepAll) }

func (r *Recorder) decide(id string, last bool) {
	for {
		r.mu.Lock()
		st := r.state(id)
		if len(st.pending) == 0 || len(st.pending) == 1 && !last {
			if len(st.pending) == 0 && last {
				st.prevFlag = false
			}
			r.mu.Unlock()
			return
		}
		seg := st.pending[0]
		prev := st.prevFlag
		var next *Segment
		if len(st.pending) > 1 {
			n := st.pending[1]
			next = &n
		}
		r.mu.Unlock()
		flag := r.hasMotion(id, seg)
		keep := prev || flag || next != nil && r.hasMotion(id, *next)
		r.mu.Lock()
		st.pending = st.pending[1:]
		st.prevFlag = flag
		r.mu.Unlock()
		if !keep {
			r.drop(seg)
			continue
		}
		if flag {
			r.motionSegment(seg)
		}
	}
}

func (r *Recorder) decideAll(id string, keepAll bool) {
	if !keepAll {
		r.decide(id, true)
		return
	}
	r.mu.Lock()
	st := r.state(id)
	list := st.pending
	st.pending, st.prevFlag = nil, false
	r.mu.Unlock()
	for _, s := range list {
		if r.hasMotion(id, s) {
			r.motionSegment(s)
		}
	}
}

func (r *Recorder) drop(s Segment) {
	r.mu.Lock()
	r.index[s.Camera] = slices.DeleteFunc(r.index[s.Camera], func(x Segment) bool { return x.ID == s.ID })
	r.mu.Unlock()
	if root := r.folder(); root != nil {
		_ = root.Remove(r.Path(s))
		if filepath.Base(s.dir) != r.opt.Now().In(r.opt.Location).Format(time.DateOnly) {
			_ = root.Remove(s.dir)
		}
	}
}

func (r *Recorder) motionSegment(s Segment) {
	if r.opt.OnMotionSegment == nil {
		return
	}
	root := r.folder()
	if root == nil {
		return
	}
	if info, err := root.Lstat(r.Path(s)); err != nil || !info.Mode().IsRegular() {
		return
	}
	r.opt.OnMotionSegment(s, filepath.Join(r.opt.Root, r.Path(s)))
}

// decideStale decides waiting motion-mode segments whose successor has not come within HoldDecision, so a short
// pause in recording does not delete a segment that movement right after the pause would have kept.
func (r *Recorder) decideStale(id string) {
	r.mu.Lock()
	st := r.state(id)
	stale := len(st.pending) > 0 && r.opt.Now().Sub(st.pending[len(st.pending)-1].End) > HoldDecision
	r.mu.Unlock()
	if stale {
		r.decide(id, true)
	}
}

// pendingIDs lists segments still waiting for a keep/delete decision. The caller holds r.mu.
func (r *Recorder) pendingLocked() map[string]bool {
	out := map[string]bool{}
	for _, st := range r.motion {
		for _, p := range st.pending {
			out[p.ID] = true
		}
	}
	return out
}

// WatchStretch is how long one request lasts when the stream is only watched for movement; long, because every new
// request starts with a burst of big frames.
const WatchStretch = 10 * time.Minute

// watchOne reads one stretch of camera id's stream only to look for movement, writing nothing. It stops
// early when watching is no longer wanted or recording is. A stretch that ended without any video is a failure,
// so the next request waits Options.Retry instead of following at once.
func (r *Recorder) watchOne(qctx, ctx context.Context, id string, q *request, gate <-chan struct{}) error {
	defer close(q.copied)
	began := r.opt.Now()
	silent := func() bool {
		now := r.opt.Now()
		r.mu.Lock()
		last := r.state(id).lastSample
		r.mu.Unlock()
		if now.Sub(began) > NoFramesFor && (last.Before(began) || now.Sub(last) > NoFramesFor) {
			r.opt.Logf("argus: no video came from %s for %d seconds; asking for it again", r.name(id), int(NoFramesFor/time.Second))
			return true
		}
		return false
	}
	go r.watchSettings(qctx, id, q, silent)
	asked := time.Now()
	body, err := r.opt.Fetch(qctx, "/api/stream.mp4", url.Values{
		"src":      {id + "_sd"},
		"duration": {fmt.Sprint(int(WatchStretch / time.Second))},
	})
	if err != nil {
		if q.stopped.Load() || ctx.Err() != nil {
			return nil
		}
		return err
	}
	handover := r.handOverAt(id, q, asked, WatchStretch)
	defer handover.Stop()
	f := r.newFeeder(id, "sd", gate, nil)
	video := false
	_, copyErr := io.Copy(f, firstVideo(body, func() {
		video = true
		r.videoArrived(id, asked)
		q.arrived()
	}))
	body.Close()
	f.close()
	if ctx.Err() != nil || q.stopped.Load() || q.leaving.Load() {
		return nil
	}
	if copyErr != nil && !errors.Is(copyErr, context.DeadlineExceeded) && !errors.Is(copyErr, context.Canceled) {
		return fmt.Errorf("reading the video: %w", copyErr)
	}
	if !video {
		return errNoVideo
	}
	return nil
}
