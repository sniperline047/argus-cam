package recorder

import (
	"context"
	"slices"
	"time"
)

// DefaultCloseWait is the longest Close waits for motion changes still to be handed to OnMotion.
const DefaultCloseWait = 5 * time.Second

// Close ends the recorder after Run has returned. A movement whose end never reached OnMotion is ended now, every
// motion change still queued is handed to OnMotion, and the recordings folder is released. It waits at most
// Options.CloseWait for OnMotion, so stopping never hangs on a slow callback; changes not handed over by then are
// lost and said so in the log. Calling it again does nothing more.
func (r *Recorder) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), r.opt.CloseWait)
	defer cancel()
	r.notesMu.Lock()
	first := !r.notesClosed
	if first {
		r.notesClosed = true
		r.endOpenNotes(ctx)
		close(r.notes)
	}
	r.notesMu.Unlock()
	select {
	case <-r.notesDone:
	case <-ctx.Done():
		r.opt.Logf("argus: stopping did not wait any longer for movement changes to be written down; a movement may show as still going on until the app starts again")
	}
	if !first {
		return nil
	}
	if root := r.folder(); root != nil {
		return root.Close()
	}
	return nil
}

// endOpenNotes queues an end, at the present time, for every camera whose last queued motion change was a start.
// It waits for room in the queue until ctx ends. The caller holds r.notesMu.
func (r *Recorder) endOpenNotes(ctx context.Context) {
	var open []string
	for id, started := range r.notesOpen {
		if started {
			open = append(open, id)
		}
	}
	slices.Sort(open)
	at := r.opt.Now()
	for _, id := range open {
		select {
		case r.notes <- motionNote{id, false, at}:
			r.notesOpen[id] = false
		case <-ctx.Done():
			return
		}
	}
}
