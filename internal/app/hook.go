package app

import (
	"slices"
	"sync"
	"time"

	"argus/internal/alerts"
	"argus/internal/cameras"
	"argus/internal/config"
	"argus/internal/events"
)

// Notify queues an alert for an event; *alerts.Dispatcher's Notify is one.
type Notify func(ev events.Event, title, message string) bool

// ChangeRecorder returns the tracker hook: each camera or router change becomes an event in store and, when the
// settings want it, an alert through notify. Address changes are only logged by the tracker and recorded nowhere.
// The event's time is set before saving, so an alert still carries it when saving fails.
func ChangeRecorder(cfg *config.Config, store *events.Store, notify Notify, logf func(format string, args ...any)) func(cameras.Change) {
	return func(c cameras.Change) {
		ev := events.Event{Time: time.Now()}
		if !c.Since.IsZero() {
			ev.Time = c.Since
		}
		switch c.Kind {
		case cameras.WentQuiet:
			ev.Kind, ev.Camera, ev.Router, ev.Detail = events.Offline, c.Camera.ID, c.Camera.Router, c.Camera.Name+" is offline"
		case cameras.CameBack:
			ev.Kind, ev.Camera, ev.Router, ev.Detail = events.Online, c.Camera.ID, c.Camera.Router, c.Camera.Name+" is back online"
		case cameras.RouterDown:
			ev.Kind, ev.Router, ev.Detail = events.RouterDown, c.Router.ID, c.Router.Name+" is not answering, so its cameras are offline"
		case cameras.RouterUp:
			ev.Kind, ev.Router, ev.Detail = events.RouterUp, c.Router.ID, c.Router.Name+" is answering again"
		default:
			return
		}
		saved, err := store.Add(ev)
		if err != nil {
			logf("argus: %v", err)
			saved = ev
		}
		var behind []string
		for _, cam := range c.Cameras {
			behind = append(behind, cam.Name)
		}
		title, message := alerts.Describe(saved, c.Camera.Name, c.Router.Name, behind)
		if c.Kind == cameras.RouterUp {
			var still []string
			for _, s := range c.StillOffline {
				still = append(still, s.Name)
			}
			title, message = alerts.DescribeRouterUp(c.Router.Name, len(c.Cameras), still)
		}
		notify(saved, title, message)
	}
}

// HookQueueSize is how many changes may wait for the event writer before the tracker waits too.
const HookQueueSize = 256

// Queued runs hook on its own goroutine, so saving events (which can mean rewriting a capped file) never holds
// up the camera tracker. handOver passes a change on; run delivers changes until finish is called and everything
// handed over before that has been delivered. Call finish only once the tracker has stopped; a change handed over
// after it is dropped.
func Queued(hook func(cameras.Change)) (handOver func(cameras.Change), run func(), finish func()) {
	queue := make(chan cameras.Change, HookQueueSize)
	var mu sync.Mutex
	closed := false
	handOver = func(c cameras.Change) {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			queue <- c
		}
	}
	run = func() {
		for c := range queue {
			hook(c)
		}
	}
	finish = func() {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			closed = true
			close(queue)
		}
	}
	return handOver, run, finish
}

// Renamed returns hook with every camera in a change given its effective name from names (camera id to name), so
// events and alerts use the names the owner chose.
func Renamed(hook func(cameras.Change), names func() map[string]string) func(cameras.Change) {
	return func(c cameras.Change) {
		n := names()
		fix := func(cam config.Camera) config.Camera {
			if name, ok := n[cam.ID]; ok {
				cam.Name = name
			}
			return cam
		}
		c.Camera = fix(c.Camera)
		c.Cameras = slices.Clone(c.Cameras)
		for i := range c.Cameras {
			c.Cameras[i] = fix(c.Cameras[i])
		}
		c.StillOffline = slices.Clone(c.StillOffline)
		for i := range c.StillOffline {
			c.StillOffline[i] = fix(c.StillOffline[i])
		}
		hook(c)
	}
}
