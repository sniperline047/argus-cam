package recorder_test

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/recorder"
	"argus/internal/settings"
)

// closeRig is a recorder that never fetches video, with a clock that stands still and an OnMotion the test can hold.
type closeRig struct {
	rec     *recorder.Recorder
	stopAt  time.Time
	entered chan struct{}
	release chan struct{}

	mu    sync.Mutex
	notes []string
	logs  []string
}

func (c *closeRig) heard() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.notes...)
}

func (c *closeRig) logged() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.logs, "\n")
}

func note(id string, started bool, at time.Time) string {
	word := "ended"
	if started {
		word = "started"
	}
	return fmt.Sprintf("%s %s %s", id, word, at.UTC().Format("15:04:05"))
}

// newCloseRig builds the recorder. With hold, OnMotion signals entered and then waits for release on every call.
func newCloseRig(t *testing.T, hold bool, closeWait time.Duration) *closeRig {
	t.Helper()
	c := &closeRig{stopAt: time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC), entered: make(chan struct{}, recorder.NotesQueue+8), release: make(chan struct{})}
	set := settings.Defaults([]string{"cam1", "cam2"}, "log")
	rec, err := recorder.New(recorder.Options{
		Root: filepath.Join(t.TempDir(), "recordings"), Cameras: cams, Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) {
			return nil, fmt.Errorf("no video in this test")
		},
		Logf: func(format string, args ...any) {
			c.mu.Lock()
			c.logs = append(c.logs, fmt.Sprintf(format, args...))
			c.mu.Unlock()
		},
		Now:       func() time.Time { return c.stopAt },
		CloseWait: closeWait,
		OnMotion: func(id string, started bool, at time.Time) {
			if hold {
				c.entered <- struct{}{}
				<-c.release
			}
			c.mu.Lock()
			c.notes = append(c.notes, note(id, started, at))
			c.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.rec = rec
	return c
}

var (
	began = time.Date(2026, 12, 1, 9, 29, 0, 0, time.UTC)
	ended = time.Date(2026, 12, 1, 9, 29, 40, 0, time.UTC)
)

func TestCloseHandsOverEveryQueuedMotionChangeBeforeItReturns(t *testing.T) {
	c := newCloseRig(t, true, time.Minute)
	c.rec.NoteMotion("cam1", true, began)
	<-c.entered
	c.rec.NoteMotion("cam1", false, ended)
	c.rec.NoteMotion("cam2", true, began)
	c.rec.NoteMotion("cam2", false, ended)
	if got := c.heard(); len(got) != 0 {
		t.Fatalf("the held callback already finished: %v", got)
	}
	closed := make(chan error, 1)
	go func() { closed <- c.rec.Close() }()
	close(c.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	want := []string{"cam1 started 09:29:00", "cam1 ended 09:29:40", "cam2 started 09:29:00", "cam2 ended 09:29:40"}
	if got := c.heard(); strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("when Close returned OnMotion had heard %v, want %v", got, want)
	}
	if logs := c.logged(); logs != "" {
		t.Errorf("a clean close logged: %s", logs)
	}
}

func TestCloseEndsAMovementThatNeverGotItsEnd(t *testing.T) {
	c := newCloseRig(t, false, time.Minute)
	c.rec.NoteMotion("cam2", true, began)
	c.rec.NoteMotion("cam1", true, began)
	c.rec.NoteMotion("cam2", false, ended)
	c.rec.NoteMotion("cam2", true, ended.Add(5*time.Second))
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"cam2 started 09:29:00", "cam1 started 09:29:00", "cam2 ended 09:29:40", "cam2 started 09:29:45",
		"cam1 ended 09:30:00", "cam2 ended 09:30:00"}
	if got := c.heard(); strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("OnMotion heard %v, want %v (both open movements ended at the stop time)", got, want)
	}
}

func TestCloseAddsNoEndForMovementThatAlreadyEnded(t *testing.T) {
	c := newCloseRig(t, false, time.Minute)
	c.rec.NoteMotion("cam1", true, began)
	c.rec.NoteMotion("cam1", false, ended)
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.heard(); len(got) != 2 || got[1] != "cam1 ended 09:29:40" {
		t.Errorf("OnMotion heard %v, want the start and its own end only", got)
	}
}

func TestCloseEndsAMovementWhoseEndWasDroppedFromAFullQueue(t *testing.T) {
	c := newCloseRig(t, true, time.Minute)
	c.rec.NoteMotion("cam1", true, began)
	<-c.entered
	for i := range recorder.NotesQueue {
		c.rec.NoteMotion("cam2", i%2 == 0, began.Add(time.Duration(i)*time.Second))
	}
	c.rec.NoteMotion("cam1", false, ended)
	if !strings.Contains(c.logged(), "one for cam1 was dropped") {
		t.Fatalf("the end for cam1 was expected to be dropped from the full queue; log: %q", c.logged())
	}
	closed := make(chan error, 1)
	go func() { closed <- c.rec.Close() }()
	close(c.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	got := c.heard()
	if len(got) != recorder.NotesQueue+2 {
		t.Fatalf("OnMotion heard %d changes, want %d", len(got), recorder.NotesQueue+2)
	}
	if last := got[len(got)-1]; last != "cam1 ended 09:30:00" {
		t.Errorf("the last change was %q, want cam1 ended at the stop time", last)
	}
	ends := 0
	for _, n := range got {
		if strings.HasPrefix(n, "cam1 ended") {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("cam1 was ended %d times, want once", ends)
	}
}

func TestCloseNeverHangsOnACallbackThatDoesNotReturn(t *testing.T) {
	c := newCloseRig(t, true, 20*time.Millisecond)
	t.Cleanup(func() { close(c.release) })
	c.rec.NoteMotion("cam1", true, began)
	<-c.entered
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.logged(), "stopping did not wait any longer") {
		t.Errorf("giving up the wait was not logged: %q", c.logged())
	}
	if strings.Contains(c.logged(), "%!") {
		t.Errorf("log line is not plain words: %q", c.logged())
	}
}

func TestCloseNeverHangsWhenTheQueueIsFullAndNothingDrainsIt(t *testing.T) {
	c := newCloseRig(t, true, 20*time.Millisecond)
	t.Cleanup(func() { close(c.release) })
	c.rec.NoteMotion("cam1", true, began)
	<-c.entered
	c.rec.NoteMotion("cam2", true, began)
	for i := 1; i < recorder.NotesQueue; i++ {
		c.rec.NoteMotion("cam1", i%2 == 0, began.Add(time.Duration(i)*time.Second))
	}
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.logged(), "stopping did not wait any longer") {
		t.Errorf("giving up the wait was not logged: %q", c.logged())
	}
}

func TestClosingTwiceAndChangesAfterCloseAreHarmless(t *testing.T) {
	c := newCloseRig(t, false, time.Minute)
	c.rec.NoteMotion("cam1", true, began)
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	c.rec.NoteMotion("cam1", true, ended)
	c.rec.NoteMotion("cam2", false, ended)
	if err := c.rec.Close(); err != nil {
		t.Errorf("a second Close failed: %v", err)
	}
	want := []string{"cam1 started 09:29:00", "cam1 ended 09:30:00"}
	if got := c.heard(); strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("OnMotion heard %v, want %v", got, want)
	}
}

func TestCloseAfterRunStoppedReleasesTheRecordingsFolder(t *testing.T) {
	c := newCloseRig(t, false, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.rec.Run(ctx) }()
	cancel()
	<-done
	if err := c.rec.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.heard(); len(got) != 0 {
		t.Errorf("a recorder that saw no movement told OnMotion %v", got)
	}
}
