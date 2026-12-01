package cameras

import (
	"time"

	"argus/internal/config"
)

// States a camera can be in.
const (
	// StateStarting means no search has been completed since the app started, so nothing is decided yet.
	StateStarting = "starting"
	StateLive     = "live"
	StateOffline  = "offline"
	// StateAway is never kept by the tracker. It is what a camera is reported as while this machine is not on the
	// home network: it cannot look at the camera at all, so it says neither live nor offline.
	StateAway = "away"
)

// Status is what the tracker knows about one camera. OfflineSince is when it first missed a round, set only
// while it is offline. LastSeen is the last round it answered in. CheckedAt is the last round that could look
// at all. State is the last decided state: a camera found is live at once; one not found in the first search is
// offline at once, but a camera already live is reported offline (and its event sent) only after MissesBeforeLost
// rounds in a row, and a round that could not look (away from home, or the search failed) changes nothing.
type Status struct {
	ID           string
	State        string
	OfflineSince time.Time
	LastSeen     time.Time
	CheckedAt    time.Time
	AddressKnown bool
}

// Reported returns st as it is told to people. At home that is st unchanged. Away from home the remembered state
// is replaced by StateAway and OfflineSince is cleared, because nothing can be known about the camera right now;
// LastSeen and CheckedAt stay, as they are still true. The tracker's own state is not touched, so the remembered
// state is reported again as soon as this machine is back home.
func (st Status) Reported(home bool) Status {
	if home {
		return st
	}
	st.State = StateAway
	st.OfflineSince = time.Time{}
	return st
}

// statusLocked updates every camera's status from one round of answers taken at now.
func (t *Tracker) statusLocked(found map[string]string, lost []config.Camera, now time.Time) {
	for _, c := range t.cams {
		st := t.status[c.ID]
		st.AddressKnown = c.IP != ""
		if _, ok := found[Key(c)]; ok {
			st.LastSeen = now
			st.State = StateLive
			st.OfflineSince = time.Time{}
			t.firstMiss[c.ID] = time.Time{}
		} else {
			if t.firstMiss[c.ID].IsZero() {
				t.firstMiss[c.ID] = now
			}
			if st.State == "" {
				st.State = StateOffline
				st.OfflineSince = t.firstMiss[c.ID]
			}
		}
		t.status[c.ID] = st
	}
	for _, c := range lost {
		st := t.status[c.ID]
		st.State = StateOffline
		st.OfflineSince = t.firstMiss[c.ID]
		t.status[c.ID] = st
	}
}

// changesLocked logs and returns one change for every camera that went quiet or came back this round.
func (t *Tracker) changesLocked(lost, back []config.Camera) []Change {
	var out []Change
	for _, c := range lost {
		t.opt.Logf("argus: %s is offline", c.Name)
		out = append(out, Change{Kind: WentQuiet, Camera: c})
	}
	for _, c := range back {
		t.opt.Logf("argus: %s is back online", c.Name)
		out = append(out, Change{Kind: CameBack, Camera: c})
	}
	return out
}

// Statuses returns every camera's status, in list order.
func (t *Tracker) Statuses() []Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Status, 0, len(t.cams))
	for _, c := range t.cams {
		st := t.status[c.ID]
		st.ID, st.AddressKnown = c.ID, c.IP != ""
		st.CheckedAt = t.checkedAt
		if st.State == "" {
			st.State = StateStarting
		}
		out = append(out, st)
	}
	return out
}

// Seed starts the tracker from what was already reported before the app restarted: offline maps camera ids to when
// they went offline. Those cameras count as already lost, so the first search reports them back when they answer
// and reports nothing again while they stay away. Call it before the first Update.
func (t *Tracker) Seed(offline map[string]time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.cams {
		since, ok := offline[c.ID]
		if !ok {
			continue
		}
		t.seen.Assume(c.ID)
		t.firstMiss[c.ID] = since
		st := t.status[c.ID]
		st.State, st.OfflineSince = StateOffline, since
		t.status[c.ID] = st
	}
}
