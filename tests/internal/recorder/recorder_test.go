package recorder_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"argus/internal/config"
	"argus/internal/recorder"
	"argus/internal/settings"
)

var cams = []config.Camera{{ID: "cam1", Name: "Patio"}, {ID: "cam2", Name: "Cabin"}}

type rig struct {
	t        *testing.T
	root     string
	mu       sync.Mutex
	set      settings.Settings
	home     atomic.Bool
	offline  atomic.Bool
	free     atomic.Uint64
	asked    atomic.Int32
	lastSrc  atomic.Value
	video    []byte
	fail     atomic.Bool
	hold     time.Duration
	disk     []bool
	rec      *recorder.Recorder
	capBytes int64
	logs     []string
}

func newRig(t *testing.T, mutate func(*recorder.Options)) *rig {
	t.Helper()
	g := &rig{t: t, root: filepath.Join(t.TempDir(), "recordings"), video: fakeStream([]uint32{100, 100, 100, 100, 100, 100, 100, 100, 100, 100}), hold: 150 * time.Millisecond}
	g.set = settings.Defaults([]string{"cam1", "cam2"}, "log")
	g.set.Recording.Mode = settings.RecordAlways
	g.set.Cameras["cam2"] = settings.Camera{Recording: false}
	g.home.Store(true)
	g.free.Store(10 << 30)
	opt := recorder.Options{
		Root: g.root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: time.Second,
		Settings: func() settings.Settings { g.mu.Lock(); defer g.mu.Unlock(); return g.set.Clone() },
		AtHome:   g.home.Load,
		Live:     func(string) bool { return !g.offline.Load() },
		Fetch:    g.fetch,
		Free:     func(string) (uint64, error) { return g.free.Load(), nil },
		OnDisk:   func(low bool, _ uint64) { g.mu.Lock(); g.disk = append(g.disk, low); g.mu.Unlock() },
		Logf: func(f string, a ...any) {
			g.mu.Lock()
			g.logs = append(g.logs, f)
			g.mu.Unlock()
		},
		Retry: 50 * time.Millisecond, Poll: 50 * time.Millisecond,
	}
	if mutate != nil {
		mutate(&opt)
	}
	rec, err := recorder.New(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close() })
	g.rec = rec
	return g
}

func (g *rig) change(f func(*settings.Settings)) {
	g.mu.Lock()
	f(&g.set)
	g.mu.Unlock()
}

func (g *rig) fetch(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
	g.asked.Add(1)
	g.lastSrc.Store(path + "?" + q.Encode())
	if g.fail.Load() {
		return nil, errors.New("engine says no")
	}
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(g.video)
		select {
		case <-ctx.Done():
			pw.CloseWithError(ctx.Err())
		case <-time.After(g.hold):
			pw.Close()
		}
	}()
	return pr, nil
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func files(t *testing.T, root string) (final, parts []string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if strings.HasSuffix(p, ".part") {
				parts = append(parts, p)
			} else {
				final = append(final, p)
			}
		}
		return nil
	})
	return final, parts
}

func TestRecordsSegmentsForTheChosenCameraOnly(t *testing.T) {
	g := newRig(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	waitFor(t, "two segments", func() bool {
		d := g.rec.Days("cam1")
		return len(d) == 1 && len(g.rec.Segments("cam1", d[0])) >= 2
	})
	if !g.rec.Recording("cam1") || g.rec.Recording("cam2") {
		t.Error("recording state is wrong: cam1 should be recording, cam2 should not")
	}
	cancel()
	<-done
	if src, _ := g.lastSrc.Load().(string); !strings.Contains(src, "src=cam1_sd") || !strings.Contains(src, "duration=1") || !strings.HasPrefix(src, "/api/stream.mp4?") {
		t.Errorf("engine was asked for %q", src)
	}
	final, parts := files(t, g.root)
	if len(parts) != 0 {
		t.Errorf("half-written segments left behind: %v", parts)
	}
	for _, f := range final {
		rel, _ := filepath.Rel(g.root, f)
		if !strings.HasPrefix(rel, "cam1"+string(filepath.Separator)) || filepath.Ext(f) != ".mp4" {
			t.Errorf("unexpected file %s", rel)
		}
		info, _ := os.Stat(f)
		if info.Mode().Perm() != 0o600 || info.Size() != int64(len(g.video)) {
			t.Errorf("%s: mode %o size %d", rel, info.Mode().Perm(), info.Size())
		}
	}
	day := g.rec.Days("cam1")[0]
	segs := g.rec.Segments("cam1", day)
	for _, s := range segs {
		if !strings.HasPrefix(s.ID, "cam1-") || s.Bytes != int64(len(g.video)) || s.End.Sub(s.Start) != time.Second {
			t.Errorf("segment %+v", s)
		}
		if s.Start.Location() != time.UTC {
			t.Errorf("segment start %v is not UTC", s.Start)
		}
	}
	info, _ := os.Stat(g.root)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("recordings folder mode = %o, want 700", info.Mode().Perm())
	}

	again, err := recorder.New(recorder.Options{Root: g.root, Cameras: cams, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return g.set }, AtHome: g.home.Load, Live: func(string) bool { return true },
		Fetch: g.fetch, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := again.Segments("cam1", day); len(got) != len(segs) {
		t.Errorf("rebuilt index has %d segments, want %d", len(got), len(segs))
	}
}

func TestStopsWhenTheReasonGoesAndDiscardsThePart(t *testing.T) {
	for name, stop := range map[string]func(g *rig){
		"recording off":     func(g *rig) { g.change(func(s *settings.Settings) { s.Recording.Mode = settings.RecordOff }) },
		"camera switch off": func(g *rig) { g.change(func(s *settings.Settings) { s.Cameras["cam1"] = settings.Camera{} }) },
		"left home":         func(g *rig) { g.home.Store(false) },
		"camera offline":    func(g *rig) { g.offline.Store(true) },
	} {
		g := newRig(t, nil)
		g.hold = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); g.rec.Run(ctx) }()
		waitFor(t, name+": recording to start", func() bool { return g.rec.Recording("cam1") })
		stop(g)
		waitFor(t, name+": recording to stop", func() bool { return !g.rec.Recording("cam1") })
		waitFor(t, name+": the part to go", func() bool { _, parts := files(t, g.root); return len(parts) == 0 })
		final, parts := files(t, g.root)
		if len(parts) != 0 || len(final) != 0 {
			t.Errorf("%s: left %v and %v", name, final, parts)
		}
		if ok, why := g.rec.Wanted("cam1"); ok || why == "" {
			t.Errorf("%s: Wanted = %v %q", name, ok, why)
		}
		cancel()
		<-done
	}
}

func TestEngineFailureIsRetriedAndLoggedOnce(t *testing.T) {
	g := newRig(t, nil)
	g.fail.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	waitFor(t, "several tries", func() bool { return g.asked.Load() >= 4 })
	cancel()
	<-done
	g.mu.Lock()
	n := 0
	for _, l := range g.logs {
		if strings.Contains(l, "recording %s") {
			n++
		}
	}
	g.mu.Unlock()
	if n != 1 {
		t.Errorf("the same failure was logged %d times, want once", n)
	}
	final, parts := files(t, g.root)
	if len(final)+len(parts) != 0 {
		t.Errorf("files left after failures: %v %v", final, parts)
	}
}

func TestEachCameraKeepsWithinItsShare(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	write := func(cam, day, name string, size int) string {
		p := filepath.Join(root, cam, day, segmentName(day, name+".mp4"))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ancient := write("cam1", "2026-11-01", "100000", 100)
	old := write("cam1", "2026-11-29", "100000", 100)
	mid := write("cam1", "2026-11-30", "080000", 100)
	fresh := write("cam1", "2026-11-30", "110000", 100)
	other := write("cam2", "2026-10-01", "100000", 100)
	part := filepath.Join(root, "cam1", "2026-11-30", ".115900.mp4.part")
	_ = os.WriteFile(part, []byte("half"), 0o600)
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	opt := recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", CapBytes: 500,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}, Now: func() time.Time { return now }}
	rec, err := recorder.New(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Error("a half-written segment from a crash was not removed at start")
	}
	rec.Prune()
	for p, want := range map[string]bool{ancient: false, old: false, mid: true, fresh: true, other: true} {
		_, err := os.Stat(p)
		if exists := err == nil; exists != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(filepath.Dir(p))+"/"+filepath.Base(p), exists, want)
		}
	}
	if _, err := os.Stat(filepath.Dir(ancient)); !os.IsNotExist(err) {
		t.Error("an emptied day folder was left behind")
	}
	if days := rec.Days("cam1"); strings.Join(days, ",") != "2026-11-30" {
		t.Errorf("days after pruning = %v", days)
	}
	st := rec.Status()
	if st.UsedBytes != 300 || st.CapBytes != 500 || st.Oldest == nil || !st.Oldest.Equal(time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("status = %+v", st)
	}
	if len(st.Cameras) != 2 || st.Cameras[0].ID != "cam1" || st.Cameras[0].UsedBytes != 200 || st.Cameras[0].ShareBytes != 250 ||
		st.Cameras[0].Oldest == nil || !st.Cameras[0].Oldest.Equal(time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)) ||
		st.Cameras[1].UsedBytes != 100 || st.Cameras[1].ShareBytes != 250 {
		t.Errorf("per camera = %+v", st.Cameras)
	}
}

func TestTheShareFollowsTheSettings(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	set.Recording.CapGB = 3
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	if got, want := rec.ShareBytes(), int64(3<<30)/2; got != want {
		t.Errorf("share = %d, want %d (capGB split equally)", got, want)
	}
	if st := rec.Status(); st.CapBytes != 3<<30 {
		t.Errorf("capBytes = %d, want 3 GB", st.CapBytes)
	}
}

func TestHowLongAShareHolds(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	for i := range 3 {
		seg(t, root, "cam1", now.Add(time.Duration(i-3)*time.Minute), 60, 600)
	}
	seg(t, root, "cam2", now.Add(-time.Minute), 30, 600)
	rec := quietRecorder(t, root, now, 20000)
	st := rec.Status()
	if h := st.Cameras[0].HoldsSeconds; h == nil || *h != 1000 {
		t.Errorf("cam1 holds %v seconds, want 1000 (10000 bytes at 10 bytes a second)", h)
	}
	if h := st.Cameras[1].HoldsSeconds; h != nil {
		t.Errorf("cam2 with only half a minute recorded holds %d seconds, want unknown", *h)
	}
	if _, ok := rec.Room(); ok {
		t.Error("room was reported without a way to read free space")
	}
}

func TestDiskShortDeletesTheOldestOfAllCameras(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	a := seg(t, root, "cam1", now.Add(-4*time.Hour), 60, 100)
	b := seg(t, root, "cam2", now.Add(-3*time.Hour), 60, 100)
	c := seg(t, root, "cam1", now.Add(-2*time.Hour), 60, 100)
	d := seg(t, root, "cam2", now.Add(-time.Hour), 60, 100)
	gone := func() uint64 {
		var n uint64
		for _, p := range []string{a, b, c, d} {
			if _, err := os.Stat(p); err != nil {
				n += 100
			}
		}
		return n
	}
	var lows []bool
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", MinFree: 1000,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch:  func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Free:   func(string) (uint64, error) { return 950 + gone(), nil },
		OnDisk: func(low bool, _ uint64) { lows = append(lows, low) },
		Logf:   func(string, ...any) {}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	rec.CheckSpace()
	for p, want := range map[string]bool{a: false, b: false, c: true, d: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
	if rec.Status().DiskLow || len(lows) != 0 {
		t.Errorf("recording stopped (%v) although deleting old recordings made room", lows)
	}
	if room, ok := rec.Room(); !ok || room != 0 {
		t.Errorf("room = %d %v, want 0 GB on a tiny drive", room, ok)
	}
}

func TestRecordingProblemClearsWhenRecordingIsSwitchedOff(t *testing.T) {
	g := newRig(t, nil)
	g.fail.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "the problem to be reported", func() bool { return g.rec.Status().Cameras[0].RecordingProblem })
	if st := g.rec.Status(); st.Cameras[0].ProblemDetail == "" || st.Cameras[1].RecordingProblem {
		t.Errorf("per camera = %+v, want cam1 with a reason and cam2 fine", st.Cameras)
	}
	g.change(func(s *settings.Settings) { s.Cameras["cam1"] = settings.Camera{Recording: false} })
	waitFor(t, "the problem to clear", func() bool { return !g.rec.Status().Cameras[0].RecordingProblem && len(g.rec.Warnings()) == 0 })
	g.change(func(s *settings.Settings) { s.Cameras["cam1"] = settings.Camera{Recording: true} })
	time.Sleep(30 * time.Millisecond)
	if w := g.rec.Warnings(); len(w) != 0 {
		t.Errorf("switching recording back on brought the old problem back at once: %v", w)
	}
}

func TestDiskLowStopsAndResumes(t *testing.T) {
	g := newRig(t, func(o *recorder.Options) { o.MinFree = 1000 })
	g.free.Store(500)
	g.rec.CheckSpace()
	if ok, why := g.rec.Wanted("cam1"); ok || !strings.Contains(why, "nearly full") {
		t.Errorf("with little space: %v %q", ok, why)
	}
	g.free.Store(1050)
	g.rec.CheckSpace()
	if ok, _ := g.rec.Wanted("cam1"); ok {
		t.Error("recording resumed before there was a margin of free space")
	}
	g.free.Store(2000)
	g.rec.CheckSpace()
	if ok, _ := g.rec.Wanted("cam1"); !ok {
		t.Error("recording did not resume with enough space")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.disk) != 2 || !g.disk[0] || g.disk[1] {
		t.Errorf("disk notices = %v, want low then ok", g.disk)
	}
}

func TestMotionModeSaysWhyNothingIsRecorded(t *testing.T) {
	g := newRig(t, nil)
	g.change(func(s *settings.Settings) { s.Recording.Mode = settings.RecordOnMotion })
	st := g.rec.Status()
	if !st.Enabled || st.Mode != "motion" || st.Detail != "" {
		t.Errorf("status in motion mode = %+v", st)
	}
	g.change(func(s *settings.Settings) { s.Recording.Mode = settings.RecordOff })
	if st := g.rec.Status(); st.Enabled {
		t.Errorf("never switched on and nothing stored, but enabled: %+v", st)
	}
}

func TestTheRepeatedHourWhenClocksGoBack(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database on this machine")
	}
	root := filepath.Join(t.TempDir(), "recordings")
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	if first.In(ny).Format("15:04") != second.In(ny).Format("15:04") {
		t.Fatal("test setup: the two times should share a local wall-clock time")
	}
	for _, at := range []time.Time{first, second} {
		p := filepath.Join(root, "cam1", "2026-11-01", at.Format("20060102T150405Z")+"-60.mp4")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(at.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: ny, Stream: "sd",
		Settings: func() settings.Settings { return settings.Defaults([]string{"cam1", "cam2"}, "log") },
		AtHome:   func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	segs := rec.Segments("cam1", "2026-11-01")
	if len(segs) != 2 || segs[0].ID == segs[1].ID || !segs[0].Start.Equal(first) || !segs[1].Start.Equal(second) {
		t.Fatalf("segments = %+v, want two distinct ones an hour apart", segs)
	}
	for _, s := range segs {
		f, _, err := rec.Open(s.ID)
		if err != nil {
			t.Fatalf("open %s: %v", s.ID, err)
		}
		data, _ := io.ReadAll(f)
		f.Close()
		if string(data) != s.Start.String() {
			t.Errorf("%s opened the wrong file: %q", s.ID, data)
		}
	}
}

func TestNewSegmentsAreNamedInUTCAndSoundIsAskedFor(t *testing.T) {
	g := newRig(t, func(o *recorder.Options) { o.Audio = true })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	waitFor(t, "a segment", func() bool { d := g.rec.Days("cam1"); return len(d) > 0 && len(g.rec.Segments("cam1", d[0])) > 0 })
	cancel()
	<-done
	if src, _ := g.lastSrc.Load().(string); !strings.Contains(src, "mp4=flac") {
		t.Errorf("with sound on the engine was asked for %q, want mp4=flac", src)
	}
	final, _ := files(t, g.root)
	if len(final) == 0 || !regexpUTC.MatchString(filepath.Base(final[0])) {
		t.Errorf("segment file %v is not named by its first frame in UTC to the millisecond and its length in ms", final)
	}
	seg := g.rec.Segments("cam1", g.rec.Days("cam1")[0])[0]
	if !strings.HasSuffix(seg.ID, "Z") || !strings.HasPrefix(seg.ID, "cam1-") {
		t.Errorf("id = %s", seg.ID)
	}
}

var regexpUTC = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[0-9]+ms\.mp4$`)

func quietRecorder(t *testing.T, root string, now time.Time, capBytes int64) *recorder.Recorder {
	t.Helper()
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", CapBytes: capBytes,
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close() })
	return rec
}

func segmentFile(t *testing.T, root, cam, day, name string, size int) string {
	t.Helper()
	p := filepath.Join(root, cam, day, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// seg writes a segment file the way the recorder names them today (UTC start and length); only this helper knows
// the naming, so a change of format is a change here alone.
func seg(t *testing.T, root, cam string, start time.Time, seconds, size int) string {
	t.Helper()
	start = start.UTC()
	return segmentFile(t, root, cam, start.Format(time.DateOnly), fmt.Sprintf("%s-%d.mp4", start.Format("20060102T150405Z"), seconds), size)
}

func segID(cam string, start time.Time) string {
	return cam + "-" + start.UTC().Format("20060102T150405Z")
}

func TestAPartFileNeverAppearsUnderAFinalName(t *testing.T) {
	g := newRig(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	seenFinal := 0
	for time.Now().Before(deadline) {
		_ = filepath.WalkDir(g.root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".mp4") {
				seenFinal++
				if info, err := os.Stat(p); err == nil && info.Size() != int64(len(g.video)) {
					t.Errorf("%s is under its final name with %d of %d bytes", name, info.Size(), len(g.video))
				}
			} else if !strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".mp4.part") {
				t.Errorf("an unexpected file appeared while recording: %s", name)
			}
			return nil
		})
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if seenFinal == 0 {
		t.Fatal("no segment was finished, so the test proved nothing")
	}
	finals, parts := files(t, g.root)
	if len(parts) != 0 {
		t.Errorf("part files left after stopping: %v", parts)
	}
	for _, p := range finals {
		info, _ := os.Stat(p)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o, want 600", filepath.Base(p), info.Mode().Perm())
		}
	}
	if info, _ := os.Stat(g.root); info.Mode().Perm() != 0o700 {
		t.Errorf("recordings folder mode %o, want 700", info.Mode().Perm())
	}
}

func TestDiskSpaceEdges(t *testing.T) {
	var logs []string
	var mu sync.Mutex
	g := newRig(t, func(o *recorder.Options) {
		o.MinFree = 1000
		o.Logf = func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }
	})
	g.free.Store(1000)
	g.rec.CheckSpace()
	if ok, _ := g.rec.Wanted("cam1"); !ok {
		t.Error("exactly the minimum free stopped recording")
	}
	g.free.Store(999)
	g.rec.CheckSpace()
	if g.rec.Status().DiskLow != true {
		t.Error("one byte under the minimum did not stop recording")
	}
	g.rec.CheckSpace()
	g.free.Store(1099)
	g.rec.CheckSpace()
	if !g.rec.Status().DiskLow {
		t.Error("resumed below the margin")
	}
	g.free.Store(1100)
	g.rec.CheckSpace()
	if g.rec.Status().DiskLow {
		t.Error("did not resume at the minimum plus a tenth")
	}
	mu.Lock()
	joined := strings.Join(logs, "\n")
	mu.Unlock()
	if strings.Count(joined, "recording stopped") != 1 || strings.Count(joined, "recording resumed") != 1 {
		t.Errorf("logs = %q, want one stop and one resume line", joined)
	}
	if strings.Contains(joined, g.root) {
		t.Error("a log line shows the recordings folder path")
	}

	broken := newRig(t, func(o *recorder.Options) {
		o.MinFree = 1000
		o.Free = func(string) (uint64, error) { return 0, errors.New("cannot tell") }
	})
	broken.rec.CheckSpace()
	if broken.rec.Status().DiskLow {
		t.Error("an unreadable free-space figure stopped recording")
	}
}

func TestNewRefusesBadOptions(t *testing.T) {
	base := func() recorder.Options {
		return recorder.Options{Root: filepath.Join(t.TempDir(), "r"), Cameras: cams, Location: time.UTC, Stream: "sd",
			Settings: func() settings.Settings { return settings.Defaults([]string{"cam1"}, "log") }, AtHome: func() bool { return true },
			Live: func(string) bool { return true }, Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("x") },
			Logf: func(string, ...any) {}}
	}
	for name, mutate := range map[string]func(*recorder.Options){
		"no folder":   func(o *recorder.Options) { o.Root = "" },
		"no zone":     func(o *recorder.Options) { o.Location = nil },
		"bad stream":  func(o *recorder.Options) { o.Stream = "4k" },
		"no fetch":    func(o *recorder.Options) { o.Fetch = nil },
		"no settings": func(o *recorder.Options) { o.Settings = nil },
	} {
		o := base()
		mutate(&o)
		if r, err := recorder.New(o); err == nil {
			r.Close()
			t.Errorf("%s was accepted", name)
		}
	}
	o := base()
	if err := os.MkdirAll(o.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := recorder.New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if info, _ := os.Stat(o.Root); info.Mode().Perm() != 0o700 {
		t.Errorf("an existing open folder was left at %o", info.Mode().Perm())
	}
}

// segmentName turns a short HHMMSS.mp4 test name into the recorder's real form, <start in UTC>-<seconds>.mp4, when
// day and time are real; anything else is left as it is, so junk names stay junk.
func segmentName(day, name string) string {
	m := regexp.MustCompile(`^([0-9]{6})\.mp4$`).FindStringSubmatch(name)
	if m == nil {
		return name
	}
	at, err := time.Parse("2006-01-02 150405", day+" "+m[1])
	if err != nil {
		return name
	}
	return at.Format("20060102T150405Z") + "-60.mp4"
}

// stallFetch sends a few bytes and then nothing more until the request is ended.
func stallFetch(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("start of a segment"))
		<-ctx.Done()
		pw.CloseWithError(ctx.Err())
	}()
	return pr, nil
}

func TestStalledEngineAndOversizedSegmentsFailAndAreSeen(t *testing.T) {
	for name, mutate := range map[string]func(o *recorder.Options){
		"stalled":   func(o *recorder.Options) { o.Fetch = stallFetch; o.Grace = 200 * time.Millisecond },
		"oversized": func(o *recorder.Options) { o.MaxBytes = 100 },
	} {
		var problems []string
		var mu sync.Mutex
		g := newRig(t, func(o *recorder.Options) {
			mutate(o)
			o.OnProblem = func(id, reason string) { mu.Lock(); problems = append(problems, id+":"+reason); mu.Unlock() }
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); g.rec.Run(ctx) }()
		waitFor(t, name+": a problem report", func() bool { mu.Lock(); defer mu.Unlock(); return len(problems) > 0 })
		if g.rec.Recording("cam1") {
			t.Errorf("%s: a camera whose segments keep failing is reported as recording", name)
		}
		st := g.rec.Status()
		if !strings.Contains(st.Detail, "keeps failing") || len(g.rec.Warnings()) == 0 {
			t.Errorf("%s: status detail %q, warnings %v", name, st.Detail, g.rec.Warnings())
		}
		cancel()
		<-done
		final, parts := files(t, g.root)
		if len(final)+len(parts) != 0 {
			t.Errorf("%s: left %v %v", name, final, parts)
		}
		mu.Lock()
		if len(problems) != 1 || !strings.HasPrefix(problems[0], "cam1:") || strings.TrimPrefix(problems[0], "cam1:") == "" {
			t.Errorf("%s: problems = %v, want one report with a reason", name, problems)
		}
		mu.Unlock()
	}
}

func TestStopIsImmediateAfterASettingsChange(t *testing.T) {
	g := newRig(t, nil)
	g.hold = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.rec.Run(ctx) }()
	waitFor(t, "recording to start", func() bool { return g.rec.Recording("cam1") })
	g.change(func(s *settings.Settings) { s.Recording.Mode = settings.RecordOff })
	g.rec.Reconsider()
	if g.rec.Recording("cam1") {
		t.Error("recording still reported right after the change")
	}
	waitFor(t, "the part to go", func() bool { _, parts := files(t, g.root); return len(parts) == 0 })
	time.Sleep(300 * time.Millisecond)
	if final, parts := files(t, g.root); len(final)+len(parts) != 0 {
		t.Errorf("after stopping: %v %v", final, parts)
	}
	cancel()
	<-done
}

func TestNoFolderUntilRecordingAndNamesAreBelievedNotFileTimes(t *testing.T) {
	g := newRig(t, nil)
	if _, err := os.Stat(g.root); !os.IsNotExist(err) {
		t.Errorf("the recordings folder exists before anything was recorded: %v", err)
	}
	if d := g.rec.Days("cam1"); len(d) != 0 || g.rec.Status().HasRecordings {
		t.Error("without a folder there should be nothing")
	}
	if _, _, err := g.rec.Open("cam1-20261130T100000Z"); !errors.Is(err, recorder.ErrNotFound) {
		t.Errorf("Open without a folder: %v", err)
	}

	root := filepath.Join(t.TempDir(), "recordings")
	planted := filepath.Join(root, "cam1", "2026-11-28", "20261128T100000Z-60.mp4")
	for _, p := range []string{planted,
		filepath.Join(root, "cam1", "2026-11-28", "20261128T110000Z-0.mp4"),
		filepath.Join(root, "cam1", "2026-11-28", "20261128T120000Z-121.mp4"),
		filepath.Join(root, "cam1", "2026-11-28", "20261128T130000Z.mp4")} {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte("x"), 0o600)
	}
	var logged []string
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return settings.Defaults([]string{"cam1", "cam2"}, "log") },
		AtHome:   func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	segs := rec.Segments("cam1", "2026-11-28")
	if len(segs) != 1 || !segs[0].End.Equal(time.Date(2026, 11, 28, 10, 1, 0, 0, time.UTC)) {
		t.Errorf("segments = %+v, want one ending a minute after its start, whatever the file's time", segs)
	}
	if n := strings.Count(strings.Join(logged, "\n"), "not a recording file this app wrote"); n != 3 {
		t.Errorf("unbelievable names were reported %d times, want 3: %v", n, logged)
	}
	if _, err := rec.Clip("cam1", time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC), time.Date(2026, 11, 28, 15, 5, 0, 0, time.UTC)); !errors.Is(err, recorder.ErrNotFound) {
		t.Errorf("a clip for a time with nothing recorded: %v", err)
	}
}

func TestTimeZoneChangeBetweenRuns(t *testing.T) {
	london, err1 := time.LoadLocation("Europe/London")
	la, err2 := time.LoadLocation("America/Los_Angeles")
	if err1 != nil || err2 != nil {
		t.Skip("no time zone database on this machine")
	}
	root := filepath.Join(t.TempDir(), "recordings")
	start := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	p := filepath.Join(root, "cam1", start.In(london).Format(time.DateOnly), start.Format("20060102T150405Z")+"-60.mp4")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte("x"), 0o600)
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: la, Stream: "sd",
		Settings: func() settings.Settings { return settings.Defaults([]string{"cam1", "cam2"}, "log") },
		AtHome:   func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	if d := rec.Days("cam1"); len(d) != 1 || d[0] != "2026-11-29" {
		t.Errorf("days in the new zone = %v, want 2026-11-29 (01:00 UTC is the evening before in Los Angeles)", d)
	}
	segs := rec.Segments("cam1", "2026-11-29")
	if len(segs) != 1 || !segs[0].Start.Equal(start) {
		t.Fatalf("segments = %+v", segs)
	}
	if f, _, err := rec.Open(segs[0].ID); err != nil {
		t.Errorf("the segment written under the old zone's folder cannot be opened: %v", err)
	} else {
		f.Close()
	}
}

func TestCapTooSmallIsSaidAndTodaysFolderStays(t *testing.T) {
	now := time.Now().UTC()
	day := now.Format(time.DateOnly)
	root := filepath.Join(t.TempDir(), "recordings")
	older := filepath.Join(root, "cam1", day, now.Add(-2*time.Minute).Format("20060102T150405Z")+"-60.mp4")
	newest := filepath.Join(root, "cam2", day, now.Add(-time.Minute).Format("20060102T150405Z")+"-60.mp4")
	for _, p := range []string{older, newest} {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, bytes.Repeat([]byte("x"), 1000), 0o600)
	}
	extra := filepath.Join(root, "cam1", day, now.Add(-3*time.Minute).Format("20060102T150405Z")+"-60.mp4")
	_ = os.WriteFile(extra, bytes.Repeat([]byte("x"), 1000), 0o600)
	var logged []string
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", CapBytes: 10,
		Settings: func() settings.Settings { return settings.Defaults([]string{"cam1", "cam2"}, "log") },
		AtHome:   func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	rec.Prune()
	rec.Prune()
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Error("the older cam1 segment over the cap was kept")
	}
	for _, p := range []string{older, newest} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("a camera's newest segment was deleted: %s", filepath.Base(p))
		}
	}
	if n := strings.Count(strings.Join(logged, "\n"), "too small for one recording file per camera"); n != 1 {
		t.Errorf("the too-small cap was logged %d times, want once", n)
	}
	if w := rec.Warnings(); len(w) != 1 || !strings.Contains(w[0], "too small for one recording file per camera") {
		t.Errorf("warnings = %v", w)
	}
	_ = os.Remove(older)
	rec2, _ := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", CapBytes: 1,
		Settings: func() settings.Settings { return settings.Defaults([]string{"cam1", "cam2"}, "log") },
		AtHome:   func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}})
	defer rec2.Close()
	rec2.Prune()
	if _, err := os.Stat(filepath.Join(root, "cam1", day)); err != nil {
		t.Error("today's day folder was removed")
	}
}
