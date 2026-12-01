package app

import (
	"sync"
	"time"

	"argus/internal/alerts"
	"argus/internal/events"
)

// MotionRecorder returns the recorder's OnMotion hook. A start becomes a motion event in store and, when the
// settings want it, an alert through notify; the end that follows records when that event finished. An end with no
// open event for its camera is ignored. name gives a camera's name for the event and the alert.
func MotionRecorder(store *events.Store, name func(cameraID string) string, notify Notify, logf func(format string, args ...any)) func(cameraID string, started bool, at time.Time) {
	var mu sync.Mutex
	open := map[string]uint64{}
	return func(id string, started bool, at time.Time) {
		mu.Lock()
		defer mu.Unlock()
		if !started {
			if evID, ok := open[id]; ok {
				delete(open, id)
				if err := store.SetEnd(evID, at); err != nil {
					logf("argus: %v", err)
				}
			}
			return
		}
		who := name(id)
		saved, err := store.Add(events.Event{Time: at, Kind: events.Motion, Camera: id, Detail: who + " saw motion"})
		if err != nil {
			logf("argus: %v", err)
			saved = events.Event{Time: at, Kind: events.Motion, Camera: id}
		} else {
			open[id] = saved.ID
		}
		title, message := alerts.Describe(saved, who, "", nil)
		notify(saved, title, message)
	}
}
