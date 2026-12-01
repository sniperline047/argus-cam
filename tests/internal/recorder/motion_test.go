package recorder_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/recorder"
	"argus/internal/settings"
)

func mbox(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out, uint32(8+len(body)))
	copy(out[4:], typ)
	return append(out, body...)
}

func mu32(vals ...uint32) []byte {
	out := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint32(out[4*i:], v)
	}
	return out
}

func fakeStream(sizes []uint32) []byte {
	trak := mbox("trak", mbox("tkhd", mu32(0, 0, 0, 1, 0)), mbox("mdia", mbox("mdhd", mu32(0, 0, 0, 10000, 0, 0)), mbox("hdlr", mu32(0, 0), []byte("vide"), mu32(0, 0, 0))))
	out := append(mbox("ftyp", []byte("isom")), mbox("moov", trak)...)
	for i, size := range sizes {
		out = append(out, fakeFragment(size, i == 0)...)
	}
	return out
}

func fakeFragment(size uint32, key bool) []byte {
	flags := uint32(0x1010000)
	if key {
		flags = 0x2000000
		size = 20000
	}
	moof := mbox("moof", mbox("traf", mbox("tfhd", mu32(0x020038, 1, 1000, size, flags)), mbox("trun", mu32(1, 1, 0))))
	return append(moof, mbox("mdat", make([]byte, size))...)
}

// motionRig fakes a clock that moves 100 ms each time it is read and an engine whose frames are small, then big
// for a while (from frame busyFrom to busyTo), then small again.
type motionRig struct {
	frame            atomic.Int64
	fetches          atomic.Int32
	busyFrom, busyTo int64
	perFetch         int
	open, maxOpen    atomic.Int32
	mu               sync.Mutex
	motion           []bool
	uploaded         []string
	caughtUp         func() bool
}

// follow makes the fake engine wait, before each new frame, until camera id's frame reader is less than a second
// behind, as a real camera's pace allows. Without it a request of more than recorder.FeedBuffer frames arrives
// all at once, and on a busy or single-core machine the reader falls that far behind and starts over.
func (m *motionRig) follow(rec *recorder.Recorder, id string) {
	m.caughtUp = func() bool {
		s := rec.MotionStats(id)
		if s.NoFramesFor == nil {
			return m.frame.Load() == 0
		}
		return *s.NoFramesFor == 0
	}
}

// pace waits for the frame reader when follow was called. A second request open at the same time, or a reader
// that cannot see frames yet (its gate still shut), lets the frame through after a second rather than hang.
func (m *motionRig) pace() {
	if m.caughtUp == nil || m.open.Load() > 1 {
		return
	}
	deadline := time.Now().Add(time.Second)
	for !m.caughtUp() && time.Now().Before(deadline) {
		runtime.Gosched()
	}
}

// now is the rig's clock: 100 ms per frame the fake engine has produced, so time follows the video, not how often
// anyone asks for it.
func (m *motionRig) now() time.Time {
	return time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC).Add(time.Duration(m.frame.Load()) * 100 * time.Millisecond)
}

// fetch returns a stream that produces its frames one at a time as they are read, moving the clock with each.
func (m *motionRig) fetch(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
	m.fetches.Add(1)
	if n := m.open.Add(1); n > m.maxOpen.Load() {
		m.maxOpen.Store(n)
	}
	return &counted{m: m, buf: fakeStream(nil), left: m.perFetch, first: true}, nil
}

type counted struct {
	m     *motionRig
	buf   []byte
	left  int
	first bool
	once  sync.Once
}

func (c *counted) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		if c.left == 0 {
			return 0, io.EOF
		}
		c.left--
		c.m.pace()
		n := c.m.frame.Add(1)
		size := uint32(1000)
		if n >= c.m.busyFrom && n < c.m.busyTo {
			size = 4000
		}
		c.buf = fakeFragment(size, c.first)
		c.first = false
	}
	k := copy(p, c.buf)
	c.buf = c.buf[k:]
	return k, nil
}

func (c *counted) Close() error {
	c.once.Do(func() { c.m.open.Add(-1) })
	return nil
}

func TestMotionModeKeepsOnlyTheMinutesAroundMovement(t *testing.T) {
	m := &motionRig{busyFrom: 1000, busyTo: 1150, perFetch: 200}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Recording.Mode = settings.RecordOnMotion
	set.Cameras["cam2"] = settings.Camera{}
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(id string, started bool, _ time.Time) {
			m.mu.Lock()
			m.motion = append(m.motion, started)
			m.mu.Unlock()
		},
		OnMotionSegment: func(s recorder.Segment, _ string) {
			m.mu.Lock()
			m.uploaded = append(m.uploaded, s.ID)
			m.mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "ten segments", func() bool { return m.fetches.Load() >= 11 })
	cancel()
	<-done

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.motion) != 2 || !m.motion[0] || m.motion[1] {
		t.Errorf("motion changes = %v, want one start and one end", m.motion)
	}
	var kept []recorder.Segment
	for _, d := range rec.Days("cam1") {
		kept = append(kept, rec.Segments("cam1", d)...)
	}
	if len(kept) != 4 {
		t.Fatalf("%d segments kept, want exactly 4: the two with movement (frames 1000 to about 1250 fall in segments 6 and 7) and one either side: %+v", len(kept), kept)
	}
	if len(m.uploaded) != 2 {
		t.Errorf("segments offered for upload = %v, want exactly the two with movement in them", m.uploaded)
	}
	if got := m.maxOpen.Load(); got != 1 {
		t.Errorf("%d streams were open to the camera at once; the detector must read the recorder's stream", got)
	}
}

func TestWatchingWithoutRecordingWritesNothing(t *testing.T) {
	m := &motionRig{busyFrom: 400, busyTo: 550, perFetch: 200}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
	set.Cameras["cam2"] = settings.Camera{}
	root := filepath.Join(t.TempDir(), "recordings")
	var starts atomic.Int32
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond,
		OnMotion: func(_ string, started bool, _ time.Time) {
			if started {
				starts.Add(1)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "a movement", func() bool { return starts.Load() == 1 })
	cancel()
	<-done
	final, parts := files(t, root)
	if len(final)+len(parts) != 0 {
		t.Errorf("watching for movement with recording off wrote %v %v", final, parts)
	}
	if rec.Recording("cam1") {
		t.Error("watching was reported as recording")
	}
	if pts := rec.MotionDebug("cam1"); len(pts) == 0 {
		t.Error("no debug points while watching")
	}
}

func motionRecorder(t *testing.T, m *motionRig, set func() settings.Settings) (*recorder.Recorder, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: set, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(_ string, started bool, _ time.Time) {
			m.mu.Lock()
			m.motion = append(m.motion, started)
			m.mu.Unlock()
		},
		OnMotionSegment: func(s recorder.Segment, _ string) {
			m.mu.Lock()
			m.uploaded = append(m.uploaded, s.ID)
			m.mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close() })
	return rec, root
}

func keptSegments(rec *recorder.Recorder, cam string) []recorder.Segment {
	var kept []recorder.Segment
	for _, d := range rec.Days(cam) {
		kept = append(kept, rec.Segments(cam, d)...)
	}
	slices.SortFunc(kept, func(a, b recorder.Segment) int { return a.Start.Compare(b.Start) })
	return kept
}

func motionOnly() settings.Settings {
	s := settings.Defaults([]string{"cam1", "cam2"}, "log")
	s.Recording.Mode = settings.RecordOnMotion
	s.Cameras["cam2"] = settings.Camera{}
	return s
}

func TestMotionAcrossThreeSegmentsKeepsThemAndOneEitherSide(t *testing.T) {
	m := &motionRig{busyFrom: 1150, busyTo: 1600, perFetch: 200}
	rec, _ := motionRecorder(t, m, motionOnly)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "fourteen segments", func() bool { return m.fetches.Load() >= 15 })
	cancel()
	<-done
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := keptSegments(rec, "cam1")
	if len(kept) < 4 || len(kept) > 6 {
		t.Fatalf("%d segments kept, want those with movement plus one either side: %+v", len(kept), kept)
	}
	uploaded := map[string]bool{}
	for _, id := range m.uploaded {
		uploaded[id] = true
	}
	if len(uploaded) < 2 {
		t.Errorf("segments with movement = %v, want at least two for movement across a boundary", m.uploaded)
	}
	if uploaded[kept[0].ID] || uploaded[kept[len(kept)-1].ID] {
		t.Errorf("the first and last kept segments should be the quiet neighbours, not movement: kept %v, movement %v", kept, m.uploaded)
	}
	for i := 1; i < len(kept); i++ {
		if gap := kept[i].Start.Sub(kept[i-1].End); gap > 5*time.Second {
			t.Errorf("kept segments are not one stretch: a gap of %s before %s", gap, kept[i].ID)
		}
	}
	for id := range uploaded {
		found := false
		for _, s := range kept {
			found = found || s.ID == id
		}
		if !found {
			t.Errorf("segment %s with movement was offered for upload but deleted", id)
		}
	}
}

func TestStoppingDuringMovementEndsItAndKeepsItsSegments(t *testing.T) {
	m := &motionRig{busyFrom: 900, busyTo: 1 << 40, perFetch: 200}
	rec, root := motionRecorder(t, m, motionOnly)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "movement", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.motion) > 0 })
	waitFor(t, "two more segments", func() bool { return m.fetches.Load() >= 8 })
	cancel()
	<-done
	waitFor(t, "the movement ended at shutdown", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		n := len(m.motion)
		return n >= 2 && !m.motion[n-1]
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := keptSegments(rec, "cam1")
	if len(kept) == 0 {
		t.Fatal("no segment was kept from a stretch with movement")
	}
	for _, id := range m.uploaded {
		if _, err := rec.Lookup(id); err != nil {
			t.Errorf("segment %s with movement was deleted at shutdown", id)
		}
	}
	_, parts := files(t, root)
	if len(parts) != 0 {
		t.Errorf("part files left after a stop mid-segment: %v", parts)
	}
}

func TestOneStreamPerCameraWhateverTheMix(t *testing.T) {
	m := &motionRig{busyFrom: 600, busyTo: 700, perFetch: 50}
	var mu sync.Mutex
	current := settings.Defaults([]string{"cam1", "cam2"}, "log")
	current.Cameras["cam2"] = settings.Camera{}
	current.Recording.Mode = settings.RecordAlways
	get := func() settings.Settings { mu.Lock(); defer mu.Unlock(); return current.Clone() }
	rec, _ := motionRecorder(t, m, get)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	mixes := []func(s *settings.Settings){
		func(s *settings.Settings) {
			s.Recording.Mode = settings.RecordAlways
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
		},
		func(s *settings.Settings) {
			s.Recording.Mode = settings.RecordOff
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
		},
		func(s *settings.Settings) {
			s.Recording.Mode = settings.RecordOnMotion
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: false, Recording: true}
		},
		func(s *settings.Settings) {
			s.Recording.Mode = settings.RecordOnMotion
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
		},
		func(s *settings.Settings) {
			s.Recording.Mode = settings.RecordAlways
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: false, Recording: true}
		},
	}
	for round := 0; round < 3; round++ {
		for _, mix := range mixes {
			mu.Lock()
			mix(&current)
			mu.Unlock()
			rec.Reconsider()
			before := m.fetches.Load()
			waitFor(t, "a stream under this mix", func() bool { return m.fetches.Load() > before })
		}
	}
	cancel()
	<-done
	if got := m.maxOpen.Load(); got > 2 {
		t.Errorf("%d requests were open to the camera at once; want at most 2, the old and new one during a handover (one engine stream, one camera connection)", got)
	}
}

func TestTurningWatchingOffEndsMovementOnce(t *testing.T) {
	m := &motionRig{busyFrom: 600, busyTo: 1 << 40, perFetch: 100}
	var mu sync.Mutex
	current := settings.Defaults([]string{"cam1", "cam2"}, "log")
	current.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
	current.Cameras["cam2"] = settings.Camera{}
	current.Recording.Mode = settings.RecordOff
	get := func() settings.Settings { mu.Lock(); defer mu.Unlock(); return current.Clone() }
	rec, _ := motionRecorder(t, m, get)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "movement", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.motion) > 0 })
	mu.Lock()
	current.Cameras["cam1"] = settings.Camera{}
	mu.Unlock()
	rec.Reconsider()
	time.Sleep(time.Second)
	cancel()
	<-done
	m.mu.Lock()
	defer m.mu.Unlock()
	ends := 0
	for _, started := range m.motion {
		if !started {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("after watching was switched off, movement ended %d times, want once: %v", ends, m.motion)
	}
	if rec.MotionActive("cam1") {
		t.Error("movement is still reported as going on after watching stopped")
	}
}

func TestASlowMotionCallbackNeverHoldsUpRecording(t *testing.T) {
	m := &motionRig{busyFrom: 300, busyTo: 450, perFetch: 200}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Recording.Mode = settings.RecordAlways
	set.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
	set.Cameras["cam2"] = settings.Camera{}
	release := make(chan struct{})
	var called atomic.Int32
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(string, bool, time.Time) {
			called.Add(1)
			<-release
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "the callback to be called", func() bool { return called.Load() >= 1 })
	at := m.fetches.Load()
	waitFor(t, "recording to carry on while the callback is stuck", func() bool { return m.fetches.Load() >= at+4 })
	close(release)
	cancel()
	<-done
	rec.Close()
}

func TestADeletedSegmentIsNeverOfferedForUpload(t *testing.T) {
	m := &motionRig{busyFrom: 1000, busyTo: 1150, perFetch: 200}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Recording.Mode = settings.RecordOnMotion
	set.Cameras["cam2"] = settings.Camera{}
	root := filepath.Join(t.TempDir(), "recordings")
	var offered []string
	var mu sync.Mutex
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(_ string, started bool, _ time.Time) {
			if !started {
				return
			}
			files, _ := filepath.Glob(filepath.Join(root, "cam1", "*", "*.mp4"))
			for _, f := range files {
				_ = os.Remove(f)
			}
		},
		OnMotionSegment: func(s recorder.Segment, path string) {
			mu.Lock()
			offered = append(offered, s.ID)
			mu.Unlock()
			if _, err := os.Stat(path); err != nil {
				t.Errorf("segment %s was offered for upload but its file is gone", s.ID)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "ten segments", func() bool { return m.fetches.Load() >= 11 })
	cancel()
	<-done
	rec.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(offered) == 0 {
		t.Log("no segment was offered; every segment with movement was deleted first")
	}
}

func switchRun(t *testing.T, stream string, wantStart bool) int32 {
	t.Helper()
	m := &motionRig{busyFrom: 330, busyTo: 480, perFetch: 200}
	base := settings.Defaults([]string{"cam1", "cam2"}, "log")
	base.Cameras["cam2"] = settings.Camera{}
	base.Recording.Mode = settings.RecordAlways
	current := func() settings.Settings {
		s := base
		s.Cameras = map[string]settings.Camera{"cam2": {}, "cam1": {MotionAlerts: true, Recording: m.frame.Load() >= 200}}
		return s
	}
	var starts atomic.Int32
	rec, err := recorder.New(recorder.Options{Root: filepath.Join(t.TempDir(), "recordings"), Cameras: cams, Location: time.UTC,
		Stream: stream, Segment: time.Second, Settings: current, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(_ string, started bool, _ time.Time) {
			if started {
				starts.Add(1)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	if wantStart {
		waitFor(t, "a movement", func() bool { return starts.Load() >= 1 })
	} else {
		waitFor(t, "four requests", func() bool { return m.fetches.Load() >= 4 })
	}
	cancel()
	<-done
	rec.Close()
	return starts.Load()
}

func TestTheDetectorStartsOverWhenTheStreamChanges(t *testing.T) {
	if n := switchRun(t, "sd", true); n != 1 {
		t.Errorf("watching and then recording the same small stream: %d starts, want 1 (the detector carries on)", n)
	}
	if n := switchRun(t, "hd", false); n != 0 {
		t.Errorf("watching the small stream and then recording the sharp one: %d starts, want 0 (the detector warms up again)", n)
	}
}

func TestAShortGapDoesNotDecideTheSegmentBeforeMovement(t *testing.T) {
	m := &motionRig{busyFrom: 1520, busyTo: 1600, perFetch: 400}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Recording.Mode = settings.RecordOnMotion
	set.Cameras["cam2"] = settings.Camera{}
	var gaps atomic.Int32
	live := func(id string) bool {
		if id == "cam1" && m.frame.Load() == 1200 && gaps.Load() < 10 {
			gaps.Add(1)
			return false
		}
		return true
	}
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: live,
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	m.follow(rec, "cam1")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "eight segments", func() bool { return m.fetches.Load() >= 9 })
	cancel()
	<-done
	if gaps.Load() == 0 {
		t.Fatal("the camera never went away, so the gap was not tested")
	}
	var kept []recorder.Segment
	for _, d := range rec.Days("cam1") {
		kept = append(kept, rec.Segments("cam1", d)...)
	}
	if len(kept) != 4 {
		t.Errorf("%d segments kept after a short gap just before movement, want 4 (the one before the gap kept as a neighbour, two with movement, one after): %+v", len(kept), kept)
	}
}

func TestMovementInProgressEndsWhenTheDetectorStartsOver(t *testing.T) {
	m := &motionRig{busyFrom: 330, busyTo: 1 << 40, perFetch: 200}
	base := settings.Defaults([]string{"cam1", "cam2"}, "log")
	base.Cameras["cam2"] = settings.Camera{}
	base.Recording.Mode = settings.RecordAlways
	current := func() settings.Settings {
		s := base
		s.Cameras = map[string]settings.Camera{"cam2": {}, "cam1": {MotionAlerts: true, Recording: m.frame.Load() >= 600}}
		return s
	}
	rec, err := recorder.New(recorder.Options{Root: filepath.Join(t.TempDir(), "recordings"), Cameras: cams, Location: time.UTC,
		Stream: "hd", Segment: time.Second, Settings: current, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: m.fetch, Logf: func(string, ...any) {}, Now: m.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond,
		OnMotion: func(_ string, started bool, _ time.Time) {
			m.mu.Lock()
			m.motion = append(m.motion, started)
			m.mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "movement on the small stream", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.motion) > 0 })
	waitFor(t, "recording the sharp stream", func() bool { return m.frame.Load() >= 1100 })
	cancel()
	<-done
	rec.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	starts, ends := 0, 0
	for _, started := range m.motion {
		if started {
			starts++
		} else {
			ends++
		}
	}
	if starts == 0 || starts != ends || m.motion[len(m.motion)-1] {
		t.Errorf("motion changes = %v, want every movement ended when the detector started over on the sharp stream", m.motion)
	}
	if rec.MotionActive("cam1") {
		t.Error("the detector still reports movement after it started over")
	}
}

func TestAWatchThatBringsNoVideoWaitsBeforeAskingAgain(t *testing.T) {
	var asked atomic.Int32
	header := fakeStream(nil)
	g := newRig(t, func(o *recorder.Options) {
		o.Retry = 400 * time.Millisecond
		o.Fetch = func(context.Context, string, url.Values) (io.ReadCloser, error) {
			asked.Add(1)
			return io.NopCloser(bytes.NewReader(header)), nil
		}
	})
	g.change(func(s *settings.Settings) {
		s.Recording.Mode = settings.RecordOff
		s.Cameras["cam1"] = settings.Camera{MotionAlerts: true}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-done
	if n := asked.Load(); n < 2 || n > 5 {
		t.Errorf("a watch that only ever got the stream's header was asked for %d times in 1.5 s, want about 4 (one every 400 ms)", n)
	}
}
