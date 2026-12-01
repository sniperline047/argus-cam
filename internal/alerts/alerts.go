// Package alerts decides which events deserve an alert and sends them through the chosen sender.
package alerts

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"argus/internal/events"
	"argus/internal/settings"
)

// Alert is one message to the owner.
type Alert struct {
	Title   string
	Message string
	Event   events.Event
}

// Notifier sends alerts somewhere.
type Notifier interface {
	Send(ctx context.Context, a Alert) error
}

// Wanted reports whether ev should become an alert under s at time now. Motion follows the camera's
// motion-alert switch and is held back during quiet hours. Cameras going offline and coming back, alone or all
// those behind one router together, follow the camera-offline switch and ignore quiet hours.
func Wanted(ev events.Event, s settings.Settings, now time.Time) bool {
	switch ev.Kind {
	case events.Motion:
		return s.Cameras[ev.Camera].MotionAlerts && !s.QuietHours.InQuietHours(now)
	case events.Offline, events.Online, events.RouterDown, events.RouterUp:
		return s.Problems.CameraOffline
	}
	return false
}

// Dispatcher queues alerts and sends them in the background with retries, so a slow or failing sender
// never holds up the caller.
type Dispatcher struct {
	settings func() settings.Settings
	senders  map[string]Notifier
	logf     func(format string, args ...any)

	// Now is the clock used for quiet hours.
	Now func() time.Time

	// Attempts is how many times one alert is tried, and Backoff the wait before the first retry, doubling each time.
	Attempts int
	Backoff  time.Duration
	// SendTimeout bounds one attempt.
	SendTimeout time.Duration

	queue chan Alert
	once  sync.Once
	wg    sync.WaitGroup
}

// QueueSize is how many alerts may wait to be sent before new ones are dropped with a log line.
const QueueSize = 64

// NewDispatcher returns a Dispatcher that reads the current settings through current and sends through the
// sender named in them. senders maps sender names to notifiers.
func NewDispatcher(current func() settings.Settings, senders map[string]Notifier, logf func(format string, args ...any)) *Dispatcher {
	return &Dispatcher{
		settings:    current,
		senders:     senders,
		logf:        logf,
		Now:         time.Now,
		Attempts:    4,
		Backoff:     2 * time.Second,
		SendTimeout: 10 * time.Second,
		queue:       make(chan Alert, QueueSize),
	}
}

// Notify turns ev into an alert if the settings want one, and queues it. It never blocks.
func (d *Dispatcher) Notify(ev events.Event, title, message string) bool {
	if !Wanted(ev, d.settings(), d.Now()) {
		return false
	}
	select {
	case d.queue <- Alert{Title: title, Message: message, Event: ev}:
		return true
	default:
		d.logf("argus: too many alerts waiting, this one was dropped: %s", message)
		return false
	}
}

// Run sends queued alerts until ctx ends. Alerts still waiting then are dropped.
func (d *Dispatcher) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case a := <-d.queue:
			if ctx.Err() != nil {
				return
			}
			d.send(ctx, a)
		}
	}
}

func (d *Dispatcher) send(ctx context.Context, a Alert) {
	name := d.settings().AlertSender
	n, ok := d.senders[name]
	if !ok {
		d.logf("argus: alert not sent: alerts are set to go to %q, which is not set up: %s", name, a.Title)
		return
	}
	wait := d.Backoff
	for attempt := 1; ; attempt++ {
		err := d.attempt(ctx, n, a)
		if err == nil {
			return
		}
		if attempt >= d.Attempts || ctx.Err() != nil {
			d.logf("argus: could not send an alert after %d tries: %v", attempt, err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// attempt runs one Send bounded by SendTimeout, even if the sender ignores its context.
func (d *Dispatcher) attempt(ctx context.Context, n Notifier, a Alert) error {
	try, cancel := context.WithTimeout(ctx, d.SendTimeout)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- n.Send(try, a) }()
	select {
	case err := <-result:
		return err
	case <-try.Done():
		return try.Err()
	}
}

// Describe returns a plain title and message for ev, naming the camera first, using cameraName and routerName for
// the event's camera and router; cameras names the cameras behind a router that went down.
func Describe(ev events.Event, cameraName, routerName string, cameras []string) (title, message string) {
	switch ev.Kind {
	case events.Motion:
		return "Motion: " + cameraName, cameraName + " saw motion."
	case events.Offline:
		return cameraName + " is offline", "Check that it is plugged in and its light is on."
	case events.Online:
		return cameraName + " is back online", cameraName + " is working again."
	case events.RouterDown:
		message = fmt.Sprintf("%d %s offline", len(cameras), plural(len(cameras), "camera", "cameras"))
		if len(cameras) > 0 {
			message += ": " + strings.Join(cameras, ", ")
		}
		return routerName + " Wi-Fi is down", message + "."
	case events.RouterUp:
		return routerName + " Wi-Fi is back", "Its cameras are coming back online."
	case events.DiskLow:
		return "Storage is full", "Recording has stopped until there is room again."
	case events.DiskOK:
		return "Storage is fine again", "Recording has started again."
	case events.RecordingProblem:
		return cameraName + " isn't recording", "Recording has stopped working for this camera."
	case events.RecordingOK:
		return cameraName + " is recording again", "Recording works again for this camera."
	case events.CameraAdded:
		return cameraName + " was added", "It now shows with the other cameras."
	case events.CameraChanged:
		return cameraName + " has a new address", "Its address was changed by hand."
	case events.CameraRemoved:
		return cameraName + " was removed", "Its recordings were deleted."
	}
	return "Argus", "Something happened that Argus has no words for yet."
}

// DescribeRouterUp words a router coming back: how many of its cameras are back and which are still offline.
func DescribeRouterUp(routerName string, back int, still []string) (title, message string) {
	message = fmt.Sprintf("%d %s back online.", back, plural(back, "camera is", "cameras are"))
	if len(still) > 0 {
		message += fmt.Sprintf(" Still offline: %s.", strings.Join(still, ", "))
	}
	return routerName + " Wi-Fi is back", message
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
