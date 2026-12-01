package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/app"
	"argus/internal/cameras"
	"argus/internal/config"
	"argus/internal/events"
)

func TestChangeRecorder(t *testing.T) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.jsonl"), 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	type sent struct{ kind, title, message string }
	var alerts []sent
	notify := func(ev events.Event, title, message string) bool {
		alerts = append(alerts, sent{string(ev.Kind), title, message})
		return true
	}
	record := app.ChangeRecorder(&config.Config{}, store, notify, func(string, ...any) {})

	patio := config.Camera{ID: "cam1", Name: "Patio"}
	cabin := config.Camera{ID: "cam2", Name: "Cabin"}
	record(cameras.Change{Kind: cameras.WentQuiet, Camera: patio})
	record(cameras.Change{Kind: cameras.WentQuiet, Camera: cabin})
	record(cameras.Change{Kind: cameras.CameBack, Camera: patio})
	record(cameras.Change{Kind: cameras.CameBack, Camera: cabin})
	record(cameras.Change{Kind: cameras.NewAddress, Camera: patio})

	got, err := store.Query(events.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("recorded %d events, want 4: one for each camera going offline and coming back (an address change is not an event)", len(got))
	}
	want := []struct {
		kind   events.Kind
		camera string
	}{
		{events.Online, "cam2"},
		{events.Online, "cam1"},
		{events.Offline, "cam2"},
		{events.Offline, "cam1"},
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Camera != w.camera || got[i].Detail == "" {
			t.Errorf("event %d = %+v, want %s camera %q with a detail", i, got[i], w.kind, w.camera)
		}
	}
	if len(alerts) != 4 {
		t.Fatalf("%d alerts offered, want 4", len(alerts))
	}
	if alerts[0].title != "Patio is offline" || alerts[1].title != "Cabin is offline" || alerts[3].title != "Cabin is back online" {
		t.Errorf("alert messages = %+v", alerts)
	}
}

type offered struct {
	ev             events.Event
	title, message string
}

func recorder(t *testing.T, path string) (func(cameras.Change), *[]offered, *[]string) {
	t.Helper()
	store, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	var sent []offered
	var logs []string
	notify := func(ev events.Event, title, message string) bool {
		sent = append(sent, offered{ev, title, message})
		return false
	}
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	return app.ChangeRecorder(&config.Config{}, store, notify, logf), &sent, &logs
}

func TestRecorderSkipsUnknownChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	record, sent, _ := recorder(t, path)
	for _, kind := range []cameras.ChangeKind{cameras.NewAddress, "", "something else"} {
		record(cameras.Change{Kind: kind, Camera: config.Camera{ID: "cam1", Name: "Patio"}})
	}
	if len(*sent) != 0 {
		t.Errorf("%d alerts offered for changes that are not events", len(*sent))
	}
	again, _ := events.Open(path, 1<<20, time.UTC)
	if got, _ := again.Query(events.Query{}); len(got) != 0 {
		t.Errorf("recorded %d events for changes that are not events", len(got))
	}
}

func TestRecorderOffersTheSavedEvent(t *testing.T) {
	record, sent, _ := recorder(t, filepath.Join(t.TempDir(), "events.jsonl"))
	shed := config.Camera{ID: "cam3", Name: "Shed"}
	record(cameras.Change{Kind: cameras.WentQuiet, Camera: shed})
	record(cameras.Change{Kind: cameras.CameBack, Camera: shed})

	if len(*sent) != 2 {
		t.Fatalf("%d alerts offered, want 2", len(*sent))
	}
	first := (*sent)[0]
	if first.ev.ID != 1 || first.ev.Time.IsZero() || first.ev.Camera != "cam3" {
		t.Errorf("offered event = %+v, want the saved one with its id and time", first.ev)
	}
	if first.title != "Shed is offline" || first.message != "Check that it is plugged in and its light is on." {
		t.Errorf("quiet camera alert = %q / %q", first.title, first.message)
	}
	if back := (*sent)[1]; back.title != "Shed is back online" || back.ev.Kind != events.Online || back.ev.ID != 2 {
		t.Errorf("camera back alert = %+v", back)
	}
}

func TestRecorderStillAlertsWhenTheEventCannotBeSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	record, sent, logs := recorder(t, path)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	record(cameras.Change{Kind: cameras.WentQuiet, Camera: config.Camera{ID: "cam1", Name: "Patio"}})
	if len(*sent) != 1 || (*sent)[0].title != "Patio is offline" {
		t.Fatalf("alerts offered = %+v, want the alert even though saving failed", *sent)
	}
	if (*sent)[0].ev.ID != 0 {
		t.Errorf("an event that was not saved was offered with id %d", (*sent)[0].ev.ID)
	}
	if len(*logs) != 1 || !strings.Contains((*logs)[0], "event list") {
		t.Errorf("logs = %q, want one line saying the event list could not be written", *logs)
	}
}

func TestRenamedUsesTheOwnersNames(t *testing.T) {
	var got cameras.Change
	hook := app.Renamed(func(c cameras.Change) { got = c }, func() map[string]string {
		return map[string]string{"cam1": "Front door", "cam2": "Garden"}
	})
	hook(cameras.Change{Kind: cameras.WentQuiet, Camera: config.Camera{ID: "cam1", Name: "Patio"}})
	if got.Camera.Name != "Front door" || got.Kind != cameras.WentQuiet {
		t.Errorf("renamed change = %+v", got)
	}
	hook(cameras.Change{Kind: cameras.CameBack, Camera: config.Camera{ID: "cam3", Name: "Shed"}})
	if got.Camera.Name != "Shed" {
		t.Errorf("a camera the owner did not rename = %+v, want its own name kept", got)
	}
}

func TestQueuedDeliversEverythingHandedOverBeforeFinish(t *testing.T) {
	var got []string
	handOver, run, finish := app.Queued(func(c cameras.Change) { got = append(got, c.Camera.ID) })
	done := make(chan struct{})
	go func() { run(); close(done) }()
	for i := 0; i < 300; i++ {
		handOver(cameras.Change{Kind: cameras.WentQuiet, Camera: config.Camera{ID: fmt.Sprint(i)}})
	}
	finish()
	<-done
	if len(got) != 300 {
		t.Errorf("%d of 300 changes delivered", len(got))
	}
	handOver(cameras.Change{Kind: cameras.WentQuiet})
	finish()
	if len(got) != 300 {
		t.Error("a change handed over after finish was delivered")
	}
}
