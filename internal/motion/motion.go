// Package motion guesses when a camera sees movement from the sizes of its encoded video frames, without decoding
// any picture. It is a heuristic: a moving scene makes the encoder send bigger in-between frames. It has not been
// checked against real movement, and a pixel-based detector can replace it behind the Detector interface.
package motion

import (
	"math"
	"slices"
	"sync"
	"time"
)

// Note says in plain words what the motion settings do, for /api/system.
const Note = "Motion alerts are off until you switch them on for a camera."

// NoteFor is the note for one camera, saying whether motion is being looked for on it now.
func NoteFor(alertsOn, recordingOnMotion bool) string {
	switch {
	case alertsOn && recordingOnMotion:
		return "Motion alerts are on for this camera, and it records only around motion."
	case alertsOn:
		return "Motion alerts are on for this camera."
	case recordingOnMotion:
		return "Motion alerts are off for this camera, but it records only around motion, so motion is still looked for."
	}
	return "Motion alerts are off for this camera, so nothing is looking for motion on it."
}

// Sample is one encoded video frame as seen in the stream.
type Sample struct {
	Time time.Time
	Size int
	Key  bool
}

// Change is what feeding a sample led to.
type Change int

const (
	None Change = iota
	Started
	Ended
)

// Detector turns frame samples into motion starts and ends.
type Detector interface {
	Feed(s Sample) Change
	// Restart forgets the stream, as when it starts again after a pause, so the warm-up applies again.
	Restart()
	Active() bool
	Debug() []Point
}

// Point is one second of the detector's view, for the owner to check how it behaves.
type Point struct {
	Time      time.Time `json:"time"`
	Baseline  float64   `json:"baseline"`
	Short     float64   `json:"short"`
	Threshold float64   `json:"threshold"`
	Motion    bool      `json:"motion"`
}

// Sensitivities and the factor over the baseline each one needs.
const (
	Low    = "low"
	Medium = "medium"
	High   = "high"
)

// Noise returns how many typical swings above the baseline count as movement for a sensitivity (medium when
// unknown). A night picture can swing a lot on its own; this keeps such a scene from looking like movement.
func Noise(sensitivity string) float64 {
	switch sensitivity {
	case Low:
		return 5.5
	case High:
		return 2.5
	}
	return 4
}

// Threshold returns the factor over the baseline that counts as movement for a sensitivity (medium when unknown).
func Threshold(sensitivity string) float64 {
	switch sensitivity {
	case Low:
		return 2.5
	case High:
		return 1.4
	}
	return 1.8
}

// Ceiling returns the factor over the baseline the limit never goes above for a sensitivity (medium when unknown),
// however much the picture swings on its own: past it, a rise that lasts counts as movement.
func Ceiling(sensitivity string) float64 {
	switch sensitivity {
	case Low:
		return 3.5
	case High:
		return 1.8
	}
	return 2.4
}

// Options tune FrameSize. Zero values take the defaults in brackets.
type Options struct {
	Threshold float64       // factor over the baseline (1.8)
	NoiseK    float64       // and this many typical swings above it, whichever is higher (4)
	Ceiling   float64       // but never more than this factor over the baseline (2.4)
	Relearn   time.Duration // a rise lasting this long is taken as the new normal picture (10m)
	MinOn     time.Duration // above the threshold this long before movement starts (3s)
	Quiet     time.Duration // below it this long before movement ends (10s)
	Warmup    time.Duration // ignored after a (re)start of the stream (30s)
	Settle    time.Duration // ignored after a day/night switch (10s)
	Cooldown  time.Duration // no new start this soon after an end (30s)
	Baseline  time.Duration // how far back the quiet level and its swing are judged (3m)
	ShortTerm time.Duration // time constant of the short average (2s)
	Resume    time.Duration // ignored after each new request on a running stream (5s)
	History   time.Duration // how much debug history to keep (5m)
}

// FrameSize is the frame-size detector. It is safe for concurrent use.
type FrameSize struct {
	opt Options

	mu          sync.Mutex
	started     time.Time
	last        time.Time
	baseline    float64
	short       float64
	swing       float64
	above       time.Time
	raised      time.Time
	lastHot     time.Time
	aboveFrames int
	hotFrames   int
	below       time.Time
	active      bool
	activeSince time.Time
	ended       time.Time
	settleUntil time.Time
	resuming    bool
	resumeAt    time.Time
	keyBase     float64
	keyRun      int
	quiet       []float64
	pushed      time.Time
	history     []Point
}

// Continue tells the detector the stream was asked for again: the first frames of each new request are big
// (the encoder starts over from a keyframe), so the next Resume of frames is ignored. The baseline is kept.
func (d *FrameSize) Continue() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resuming, d.resumeAt = true, d.last
}

// NewFrameSize returns a detector with opt, defaults filled in.
func NewFrameSize(opt Options) *FrameSize {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	if opt.Threshold <= 1 {
		opt.Threshold = 1.8
	}
	if opt.NoiseK <= 0 {
		opt.NoiseK = 4
	}
	if opt.Ceiling <= 0 {
		opt.Ceiling = 2.4
	}
	opt.Ceiling = max(opt.Ceiling, opt.Threshold)
	def(&opt.Relearn, 10*time.Minute)
	def(&opt.MinOn, 3*time.Second)
	def(&opt.Quiet, 10*time.Second)
	def(&opt.Warmup, 30*time.Second)
	def(&opt.Settle, 10*time.Second)
	def(&opt.Cooldown, 30*time.Second)
	def(&opt.Baseline, 3*time.Minute)
	def(&opt.ShortTerm, 2*time.Second)
	def(&opt.Resume, 5*time.Second)
	def(&opt.History, 5*time.Minute)
	return &FrameSize{opt: opt}
}

// SetThreshold changes the factor, for a sensitivity changed in the settings.
func (d *FrameSize) SetThreshold(t float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t > 1 {
		d.opt.Threshold = t
		d.opt.Ceiling = max(d.opt.Ceiling, t)
	}
}

// SetSensitivity sets the factor, the number of swings and the ceiling for low, medium or high.
func (d *FrameSize) SetSensitivity(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opt.Threshold, d.opt.NoiseK, d.opt.Ceiling = Threshold(s), Noise(s), Ceiling(s)
}

func (d *FrameSize) limit() float64 {
	return min(max(d.baseline*d.opt.Threshold, d.baseline+d.opt.NoiseK*d.swing), d.baseline*d.opt.Ceiling)
}

// Restart forgets the stream so the warm-up applies again. A movement in progress ends without an Ended change.
func (d *FrameSize) Restart() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.started, d.last, d.baseline, d.short, d.swing, d.keyBase, d.keyRun = time.Time{}, time.Time{}, 0, 0, 0, 0, 0
	d.quiet, d.pushed = d.quiet[:0], time.Time{}
	d.above, d.below, d.raised, d.active, d.resuming = time.Time{}, time.Time{}, time.Time{}, false, false
}

// Ratio is the short average over the current limit; above 1 is over it.
func (d *FrameSize) Ratio() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.limit(); l > 0 {
		return d.short / l
	}
	return 0
}

// Active reports whether movement is going on.
func (d *FrameSize) Active() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active
}

// Debug returns about one point per second for the last History.
func (d *FrameSize) Debug() []Point {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Point(nil), d.history...)
}

func ema(prev, v float64, dt, tau time.Duration) float64 {
	a := 1 - math.Exp(-float64(dt)/float64(tau))
	return prev + a*(v-prev)
}

// Feed takes one frame. Keyframes are ignored: their size says nothing about movement. Movement starts only when,
// over MinOn, the short average stayed above the limit, at least half the frames themselves were above it and one
// was within the last half second, so one short burst of big frames cannot start an event through the average's
// tail.
//
// The baseline is the median of the short average, taken once a second over the last Baseline, and the swing is
// the median distance from it (scaled to a standard deviation). Seconds above the limit and seconds of movement
// are left out, so neither a rise nor the movement itself can lift the limit; a median is not pulled down by a
// picture that dips, and a stretch of movement shorter than half the window cannot move it.
func (d *FrameSize) Feed(s Sample) Change {
	if s.Size <= 0 {
		return None
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if s.Key {
		return d.keyframe(s)
	}
	v := float64(s.Size)
	if d.started.IsZero() {
		d.started, d.last, d.short, d.pushed = s.Time, s.Time, v, s.Time
		d.learn(v)
		return None
	}
	dt := s.Time.Sub(d.last)
	if dt < 0 {
		dt = 0
	}
	d.last = s.Time
	if d.resuming {
		if s.Time.Sub(d.resumeAt) < d.opt.Resume && v > d.baseline*1.5 {
			d.record(s.Time)
			return None
		}
		d.resuming = false
	}
	d.short = ema(d.short, v, dt, d.opt.ShortTerm)
	tick := s.Time.Sub(d.pushed) >= time.Second || s.Time.Before(d.pushed)
	if tick {
		d.pushed = s.Time
	}
	if s.Time.Sub(d.started) < d.opt.Warmup || s.Time.Before(d.settleUntil) {
		if tick {
			d.learn(d.short)
		}
		d.record(s.Time)
		return None
	}
	limit := d.limit()
	change := None
	if d.short > limit {
		d.below = time.Time{}
		if d.above.IsZero() {
			d.above, d.aboveFrames, d.hotFrames = s.Time, 0, 0
		}
		d.aboveFrames++
		if v > limit {
			d.hotFrames++
			d.lastHot = s.Time
		}
		if !d.active && s.Time.Sub(d.above) >= d.opt.MinOn && 2*d.hotFrames >= d.aboveFrames &&
			s.Time.Sub(d.lastHot) < time.Second/2 &&
			(d.ended.IsZero() || s.Time.Sub(d.ended) >= d.opt.Cooldown) {
			d.active, d.activeSince, change = true, s.Time, Started
		}
	} else {
		d.above = time.Time{}
		if d.active {
			if d.below.IsZero() {
				d.below = s.Time
			} else if s.Time.Sub(d.below) >= d.opt.Quiet {
				d.active, d.ended, change = false, s.Time, Ended
			}
		}
	}
	switch {
	case d.short < d.baseline*(1+(d.opt.Threshold-1)/2):
		d.raised = time.Time{}
	case d.short > limit && d.raised.IsZero():
		d.raised = s.Time
	case !d.raised.IsZero() && s.Time.Sub(d.raised) >= d.opt.Relearn:
		ended := d.newScene(s.Time)
		d.record(s.Time)
		if change == Started {
			return None
		}
		return ended
	}
	if tick && !d.active && d.short <= limit {
		d.learn(d.short)
	}
	d.record(s.Time)
	return change
}

// learn adds one second's short average to the quiet window and takes the baseline and swing from it.
func (d *FrameSize) learn(v float64) {
	if n := int(d.opt.Baseline / time.Second); len(d.quiet) >= n {
		d.quiet = append(d.quiet[:0], d.quiet[len(d.quiet)-n+1:]...)
	}
	d.quiet = append(d.quiet, v)
	sorted := slices.Sorted(slices.Values(d.quiet))
	med := median(sorted)
	for i, x := range sorted {
		sorted[i] = math.Abs(x - med)
	}
	slices.Sort(sorted)
	d.baseline, d.swing = med, 1.4826*median(sorted)
}

func median(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// keyframe watches keyframe sizes for a change of scene. They jump when the picture itself changes (night to day,
// a lamp switched on or off) and barely move with ordinary movement. KeyframesForScene keyframes in a row more than
// twice or less than half the usual keyframe size make a new scene.
func (d *FrameSize) keyframe(s Sample) Change {
	v := float64(s.Size)
	if d.keyBase == 0 {
		d.keyBase = v
		return None
	}
	if r := v / d.keyBase; r > 2 || r < 0.5 {
		d.keyRun++
		if d.keyRun >= KeyframesForScene {
			d.keyBase, d.keyRun = v, 0
			return d.newScene(s.Time)
		}
		return None
	}
	d.keyRun = 0
	d.keyBase += 0.1 * (v - d.keyBase)
	return None
}

// KeyframesForScene is how many keyframes in a row must differ strongly in size before a new scene is taken.
const KeyframesForScene = 3

// newScene takes the current level as the new baseline, ends any movement and waits Settle before looking again.
// No movement is reported for a new scene.
func (d *FrameSize) newScene(at time.Time) Change {
	d.quiet = d.quiet[:0]
	d.learn(d.short)
	d.above, d.below, d.raised = time.Time{}, time.Time{}, time.Time{}
	d.settleUntil = at.Add(d.opt.Settle)
	if d.active {
		d.active, d.ended = false, at
		return Ended
	}
	return None
}

func (d *FrameSize) record(at time.Time) {
	if n := len(d.history); n > 0 && at.Sub(d.history[n-1].Time) < time.Second {
		d.history[n-1].Motion = d.history[n-1].Motion || d.active
		return
	}
	d.history = append(d.history, Point{Time: at.UTC().Truncate(time.Second), Baseline: math.Round(d.baseline),
		Short: math.Round(d.short), Threshold: math.Round(d.limit()), Motion: d.active})
	cut := 0
	for cut < len(d.history) && at.Sub(d.history[cut].Time) > d.opt.History {
		cut++
	}
	d.history = d.history[cut:]
}
