package app_test

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/app"
	"argus/internal/config"
	"argus/internal/events"
	camrec "argus/internal/recorder"
	"argus/internal/settings"
)

func motionStore(t *testing.T) (*events.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	store, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return store, path
}

func patioName(id string) string {
	if id == "cam1" {
		return "Patio"
	}
	return "Garden"
}

func TestMotionRecorderOpensAndEndsOneEventPerMovement(t *testing.T) {
	store, _ := motionStore(t)
	var alerts []string
	notify := func(ev events.Event, title, message string) bool {
		alerts = append(alerts, title+" | "+message)
		return true
	}
	onMotion := app.MotionRecorder(store, patioName, notify, func(string, ...any) {})
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	onMotion("cam2", false, start)
	onMotion("cam1", true, start)
	onMotion("cam2", true, start.Add(time.Second))
	onMotion("cam1", false, start.Add(30*time.Second))
	onMotion("cam1", false, start.Add(40*time.Second))

	got, err := store.Query(events.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d events, want one per movement: %+v", len(got), got)
	}
	garden, patio := got[0], got[1]
	if patio.Camera != "cam1" || patio.Kind != events.Motion || patio.Detail != "Patio saw motion" || patio.End == nil || !patio.End.Equal(start.Add(30*time.Second)) || patio.EndUnknown {
		t.Errorf("patio event = %+v, want it ended 30 seconds after it started", patio)
	}
	if garden.Camera != "cam2" || garden.End != nil {
		t.Errorf("garden event = %+v, want it still going on", garden)
	}
	if len(alerts) != 2 || !strings.HasPrefix(alerts[0], "Motion: Patio") {
		t.Errorf("alerts = %v, want one per start", alerts)
	}
}

func TestMotionRecorderStillAlertsWhenTheEventCannotBeSaved(t *testing.T) {
	store, path := motionStore(t)
	var logs, alerts []string
	onMotion := app.MotionRecorder(store, patioName, func(_ events.Event, title, _ string) bool {
		alerts = append(alerts, title)
		return true
	}, func(format string, _ ...any) { logs = append(logs, format) })
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	onMotion("cam1", true, start)
	onMotion("cam1", false, start.Add(time.Minute))
	if len(alerts) != 1 || len(logs) != 1 {
		t.Errorf("alerts = %v, log lines = %d; want the alert sent and the failure logged once", alerts, len(logs))
	}
}

// TestACleanStopEndsTheOpenMovementInTheEventList joins the recorder and the event list the way the app does: a
// movement still going on when the recorder is closed must be ended in the event list by the time Close returns.
func TestACleanStopEndsTheOpenMovementInTheEventList(t *testing.T) {
	store, path := motionStore(t)
	stopAt := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	set := settings.Defaults([]string{"cam1"}, "log")
	rec, err := camrec.New(camrec.Options{
		Root: filepath.Join(t.TempDir(), "recordings"), Cameras: []config.Camera{{ID: "cam1", Name: "Patio"}},
		Location: time.UTC, Stream: "sd",
		Settings: func() settings.Settings { return set }, AtHome: func() bool { return true }, Live: func(string) bool { return true },
		Fetch: func(context.Context, string, url.Values) (io.ReadCloser, error) {
			return nil, errors.New("no video in this test")
		},
		Logf:     func(string, ...any) {},
		Now:      func() time.Time { return stopAt },
		OnMotion: app.MotionRecorder(store, patioName, func(events.Event, string, string) bool { return true }, func(string, ...any) {}),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec.NoteMotion("cam1", true, stopAt.Add(-time.Minute))
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(what string, s *events.Store) {
		t.Helper()
		got, err := s.Query(events.Query{Kind: events.Motion})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].End == nil || !got[0].End.Equal(stopAt) || got[0].EndUnknown {
			t.Errorf("%s: events = %+v, want one movement ended at the stop time with its end known", what, got)
		}
	}
	check("right after Close", store)

	again, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.CloseUnended(); err != nil {
		t.Fatal(err)
	}
	check("after the next start", again)
}
