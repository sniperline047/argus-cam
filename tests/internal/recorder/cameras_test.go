package recorder_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/config"
	"argus/internal/recorder"
	"argus/internal/settings"
)

// recordingAll is settings that record every camera named, all the time.
func recordingAll(ids ...string) *switchable {
	sw := &switchable{set: settings.Defaults(ids, "log")}
	sw.set.Recording.Mode = settings.RecordAlways
	return sw
}

func open(e *liveEngine, src string) int {
	n, _, _, _ := e.counts(src)
	return n
}

func asked(e *liveEngine, src string) int {
	_, _, _, n := e.counts(src)
	return n
}

func TestSetCamerasStartsAndStopsRecordingWhileRunning(t *testing.T) {
	e := newLiveEngine()
	sw := recordingAll("cam1", "cam2", "cam3")
	rec, root, stop := liveRecorder(t, e, sw, 30*time.Second)
	defer stop()
	waitFor(t, "both listed cameras to be recorded", func() bool { return rec.Recording("cam1") && rec.Recording("cam2") })
	if n := asked(e, "cam3_sd"); n != 0 {
		t.Fatalf("a camera that is not in the list was asked for video %d times", n)
	}

	rec.SetCameras([]config.Camera{{ID: "cam1", Name: "Patio"}, {ID: "cam3", Name: "Shed"}})
	if open(e, "cam2_sd") != 0 || rec.Recording("cam2") {
		t.Errorf("after SetCameras returned, the removed camera still has %d readers (recording %v)", open(e, "cam2_sd"), rec.Recording("cam2"))
	}
	if _, parts := files(t, filepath.Join(root, "cam2")); len(parts) != 0 {
		t.Errorf("after SetCameras returned, the removed camera still has a file being written: %v", parts)
	}
	waitFor(t, "the new camera to be recorded", func() bool { return rec.Recording("cam3") })
	if !rec.Recording("cam1") {
		t.Error("a camera that stayed in the list stopped being recorded")
	}
	requests := asked(e, "cam2_sd")
	time.Sleep(200 * time.Millisecond)
	if asked(e, "cam2_sd") != requests || open(e, "cam2_sd") != 0 {
		t.Error("the removed camera was asked for video again")
	}
	st := rec.Status()
	if len(st.Cameras) != 2 || st.Cameras[0].ID != "cam1" || st.Cameras[1].ID != "cam3" {
		t.Errorf("the status lists %+v", st.Cameras)
	}
	if share := rec.ShareBytes(); share != st.CapBytes/2 {
		t.Errorf("each camera's share is %d of %d, want a half", share, st.CapBytes)
	}

	rec.SetCameras(nil)
	if open(e, "cam1_sd") != 0 || open(e, "cam3_sd") != 0 {
		t.Error("with no cameras left something is still being recorded")
	}
	if rec.ShareBytes() != 0 || len(rec.Status().Cameras) != 0 {
		t.Errorf("with no cameras: share %d, status %+v", rec.ShareBytes(), rec.Status().Cameras)
	}
	rec.Prune()
	rec.SetCameras([]config.Camera{{ID: "cam2", Name: "Cabin"}})
	waitFor(t, "a camera added to an empty list to be recorded", func() bool { return rec.Recording("cam2") })
}

func TestSetCamerasBeforeAndAfterRun(t *testing.T) {
	e := newLiveEngine()
	sw := recordingAll("cam1", "cam2", "cam3")
	root := filepath.Join(t.TempDir(), "recordings")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: time.UTC, Stream: "sd", Segment: 30 * time.Second,
		Settings: sw.get, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: e.fetch, Logf: func(string, ...any) {}, Now: e.now, Poll: 20 * time.Millisecond, Retry: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	rec.SetCameras([]config.Camera{{ID: "cam3", Name: "Shed"}})
	time.Sleep(100 * time.Millisecond)
	if asked(e, "cam3_sd") != 0 {
		t.Fatal("recording started before Run")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(ctx) }()
	waitFor(t, "the camera listed before Run to be recorded", func() bool { return rec.Recording("cam3") })
	if asked(e, "cam1_sd") != 0 || asked(e, "cam2_sd") != 0 {
		t.Error("cameras taken off the list before Run were recorded")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not end")
	}
	before := asked(e, "cam1_sd")
	rec.SetCameras(cams)
	time.Sleep(100 * time.Millisecond)
	if asked(e, "cam1_sd") != before || open(e, "cam3_sd") != 0 {
		t.Error("recording went on, or started again, after Run ended")
	}
}

func TestHoldFinishesRecordingsAndKeepsNewOnesFromStarting(t *testing.T) {
	e := newLiveEngine()
	sw := recordingAll("cam1", "cam2")
	rec, root, stop := liveRecorder(t, e, sw, 30*time.Second)
	defer stop()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") && rec.Recording("cam2") })
	time.Sleep(500 * time.Millisecond)

	release := rec.Hold()
	if open(e, "cam1_sd") != 0 || open(e, "cam2_sd") != 0 {
		t.Fatalf("after Hold returned, cameras still have readers: %d and %d", open(e, "cam1_sd"), open(e, "cam2_sd"))
	}
	final, parts := files(t, root)
	if len(parts) != 0 {
		t.Errorf("after Hold returned, files are still being written: %v", parts)
	}
	if len(final) != 2 {
		t.Errorf("Hold kept %d finished files, want what each camera had recorded so far: %v", len(final), final)
	}
	if rec.Recording("cam1") || rec.Recording("cam2") {
		t.Error("cameras are reported as recording during a hold")
	}
	if ok, why := rec.Wanted("cam1"); ok || why != "the camera list is being changed" {
		t.Errorf("during a hold: wanted %v, %q", ok, why)
	}
	if rec.MotionWanted("cam1") {
		t.Error("movement is watched for during a hold")
	}
	requests := asked(e, "cam1_sd")
	second := rec.Hold()
	time.Sleep(200 * time.Millisecond)
	if asked(e, "cam1_sd") != requests {
		t.Error("a camera was asked for video during a hold")
	}
	release()
	release()
	time.Sleep(100 * time.Millisecond)
	if asked(e, "cam1_sd") != requests {
		t.Error("recording started again while a second hold was still on")
	}
	began := time.Now()
	second()
	waitFor(t, "recording to start again", func() bool { return rec.Recording("cam1") && rec.Recording("cam2") })
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("recording took %s to start again after the hold", took)
	}
	if got := rec.Warnings(); len(got) != 0 {
		t.Errorf("a hold was counted as a recording problem: %v", got)
	}
}

func TestHoldWithNothingRunning(t *testing.T) {
	rec := quietRecorder(t, filepath.Join(t.TempDir(), "recordings"), time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), 0)
	began := time.Now()
	release := rec.Hold()
	if took := time.Since(began); took > time.Second {
		t.Errorf("a hold with nothing running took %s", took)
	}
	release()
	if ok, why := rec.Wanted("cam1"); ok || why != "recording is off" {
		t.Errorf("after the hold: wanted %v, %q", ok, why)
	}
}

func TestDeleteCameraRemovesOnlyThatCamerasFolder(t *testing.T) {
	state := t.TempDir()
	root := filepath.Join(state, "recordings")
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	seg(t, root, "cam1", now.Add(-time.Hour), 60, 700)
	seg(t, root, "cam2", now.Add(-2*time.Hour), 60, 1000)
	seg(t, root, "cam2", now.Add(-26*time.Hour), 60, 2000)
	segmentFile(t, root, "cam2", "2026-12-01", ".20261201T095900.000Z.mp4.part", 300)
	segmentFile(t, root, "cam2", "2026-12-01", "notes.txt", 40)
	segmentFile(t, root, "cam22", "2026-12-01", "20261201T080000Z-60.mp4", 500)
	outside := filepath.Join(state, "outside")
	precious := segmentFile(t, outside, "deep", "er", "precious.mp4", 900)
	if err := os.Symlink(outside, filepath.Join(root, "cam2", "way-out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(precious, filepath.Join(root, "cam2", "2026-12-01", "linked.mp4")); err != nil {
		t.Fatal(err)
	}
	rec := quietRecorder(t, root, now, 0)
	if got := rec.UsedBytes("cam2"); got != 3000 {
		t.Fatalf("cam2 uses %d bytes by the recorder's list, want 3000", got)
	}
	if got := rec.UsedBytes("cam1"); got != 700 {
		t.Fatalf("cam1 uses %d bytes, want 700", got)
	}
	if got := rec.UsedBytes("cam9"); got != 0 {
		t.Errorf("an unknown camera uses %d bytes", got)
	}

	if _, err := rec.DeleteCamera("cam2"); !errors.Is(err, recorder.ErrInUse) {
		t.Fatalf("deleting the recordings of a camera still in the list: %v", err)
	}
	if final, _ := files(t, filepath.Join(root, "cam2")); len(final) < 3 {
		t.Fatalf("a refused delete removed files: %v", final)
	}
	for _, id := range []string{"", ".", "..", "../outside", "cam1/..", "cam2/2026-12-01", "/", `cam2\..`, "../recordings/cam1", "cam1/../cam1"} {
		if n, err := rec.DeleteCamera(id); err == nil || n != 0 {
			t.Errorf("deleting the recordings of %q: %d bytes, %v; want a refusal", id, n, err)
		}
	}

	rec.SetCameras([]config.Camera{{ID: "cam1", Name: "Patio"}})
	n, err := rec.DeleteCamera("cam2")
	if err != nil || n != 3040 {
		t.Fatalf("deleted %d bytes, %v; want 3040: the camera's own files (its half-written one went at start-up), not what its links point at", n, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "cam2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the camera's folder is still there: %v", err)
	}
	for _, kept := range []string{
		precious,
		filepath.Join(root, "cam22", "2026-12-01", "20261201T080000Z-60.mp4"),
	} {
		if info, err := os.Stat(kept); err != nil || info.Size() == 0 {
			t.Errorf("%s was touched: %v", kept, err)
		}
	}
	if final, _ := files(t, filepath.Join(root, "cam1")); len(final) != 1 {
		t.Errorf("another camera's recordings changed: %v", final)
	}
	if got := rec.UsedBytes("cam2"); got != 0 {
		t.Errorf("the recorder still counts %d bytes for the deleted camera", got)
	}
	if days := rec.Days("cam2"); len(days) != 0 {
		t.Errorf("the recorder still lists days for the deleted camera: %v", days)
	}
	if got := rec.UsedBytes("cam1"); got != 700 {
		t.Errorf("another camera now uses %d bytes by the list, want 700", got)
	}
	if n, err := rec.DeleteCamera("cam2"); err != nil || n != 0 {
		t.Errorf("deleting what is already gone: %d, %v; want nothing to do", n, err)
	}
	if n, err := rec.DeleteCamera("cam7"); err != nil || n != 0 {
		t.Errorf("deleting the recordings of a camera that never recorded: %d, %v", n, err)
	}

	if err := os.Symlink(outside, filepath.Join(root, "cam5")); err != nil {
		t.Fatal(err)
	}
	if n, err := rec.DeleteCamera("cam5"); err != nil || n != 0 {
		t.Errorf("a link standing where a camera's folder would be: %d, %v", n, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "cam5")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the link is still there")
	}
	if data, err := os.ReadFile(precious); err != nil || len(data) != 900 {
		t.Errorf("what the link pointed at was touched: %v", err)
	}
}

func TestDeleteCameraBeforeAnythingWasRecorded(t *testing.T) {
	root := filepath.Join(t.TempDir(), "recordings")
	rec := quietRecorder(t, root, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), 0)
	rec.SetCameras(nil)
	if n, err := rec.DeleteCamera("cam1"); err != nil || n != 0 {
		t.Errorf("deleted %d bytes, %v", n, err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("deleting made the recordings folder: %v", err)
	}
}

func TestARemovedCamerasRecordingStopsBeforeItsFolderGoes(t *testing.T) {
	e := newLiveEngine()
	sw := recordingAll("cam1", "cam2")
	rec, root, stop := liveRecorder(t, e, sw, 30*time.Second)
	defer stop()
	waitFor(t, "recording", func() bool { return rec.Recording("cam1") && rec.Recording("cam2") })
	time.Sleep(300 * time.Millisecond)

	release := rec.Hold()
	rec.SetCameras([]config.Camera{{ID: "cam1", Name: "Patio"}})
	n, err := rec.DeleteCamera("cam2")
	release()
	if err != nil || n == 0 {
		t.Fatalf("deleted %d bytes, %v; want the part recorded so far counted", n, err)
	}
	waitFor(t, "the other camera to be recorded again", func() bool { return rec.Recording("cam1") })
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Lstat(filepath.Join(root, "cam2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the removed camera's folder came back: %v", err)
	}
	final, _ := files(t, root)
	for _, f := range final {
		if strings.Contains(f, "cam2") {
			t.Errorf("a file of the removed camera is on the drive: %s", f)
		}
	}
}
