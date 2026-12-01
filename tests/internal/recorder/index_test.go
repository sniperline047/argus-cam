package recorder_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/recorder"
	"argus/internal/settings"
)

func TestOpenStaysInsideTheRecordingsFolder(t *testing.T) {
	g := newRig(t, nil)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("keep out"), 0o600); err != nil {
		t.Fatal(err)
	}
	dayDir := filepath.Join(g.root, "cam1", "2026-11-30")
	if err := os.MkdirAll(dayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dayDir, "120000.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(g.root, "cam2")); err != nil {
		t.Fatal(err)
	}
	again, err := recorder.New(recorder.Options{Root: g.root, Cameras: cams, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return g.set }, AtHome: g.home.Load, Live: func(string) bool { return true },
		Fetch: g.fetch, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if len(again.Days("cam1")) != 0 {
		t.Error("a symbolic link in the recordings folder was taken as a segment")
	}
	for _, id := range []string{"cam1-20261130T120000Z", "../secret", "cam1-20261130T120000Z/../../x", "", "cam9-20261130T120000Z", "CAM1-20261130-120000"} {
		if f, _, err := again.Open(id); err == nil {
			f.Close()
			t.Errorf("Open(%q) succeeded", id)
		}
	}
}

func TestClipLimits(t *testing.T) {
	g := newRig(t, nil)
	from := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	if _, err := g.rec.Clip("cam1", from, from); err == nil {
		t.Error("an empty span was accepted")
	}
	if _, err := g.rec.Clip("cam1", from, from.Add(11*time.Minute)); err == nil || !strings.Contains(err.Error(), "10 minutes") {
		t.Errorf("an 11-minute span: %v", err)
	}
	if _, err := g.rec.Clip("cam1", from, from.Add(time.Minute)); !errors.Is(err, recorder.ErrNotFound) {
		t.Errorf("nothing recorded: %v, want ErrNotFound", err)
	}
}

func TestIndexIgnoresJunkAndLinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "recordings")
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	good := seg(t, root, "cam1", start, 60, 10)
	for _, junk := range []string{"100000.mp4", "20261130T100000Z-0.mp4", "20261130T100000Z-121.mp4", "20261130T100000Z.mp4",
		"20261130T250000Z-60.mp4", "20261130T100000z-60.mp4", "20261130T100000Z-60.MP4", "20261130T100000Z-60.mp4.bak",
		"20261130T100000Z--60.mp4", "abcdef.mp4", ".20261130T100100Z-60.mp4", "notes.txt", "20261130T100000Z-60.mp4~"} {
		segmentFile(t, root, "cam1", "2026-11-30", junk, 10)
	}
	segmentFile(t, root, "cam1", "30-11-2026", "20261130T110000Z-60.mp4", 10)
	segmentFile(t, root, "cam9", "2026-11-30", "20261130T110000Z-60.mp4", 10)
	segmentFile(t, root, "cam1", "2026-11-30/sub", "20261130T110000Z-60.mp4", 10)
	if err := os.MkdirAll(filepath.Join(root, "cam1", "2026-11-30", "20261130T113000Z-60.mp4"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	segmentFile(t, outside, "x", "2026-11-29", "20261129T100000Z-60.mp4", 10)
	if err := os.Symlink(filepath.Join(outside, "x", "2026-11-29"), filepath.Join(root, "cam1", "2026-11-29")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good, filepath.Join(root, "cam1", "2026-11-30", "20261130T120000Z-60.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "nothing"), filepath.Join(root, "cam1", "2026-11-30", "20261130T130000Z-60.mp4")); err != nil {
		t.Fatal(err)
	}

	rec := quietRecorder(t, root, start.Add(time.Hour), 0)
	if days := rec.Days("cam1"); strings.Join(days, ",") != "2026-11-30" {
		t.Errorf("days = %v, want only the real one", days)
	}
	segs := rec.Segments("cam1", "2026-11-30")
	if len(segs) != 1 || segs[0].ID != segID("cam1", start) {
		t.Errorf("segments = %+v, want only the one real segment", segs)
	}
	if len(rec.Days("cam9")) != 0 {
		t.Error("a folder for a camera not in the settings was indexed")
	}
	if st := rec.Status(); st.UsedBytes != 10 {
		t.Errorf("used bytes = %d, want only the real segment's 10", st.UsedBytes)
	}
	if _, err := os.Stat(filepath.Join(root, "cam1", "2026-11-30", ".20261130T100100Z-60.mp4")); err != nil {
		t.Error("a hidden file that is not a part file was removed")
	}
	if _, err := os.Stat(filepath.Join(outside, "x", "2026-11-29", "20261129T100000Z-60.mp4")); err != nil {
		t.Error("a file behind a link was touched")
	}
}

func TestIDsRoundTripAndHostileIDsAreRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "recordings")
	first := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC)
	seg(t, root, "cam1", first, 60, 10)
	seg(t, root, "cam2", last, 60, 10)
	rec := quietRecorder(t, root, last.Add(time.Hour), 0)
	for cam, start := range map[string]time.Time{"cam1": first, "cam2": last} {
		list := rec.Segments(cam, "2026-11-30")
		if len(list) != 1 {
			t.Fatalf("%s segments = %+v", cam, list)
		}
		s := list[0]
		if s.ID != segID(cam, start) || !s.Start.Equal(start) || !s.End.Equal(start.Add(time.Minute)) {
			t.Errorf("%s segment = %+v, want id %s from %v for one minute", cam, s, segID(cam, start), start)
		}
		if strings.ContainsAny(s.ID, "/\\. ") {
			t.Errorf("id %q is not a plain id", s.ID)
		}
		if got, err := rec.Lookup(s.ID); err != nil || got.ID != s.ID {
			t.Errorf("Lookup(%q) = %+v, %v", s.ID, got, err)
		}
	}
	good := segID("cam1", first)
	for _, id := range []string{good + " ", " " + good, good + "\n", good + ".mp4", good + "-60", strings.ToUpper(good), strings.Replace(good, "Z", "", 1),
		strings.Replace(good, "cam1", "cam2", 1), segID("cam1", last), "cam1-20261130-100000", "../" + good, "cam1/" + good[5:], "", "-", "cam1--" + good[5:],
		strings.Replace(good, "T", "t", 1), segID("cam9", first)} {
		if _, err := rec.Lookup(id); !errors.Is(err, recorder.ErrNotFound) {
			t.Errorf("Lookup(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

func TestRepeatedLocalHourGivesDistinctSegments(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database")
	}
	root := filepath.Join(t.TempDir(), "recordings")
	firstPass := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	secondPass := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)
	if firstPass.In(ny).Format("15:04") != secondPass.In(ny).Format("15:04") {
		t.Fatal("the two moments are not the same local time")
	}
	seg(t, root, "cam1", firstPass, 60, 10)
	seg(t, root, "cam1", secondPass, 60, 10)
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	rec, err := recorder.New(recorder.Options{Root: root, Cameras: cams, Location: ny, Stream: "sd",
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) { return nil, errors.New("unused") },
		Logf:  func(string, ...any) {}, Now: func() time.Time { return secondPass.Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	var all []recorder.Segment
	for _, day := range rec.Days("cam1") {
		all = append(all, rec.Segments("cam1", day)...)
	}
	if len(all) != 2 || all[0].ID == all[1].ID || all[1].Start.Sub(all[0].Start) != time.Hour {
		t.Errorf("segments in the repeated hour = %+v, want two distinct ones an hour apart", all)
	}
	for _, s := range all {
		if got, err := rec.Lookup(s.ID); err != nil || !got.Start.Equal(s.Start) {
			t.Errorf("Lookup(%s) = %+v, %v", s.ID, got, err)
		}
	}
}

func TestRetentionStaysInsideTheFolder(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	outside := t.TempDir()
	victim := seg(t, outside, "x", now.Add(-60*24*time.Hour), 60, 500)
	if err := os.MkdirAll(filepath.Join(root, "cam1"), 0o700); err != nil {
		t.Fatal(err)
	}
	day := now.Add(-60 * 24 * time.Hour).Format(time.DateOnly)
	if err := os.Symlink(filepath.Join(outside, "x", day), filepath.Join(root, "cam1", day)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "x"), filepath.Join(root, "cam2")); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(filepath.Dir(root), "devices.json")
	if err := os.WriteFile(sibling, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(sibling, now.Add(-90*24*time.Hour), now.Add(-90*24*time.Hour))
	seg(t, root, "cam1", now.Add(-29*24*time.Hour), 60, 100)
	seg(t, root, "cam1", now.Add(-28*24*time.Hour), 60, 100)
	rec := quietRecorder(t, root, now, 2)
	rec.Prune()
	for _, p := range []string{victim, sibling, filepath.Join(outside, "x")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("retention removed %s outside the recordings folder", p)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "cam1", day)); err != nil {
		t.Error("a symbolic link inside the recordings folder was removed or followed")
	}
}

func TestRetentionKeepsTheNewestSegment(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	older := seg(t, root, "cam1", now.Add(-2*time.Hour), 60, 1000)
	newest := seg(t, root, "cam1", now.Add(-time.Hour), 60, 1000)
	otherNewest := seg(t, root, "cam2", now.Add(-3*time.Hour), 60, 1000)
	rec := quietRecorder(t, root, now, 10)
	rec.Prune()
	if _, err := os.Stat(newest); err != nil {
		t.Error("the newest segment was deleted")
	}
	if _, err := os.Stat(otherNewest); err != nil {
		t.Error("the other camera's newest segment was deleted")
	}
	if _, err := os.Stat(older); err == nil {
		t.Error("the older segment over the cap was kept")
	}
}

func TestRetentionDeletesEachCamerasOldestFirst(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), "recordings")
	a := seg(t, root, "cam1", now.Add(-3*time.Hour), 60, 100)
	b := seg(t, root, "cam2", now.Add(-150*time.Minute), 60, 100)
	c := seg(t, root, "cam1", now.Add(-2*time.Hour), 60, 100)
	d := seg(t, root, "cam2", now.Add(-time.Hour), 60, 100)
	rec := quietRecorder(t, root, now, 250)
	rec.Prune()
	for p, want := range map[string]bool{a: false, b: false, c: true, d: true} {
		_, err := os.Stat(p)
		if exists := err == nil; exists != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(filepath.Dir(filepath.Dir(p)))+"/"+filepath.Base(p), exists, want)
		}
	}
	rec.Prune()
	if st := rec.Status(); st.UsedBytes != 200 {
		t.Errorf("a second Prune changed the total to %d", st.UsedBytes)
	}
}

func TestSegmentTimesAndSkipComeFromTheFileNames(t *testing.T) {
	root := filepath.Join(t.TempDir(), "recordings")
	day := filepath.Join(root, "cam1", "2026-11-30")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"20261130T035800Z-60.mp4",
		"20261130T040000.250Z-58750ms.mp4",
		"20261130T040057.250Z-59000ms.mp4",
		"20261130T040300.000Z-1200ms.mp4",
	} {
		if err := os.WriteFile(filepath.Join(day, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for run := 0; run < 2; run++ {
		rec := quietRecorder(t, root, time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC), 1<<30)
		segs := rec.Segments("cam1", "2026-11-30")
		out, _ := json.Marshal(segs)
		want := `[{"id":"cam1-20261130T035800Z","start":"2026-11-30T03:58:00.000Z","end":"2026-11-30T03:59:00.000Z","bytes":1,"skip":0},` +
			`{"id":"cam1-20261130T040000.250Z","start":"2026-11-30T04:00:00.250Z","end":"2026-11-30T04:00:59.000Z","bytes":1,"skip":0},` +
			`{"id":"cam1-20261130T040057.250Z","start":"2026-11-30T04:00:57.250Z","end":"2026-11-30T04:01:56.250Z","bytes":1,"skip":1.75},` +
			`{"id":"cam1-20261130T040300.000Z","start":"2026-11-30T04:03:00.000Z","end":"2026-11-30T04:03:01.200Z","bytes":1,"skip":0}]`
		if string(out) != want {
			t.Errorf("run %d:\n got %s\nwant %s", run, out, want)
		}
		if s, err := rec.Lookup("cam1-20261130T040057.250Z"); err != nil || s.Skip != 0 && s.Start.IsZero() {
			t.Errorf("looking up an exact id: %+v %v", s, err)
		}
		at := time.Date(2026, 11, 30, 4, 1, 56, 0, time.UTC)
		if !rec.Covers("cam1", at) || rec.Covers("cam1", at.Add(time.Second)) || !rec.Covers("cam1", time.Date(2026, 11, 30, 4, 0, 58, 0, time.UTC)) {
			t.Error("Covers does not follow the exact times")
		}
		rec.Close()
	}
}

func TestARecordingGoneFromTheDriveLeavesTheListAndTheTotals(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	first := now.Add(-3 * time.Minute)
	paths := []string{
		seg(t, root, "cam1", first, 60, 1000),
		seg(t, root, "cam1", first.Add(time.Minute), 60, 2000),
		seg(t, root, "cam1", first.Add(2*time.Minute), 60, 4000),
	}
	rec := quietRecorder(t, root, now, 0)
	used := func() int64 {
		for _, c := range rec.Status().Cameras {
			if c.ID == "cam1" {
				return c.UsedBytes
			}
		}
		return -1
	}
	if got := used(); got != 7000 {
		t.Fatalf("used %d bytes before anything went missing, want 7000", got)
	}

	if err := os.Remove(paths[1]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rec.Open(segID("cam1", first.Add(time.Minute))); !errors.Is(err, recorder.ErrNotFound) {
		t.Fatalf("opening the missing file: %v, want ErrNotFound", err)
	}
	if got := len(rec.Segments("cam1", "2026-11-30")); got != 2 {
		t.Errorf("after a failed open the list holds %d files, want 2", got)
	}
	if got := used(); got != 5000 {
		t.Errorf("after a failed open %d bytes are counted, want 5000", got)
	}

	if err := os.Remove(paths[0]); err != nil {
		t.Fatal(err)
	}
	rec.Reconcile()
	list := rec.Segments("cam1", "2026-11-30")
	if len(list) != 1 || list[0].ID != segID("cam1", first.Add(2*time.Minute)) {
		t.Errorf("after the regular pass the list is %v, want only the newest file", list)
	}
	if got := used(); got != 4000 {
		t.Errorf("after the regular pass %d bytes are counted, want 4000", got)
	}
	rec.Reconcile()
	if f, _, err := rec.Open(list[0].ID); err != nil {
		t.Errorf("a file still on the drive no longer opens: %v", err)
	} else {
		f.Close()
	}
}

func TestAFileThatCannotBeReadIsNotForgotten(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	p := seg(t, root, "cam1", now.Add(-time.Minute), 60, 1000)
	rec := quietRecorder(t, root, now, 0)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rec.Open(segID("cam1", now.Add(-time.Minute))); err == nil {
		t.Fatal("a folder in place of the file opened")
	}
	rec.Reconcile()
	if got := len(rec.Segments("cam1", "2026-11-30")); got != 1 {
		t.Errorf("something that is there but is not a plain file was dropped from the list (%d left)", got)
	}
}
