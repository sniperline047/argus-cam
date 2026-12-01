package alerts_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/alerts"
	"argus/internal/events"
	"argus/internal/settings"
)

func base() settings.Settings {
	s := settings.Defaults([]string{"cam1", "cam2"}, "fake")
	s.Cameras["cam1"] = settings.Camera{MotionAlerts: true, Recording: true}
	s.Cameras["cam2"] = settings.Camera{MotionAlerts: false}
	s.QuietHours = settings.QuietHours{Enabled: true, From: "22:00", To: "07:00"}
	return s
}

func TestWanted(t *testing.T) {
	day := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	night := time.Date(2026, 11, 30, 23, 0, 0, 0, time.Local)
	s := base()
	noProblems := base()
	noProblems.Problems = settings.Problems{}

	for _, tc := range []struct {
		what string
		ev   events.Event
		s    settings.Settings
		at   time.Time
		want bool
	}{
		{"motion on a camera with alerts on", events.Event{Kind: events.Motion, Camera: "cam1"}, s, day, true},
		{"motion on a camera with alerts off", events.Event{Kind: events.Motion, Camera: "cam2"}, s, day, false},
		{"motion during quiet hours", events.Event{Kind: events.Motion, Camera: "cam1"}, s, night, false},
		{"motion on an unknown camera", events.Event{Kind: events.Motion, Camera: "cam9"}, s, day, false},
		{"camera offline at night", events.Event{Kind: events.Offline, Camera: "cam2"}, s, night, true},
		{"camera back", events.Event{Kind: events.Online, Camera: "cam1"}, s, day, true},
		{"router down at night", events.Event{Kind: events.RouterDown, Router: "router1"}, s, night, true},
		{"router back", events.Event{Kind: events.RouterUp, Router: "router1"}, s, day, true},
		{"camera offline with the switch off", events.Event{Kind: events.Offline}, noProblems, day, false},
		{"router down with the switch off", events.Event{Kind: events.RouterDown}, noProblems, day, false},
		{"unknown kind", events.Event{Kind: "other"}, s, day, false},
	} {
		if got := alerts.Wanted(tc.ev, tc.s, tc.at); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.what, got, tc.want)
		}
	}
}

type fake struct {
	mu       sync.Mutex
	failures int
	sent     []alerts.Alert
	tries    int
	block    chan struct{}
}

func (f *fake) Send(ctx context.Context, a alerts.Alert) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries++
	if f.failures > 0 {
		f.failures--
		return errors.New("not today")
	}
	f.sent = append(f.sent, a)
	return nil
}

func (f *fake) counts() (tries, sent int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tries, len(f.sent)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type logged struct {
	mu    sync.Mutex
	lines []string
}

func (l *logged) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
	_ = args
}

func (l *logged) has(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, part) {
			return true
		}
	}
	return false
}

func dispatcher(f *fake, s settings.Settings, log *logged) *alerts.Dispatcher {
	d := alerts.NewDispatcher(func() settings.Settings { return s }, map[string]alerts.Notifier{"fake": f}, log.logf)
	d.Backoff = time.Millisecond
	d.SendTimeout = time.Second
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	return d
}

func TestRetriesThenGivesUp(t *testing.T) {
	f := &fake{failures: 2}
	log := &logged{}
	d := dispatcher(f, base(), log)
	go d.Run(t.Context())

	if !d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "Camera not answering", "Patio stopped answering.") {
		t.Fatal("a wanted alert was not queued")
	}
	waitFor(t, "the alert to get through", func() bool { _, sent := f.counts(); return sent == 1 })
	if tries, _ := f.counts(); tries != 3 {
		t.Errorf("tries = %d, want 3 (two failures, then success)", tries)
	}

	f.mu.Lock()
	f.failures = 100
	f.mu.Unlock()
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "giving up", func() bool { return log.has("could not send an alert") })
	if tries, sent := f.counts(); tries != 3+d.Attempts || sent != 1 {
		t.Errorf("after a lasting failure: tries %d, sent %d; want %d tries and still 1 sent", tries, sent, 3+d.Attempts)
	}

	if d.Notify(events.Event{Kind: events.Motion, Camera: "cam2"}, "t", "m") {
		t.Error("an unwanted alert was queued")
	}
}

func TestNotifyNeverBlocks(t *testing.T) {
	f := &fake{block: make(chan struct{})}
	defer close(f.block)
	log := &logged{}
	d := dispatcher(f, base(), log)
	go d.Run(t.Context())

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range alerts.QueueSize + 20 {
			d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Notify blocked behind a sender that does not answer")
	}
	if !log.has("too many alerts waiting") {
		t.Error("dropping alerts was not logged")
	}
}

func TestUnknownSenderIsLogged(t *testing.T) {
	s := base()
	s.AlertSender = "pigeon"
	log := &logged{}
	d := dispatcher(&fake{}, s, log)
	go d.Run(t.Context())
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "the missing sender to be logged", func() bool { return log.has("is not set up") })
}

func TestDescribe(t *testing.T) {
	for _, tc := range []struct {
		ev           events.Event
		title, words string
	}{
		{events.Event{Kind: events.Motion}, "Motion: Patio", "Patio saw motion."},
		{events.Event{Kind: events.Offline}, "Patio is offline", "Check that it is plugged in and its light is on."},
		{events.Event{Kind: events.Online}, "Patio is back online", "Patio is working again."},
		{events.Event{Kind: events.RouterDown}, "Garage router Wi-Fi is down", "2 cameras offline: Patio, Cabin."},
		{events.Event{Kind: events.RouterUp}, "Garage router Wi-Fi is back", "Its cameras are coming back online."},
		{events.Event{Kind: events.DiskLow}, "Storage is full", "Recording has stopped until there is room again."},
		{events.Event{Kind: events.DiskOK}, "Storage is fine again", "Recording has started again."},
		{events.Event{Kind: events.RecordingProblem}, "Patio isn't recording", "Recording has stopped working for this camera."},
		{events.Event{Kind: events.RecordingOK}, "Patio is recording again", "Recording works again for this camera."},
	} {
		title, msg := alerts.Describe(tc.ev, "Patio", "Garage router", []string{"Patio", "Cabin"})
		if title != tc.title || msg != tc.words {
			t.Errorf("%s: %q / %q, want %q / %q", tc.ev.Kind, title, msg, tc.title, tc.words)
		}
	}
	for _, kind := range events.Kinds {
		title, msg := alerts.Describe(events.Event{Kind: kind}, "Patio", "Garage router", nil)
		if title == "Argus" || strings.Contains(title+msg, "_") {
			t.Errorf("%s has no plain words: %q / %q", kind, title, msg)
		}
	}
}

type captured struct {
	mu    sync.Mutex
	lines []string
}

func (c *captured) logf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, fmt.Sprintf(format, args...))
}

func (c *captured) all() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, "\n")
}

func TestRulesForEveryKindAndSwitch(t *testing.T) {
	day := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	night := time.Date(2026, 11, 30, 23, 0, 0, 0, time.Local)
	kinds := []events.Kind{events.Motion, events.Offline, events.Online, events.RouterDown, events.RouterUp}
	for _, kind := range kinds {
		for mask := range 32 {
			motion, offline, router, quietOn, atNight := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0, mask&16 != 0
			s := settings.Defaults([]string{"cam1"}, "fake")
			s.Cameras["cam1"] = settings.Camera{MotionAlerts: motion, Recording: true}
			s.Problems = settings.Problems{CameraOffline: offline}
			s.QuietHours = settings.QuietHours{Enabled: quietOn, From: "22:00", To: "07:00"}
			at := day
			if atNight {
				at = night
			}
			var want bool
			switch kind {
			case events.Motion:
				want = motion && !(quietOn && atNight)
			case events.Offline, events.Online, events.RouterDown, events.RouterUp:
				want = offline
			}
			ev := events.Event{Kind: kind, Camera: "cam1", Router: "router1"}
			if got := alerts.Wanted(ev, s, at); got != want {
				t.Errorf("%s with motion=%v offline=%v router=%v quiet=%v night=%v: %v, want %v",
					kind, motion, offline, router, quietOn, atNight, got, want)
			}
		}
	}
}

func TestQuietHourBoundariesThroughNotify(t *testing.T) {
	s := base()
	for _, tc := range []struct {
		h, m, sec int
		want      bool
	}{
		{21, 59, 59, true},
		{22, 0, 0, false},
		{23, 59, 59, false},
		{0, 0, 0, false},
		{6, 59, 59, false},
		{7, 0, 0, true},
		{12, 0, 0, true},
	} {
		d := alerts.NewDispatcher(func() settings.Settings { return s }, map[string]alerts.Notifier{"fake": &fake{}}, (&captured{}).logf)
		when := time.Date(2026, 11, 30, tc.h, tc.m, tc.sec, 0, time.Local)
		d.Now = func() time.Time { return when }
		if got := d.Notify(events.Event{Kind: events.Motion, Camera: "cam1"}, "t", "m"); got != tc.want {
			t.Errorf("motion at %s: queued %v, want %v", when.Format("15:04:05"), got, tc.want)
		}
		if !d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m") {
			t.Errorf("a camera problem at %s was held back by quiet hours", when.Format("15:04:05"))
		}
	}
}

type timed struct {
	mu    sync.Mutex
	times []time.Time
	fail  int
}

func (f *timed) Send(context.Context, alerts.Alert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.times = append(f.times, time.Now())
	if len(f.times) <= f.fail {
		return errors.New("try later")
	}
	return nil
}

func (f *timed) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.times)
}

func TestBackoffDoubles(t *testing.T) {
	f := &timed{fail: 3}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, (&captured{}).logf)
	d.Backoff = 40 * time.Millisecond
	d.Attempts = 4
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	go d.Run(t.Context())
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "four tries", func() bool { return f.count() == 4 })
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, want := range []time.Duration{40, 80, 160} {
		gap := f.times[i+1].Sub(f.times[i])
		if gap < want*time.Millisecond {
			t.Errorf("wait before try %d = %s, want at least %dms", i+2, gap, want)
		}
	}
}

func TestOneAttemptMeansNoRetry(t *testing.T) {
	f := &timed{fail: 10}
	log := &captured{}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, log.logf)
	d.Attempts = 1
	d.Backoff = time.Millisecond
	go d.Run(t.Context())
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "giving up", func() bool { return strings.Contains(log.all(), "after 1 tries") })
	time.Sleep(50 * time.Millisecond)
	if n := f.count(); n != 1 {
		t.Errorf("tries = %d, want 1", n)
	}
}

func TestShutdownDuringBackoffStopsRetrying(t *testing.T) {
	f := &timed{fail: 100}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, (&captured{}).logf)
	d.Backoff = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	ran := make(chan struct{})
	go func() { defer close(ran); d.Run(ctx) }()
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "the first try", func() bool { return f.count() == 1 })
	cancel()
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept waiting to retry after shutdown")
	}
	if n := f.count(); n != 1 {
		t.Errorf("tries after shutdown = %d, want 1", n)
	}
}

type deaf struct{ started chan struct{} }

func (d deaf) Send(context.Context, alerts.Alert) error {
	select {
	case d.started <- struct{}{}:
	default:
	}
	select {}
}

func TestSenderThatNeverReturnsDoesNotBlockNotify(t *testing.T) {
	sender := deaf{started: make(chan struct{}, 1)}
	log := &captured{}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": sender}, log.logf)
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx)
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "first")
	<-sender.started
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range alerts.QueueSize * 2 {
			d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "later")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Notify blocked behind a sender that never returns")
	}
	if !strings.Contains(log.all(), "too many alerts waiting, this one was dropped: later") {
		t.Errorf("dropping was not logged with the alert's message:\n%s", log.all())
	}
}

func TestSenderThatNeverReturnsDoesNotBlockShutdown(t *testing.T) {
	sender := deaf{started: make(chan struct{}, 1)}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": sender}, (&captured{}).logf)
	d.SendTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); d.Run(ctx) }()
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	<-sender.started
	cancel()
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after shutdown while a sender hung")
	}
}

func TestEachAttemptIsBoundedBySendTimeout(t *testing.T) {
	f := &fake{block: make(chan struct{})}
	defer close(f.block)
	log := &captured{}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, log.logf)
	d.SendTimeout = 30 * time.Millisecond
	d.Backoff = time.Millisecond
	d.Attempts = 3
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	go d.Run(t.Context())
	start := time.Now()
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	waitFor(t, "giving up on a slow sender", func() bool { return strings.Contains(log.all(), "after 3 tries") })
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("three bounded tries took %s", took)
	}
	if !strings.Contains(log.all(), "deadline exceeded") {
		t.Errorf("the give-up line does not say the sender was too slow:\n%s", log.all())
	}
}

func TestSenderIsChosenWhenSending(t *testing.T) {
	first, second := &fake{}, &fake{}
	var mu sync.Mutex
	s := base()
	s.AlertSender = "first"
	current := func() settings.Settings {
		mu.Lock()
		defer mu.Unlock()
		return s.Clone()
	}
	d := alerts.NewDispatcher(current, map[string]alerts.Notifier{"first": first, "second": second}, (&captured{}).logf)
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	mu.Lock()
	s.AlertSender = "second"
	mu.Unlock()
	go d.Run(t.Context())
	waitFor(t, "the alert to be sent", func() bool { _, n := second.counts(); return n == 1 })
	if _, n := first.counts(); n != 0 {
		t.Error("the alert went to the sender chosen before the change")
	}
}

func TestQueuedAlertsAreDroppedAtShutdown(t *testing.T) {
	f := &fake{}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, (&captured{}).logf)
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	for range 5 {
		d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "m")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.Run(ctx)
	if tries, _ := f.counts(); tries > 1 {
		t.Errorf("%d alerts were sent after shutdown", tries)
	}
}

func TestFullQueueKeepsTheFirstAlerts(t *testing.T) {
	log := &captured{}
	f := &fake{}
	d := alerts.NewDispatcher(base, map[string]alerts.Notifier{"fake": f}, log.logf)
	d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
	for i := range alerts.QueueSize {
		if !d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", fmt.Sprintf("alert %d", i)) {
			t.Fatalf("alert %d was dropped before the queue was full", i)
		}
	}
	if d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "t", "one too many") {
		t.Error("an alert past the queue size was queued")
	}
	if !strings.Contains(log.all(), "dropped: one too many") {
		t.Errorf("the dropped alert was not named in the log:\n%s", log.all())
	}
	go d.Run(t.Context())
	waitFor(t, "the queue to drain", func() bool { _, n := f.counts(); return n == alerts.QueueSize })
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent[0].Message != "alert 0" || f.sent[alerts.QueueSize-1].Message != fmt.Sprintf("alert %d", alerts.QueueSize-1) {
		t.Errorf("alerts were not sent in order: first %q, last %q", f.sent[0].Message, f.sent[alerts.QueueSize-1].Message)
	}
}

func TestDescribeSingularAndUnknown(t *testing.T) {
	_, msg := alerts.Describe(events.Event{Kind: events.RouterDown}, "", "Hall router", []string{"Patio"})
	if msg != "1 camera offline: Patio." {
		t.Errorf("one camera: %q", msg)
	}
	_, msg = alerts.Describe(events.Event{Kind: events.RouterDown}, "", "Hall router", nil)
	if msg != "0 cameras offline." {
		t.Errorf("no cameras: %q", msg)
	}
	if title, _ := alerts.Describe(events.Event{Kind: "other"}, "Patio", "", nil); title != "Argus" {
		t.Errorf("an unknown kind got the title %q, want Argus", title)
	}
	if title, msg := alerts.DescribeRouterUp("Hall router", 2, []string{"Cabin"}); title != "Hall router Wi-Fi is back" || msg != "2 cameras are back online. Still offline: Cabin." {
		t.Errorf("router back: %q / %q", title, msg)
	}
}
