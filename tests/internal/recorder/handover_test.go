package recorder_test

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/fmp4"
	"argus/internal/recorder"
	"argus/internal/settings"
)

// liveEngine behaves like go2rtc's /api/stream.mp4: each request streams frames in real time until its duration
// runs out or the caller goes away. It counts how many readers each stream has, and notes every moment a stream
// that had a reader was left with none (the engine would hang up on the camera then).
type liveEngine struct {
	mu       sync.Mutex
	open     map[string]int
	maxOpen  map[string]int
	hangups  map[string]int
	requests []string
	frame    atomic.Int64
}

func newLiveEngine() *liveEngine {
	return &liveEngine{open: map[string]int{}, maxOpen: map[string]int{}, hangups: map[string]int{}}
}

func (e *liveEngine) now() time.Time {
	return time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC).Add(time.Duration(e.frame.Load()) * 100 * time.Millisecond)
}

func (e *liveEngine) fetch(ctx context.Context, _ string, q url.Values) (io.ReadCloser, error) {
	src := q.Get("src")
	secs, _ := strconv.Atoi(q.Get("duration"))
	e.mu.Lock()
	e.open[src]++
	e.maxOpen[src] = max(e.maxOpen[src], e.open[src])
	e.requests = append(e.requests, src)
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	return &liveBody{e: e, src: src, ctx: ctx, cancel: cancel, buf: fakeStream(nil), first: true}, nil
}

func (e *liveEngine) counts(src string) (open, maxOpen, hangups, requests int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.requests {
		if r == src {
			requests++
		}
	}
	return e.open[src], e.maxOpen[src], e.hangups[src], requests
}

type liveBody struct {
	e      *liveEngine
	src    string
	ctx    context.Context
	cancel context.CancelFunc
	buf    []byte
	first  bool
	once   sync.Once
}

func (b *liveBody) Read(p []byte) (int, error) {
	for len(b.buf) == 0 {
		select {
		case <-b.ctx.Done():
			b.release()
			return 0, io.EOF
		case <-time.After(10 * time.Millisecond):
		}
		b.e.frame.Add(1)
		b.buf = fakeFragment(1000, b.first)
		b.first = false
	}
	n := copy(p, b.buf)
	b.buf = b.buf[n:]
	return n, nil
}

func (b *liveBody) release() {
	b.once.Do(func() {
		b.cancel()
		b.e.mu.Lock()
		b.e.open[b.src]--
		if b.e.open[b.src] == 0 {
			b.e.hangups[b.src]++
		}
		b.e.mu.Unlock()
	})
}

func (b *liveBody) Close() error {
	b.release()
	return nil
}

type switchable struct {
	mu  sync.Mutex
	set settings.Settings
}

func (s *switchable) get() settings.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set
}

func (s *switchable) camera(c settings.Camera) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cams := map[string]settings.Camera{"cam2": {}, "cam1": c}
	s.set.Cameras = cams
}

func liveRecorder(t *testing.T, e *liveEngine, sw *switchable, segment time.Duration) (*recorder.Recorder, string, func()) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: segment,
		Settings: sw.get, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: e.fetch, Logf: func(string, ...any) {}, Now: e.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		Overlap: 400 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	return rec, root, func() {
		cancel()
		<-done
		rec.Close()
	}
}

func TestTheCameraIsNeverLeftWithoutAReaderBetweenSegments(t *testing.T) {
	e := newLiveEngine()
	sw := &switchable{set: settings.Defaults([]string{"cam1", "cam2"}, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	sw.camera(settings.Camera{Recording: true})
	rec, root, stop := liveRecorder(t, e, sw, 2*time.Second)
	waitFor(t, "four segment requests", func() bool { _, _, _, n := e.counts("cam1_sd"); return n >= 4 })
	_, maxOpen, hangups, _ := e.counts("cam1_sd")
	if hangups != 0 {
		t.Errorf("the camera was left without a reader %d times between segments; the engine would have dialled it again each time", hangups)
	}
	if maxOpen != 2 {
		t.Errorf("at most %d requests were open at once, want 2 during each handover", maxOpen)
	}
	stop()
	final, parts := files(t, root)
	if len(final) < 3 || len(parts) != 0 {
		t.Errorf("segments %v, parts %v; want at least three whole segments and no leftovers", final, parts)
	}
	if !rec.Recording("cam1") && len(final) == 0 {
		t.Error("nothing was recorded")
	}
}

func TestWatchingAndRecordingHandOverWithoutAHangUp(t *testing.T) {
	e := newLiveEngine()
	sw := &switchable{set: settings.Defaults([]string{"cam1", "cam2"}, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	sw.camera(settings.Camera{MotionAlerts: true})
	rec, root, stop := liveRecorder(t, e, sw, 2*time.Second)
	defer stop()
	waitFor(t, "watching", func() bool { open, _, _, _ := e.counts("cam1_sd"); return open == 1 })

	sw.camera(settings.Camera{MotionAlerts: true, Recording: true})
	rec.Reconsider()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") })
	waitFor(t, "the watch to end once recording has video", func() bool { open, _, _, _ := e.counts("cam1_sd"); return open == 1 })
	if _, _, hangups, _ := e.counts("cam1_sd"); hangups != 0 {
		t.Errorf("switching recording on with motion alerts on hung up on the camera %d times", hangups)
	}

	sw.camera(settings.Camera{MotionAlerts: true})
	rec.Reconsider()
	waitFor(t, "recording to stop", func() bool { return !rec.Recording("cam1") })
	waitFor(t, "only the watch left", func() bool {
		open, _, _, _ := e.counts("cam1_sd")
		_, parts := files(t, root)
		return open == 1 && len(parts) == 0
	})
	if _, _, hangups, _ := e.counts("cam1_sd"); hangups != 0 {
		t.Errorf("switching recording off with motion alerts on hung up on the camera %d times", hangups)
	}

	sw.camera(settings.Camera{})
	rec.Reconsider()
	waitFor(t, "the camera to be let go", func() bool { open, _, _, _ := e.counts("cam1_sd"); return open == 0 })
}

func TestRecordingOffWithNothingElseWantedLetsTheCameraGoAtOnce(t *testing.T) {
	e := newLiveEngine()
	sw := &switchable{set: settings.Defaults([]string{"cam1", "cam2"}, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	sw.camera(settings.Camera{Recording: true})
	rec, root, stop := liveRecorder(t, e, sw, 10*time.Second)
	defer stop()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") })
	sw.camera(settings.Camera{})
	start := time.Now()
	rec.Reconsider()
	waitFor(t, "the camera to be let go", func() bool { open, _, _, _ := e.counts("cam1_sd"); return open == 0 })
	if took := time.Since(start); took > time.Second {
		t.Errorf("letting the camera go took %s", took)
	}
	waitFor(t, "the unfinished part to be removed", func() bool { _, parts := files(t, root); return len(parts) == 0 })
	if final, _ := files(t, root); len(final) != 0 {
		t.Errorf("a recording stopped with under 2 seconds of video was kept: %v", final)
	}
}

func stopAfter(t *testing.T, motionAfter bool, wait time.Duration) (string, []string) {
	t.Helper()
	e := newLiveEngine()
	sw := &switchable{set: settings.Defaults([]string{"cam1", "cam2"}, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	sw.camera(settings.Camera{Recording: true, MotionAlerts: motionAfter})
	rec, root, stop := liveRecorder(t, e, sw, 30*time.Second)
	defer stop()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") })
	time.Sleep(wait)
	sw.camera(settings.Camera{MotionAlerts: motionAfter})
	rec.Reconsider()
	waitFor(t, "the stopped part to be dealt with", func() bool { _, parts := files(t, root); return len(parts) == 0 && !rec.Recording("cam1") })
	time.Sleep(100 * time.Millisecond)
	final, _ := files(t, root)
	return root, final
}

func TestSwitchingRecordingOffKeepsWhatWasRecorded(t *testing.T) {
	for _, motion := range []bool{false, true} {
		_, final := stopAfter(t, motion, 500*time.Millisecond)
		if len(final) != 1 {
			t.Fatalf("motion alert %v: after switching off part-way, files %v; want the part kept as one shorter segment", motion, final)
		}
		data, err := os.ReadFile(final[0])
		if err != nil {
			t.Fatal(err)
		}
		info, err := fmp4.Measure(bytes.NewReader(data))
		if err != nil || info.Complete != int64(len(data)) || info.Frames < 20 {
			t.Errorf("motion alert %v: the kept file %+v (%d bytes, %v) is not cut at a whole fragment", motion, info, len(data), err)
		}
		_, length, ok := strings.Cut(strings.TrimSuffix(filepath.Base(final[0]), "ms.mp4"), "Z-")
		if want := strconv.Itoa(int(info.Length.Milliseconds())); !ok || length != want {
			t.Errorf("motion alert %v: %s is named %s ms long, the file holds %s ms", motion, filepath.Base(final[0]), length, want)
		}
	}
}

func TestSwitchingMotionOnWhileRecordingStartsTheDetectorAtOnce(t *testing.T) {
	e := newLiveEngine()
	sw := &switchable{set: settings.Defaults([]string{"cam1", "cam2"}, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	sw.camera(settings.Camera{Recording: true})
	rec, _, stop := liveRecorder(t, e, sw, 30*time.Second)
	defer stop()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") })
	if st := rec.MotionStats("cam1"); st.NoFramesFor != nil {
		t.Errorf("frames were counted for motion while motion was not wanted: %+v", st)
	}
	sw.camera(settings.Camera{Recording: true, MotionAlerts: true})
	on := time.Now()
	waitFor(t, "the detector to read the running recording", func() bool { return rec.MotionStats("cam1").NoFramesFor != nil })
	if took := time.Since(on); took > 3*time.Second {
		t.Errorf("the detector started %s after motion was switched on, want within a few seconds, not at the next segment", took)
	}
	if _, _, _, n := e.counts("cam1_sd"); n != 1 {
		t.Errorf("%d requests to the camera, want the one recording request", n)
	}
}

// slowVideo is an engine that answers at once with the stream's header but sends video only after wait, as the
// real engine does while it waits for a camera's next keyframe; it notes when each request was made.
type slowVideo struct {
	wait, answer time.Duration
	mu           sync.Mutex
	asked        []time.Time
}

func (s *slowVideo) fetch(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
	s.mu.Lock()
	s.asked = append(s.asked, time.Now())
	s.mu.Unlock()
	select {
	case <-time.After(s.answer):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	whole := fakeStream([]uint32{100, 100, 100})
	header := whole[:bytes.Index(whole, []byte("moof"))-4]
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(header)
		select {
		case <-time.After(s.wait):
			_, _ = pw.Write(whole[len(header):])
		case <-ctx.Done():
		}
		<-ctx.Done()
		pw.CloseWithError(ctx.Err())
	}()
	return pr, nil
}

func (s *slowVideo) requests() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.asked...)
}

func TestTheOverlapFollowsEachCamerasWaitForVideo(t *testing.T) {
	eng := &slowVideo{wait: 2500 * time.Millisecond}
	g := newRig(t, func(o *recorder.Options) { o.Segment = 40 * time.Second; o.Fetch = eng.fetch })
	if got := g.rec.Overlap("cam1", time.Minute); got != recorder.DefaultOverlap {
		t.Fatalf("before any request the overlap is %s, want %s", got, recorder.DefaultOverlap)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "the request", func() bool { return len(eng.requests()) > 0 })
	time.Sleep(time.Second)
	if g.rec.Recording("cam1") {
		t.Error("the stream's header alone made the camera count as recording")
	}
	waitFor(t, "the video", func() bool { return g.rec.Recording("cam1") })
	got := g.rec.Overlap("cam1", time.Minute)
	if got < 4400*time.Millisecond || got > 5*time.Second {
		t.Errorf("after a 2.5 s wait for video the overlap is %s, want about 4.5 s", got)
	}
	if q := g.rec.Overlap("cam1", 8*time.Second); q != 2*time.Second {
		t.Errorf("for an 8-second request the overlap is %s, want a quarter of it", q)
	}
	if o := g.rec.Overlap("cam2", time.Minute); o != recorder.DefaultOverlap {
		t.Errorf("a camera never asked has overlap %s", o)
	}
}

func TestTheHandoverCountsFromTheRequestNotItsAnswer(t *testing.T) {
	eng := &slowVideo{answer: 700 * time.Millisecond}
	g := newRig(t, func(o *recorder.Options) {
		o.Segment, o.Overlap, o.Fetch = 4*time.Second, time.Second, eng.fetch
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "the second request", func() bool { return len(eng.requests()) >= 2 })
	asked := eng.requests()
	if gap := asked[1].Sub(asked[0]); gap < 2800*time.Millisecond || gap > 3300*time.Millisecond {
		t.Errorf("the next request came %s after the first, want 3 s (segment 4 s less the 1 s overlap), counted from the request", gap)
	}
}
