package recorder

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"argus/internal/fmp4"
)

// DefaultOverlap is the least time before a request's end that the next one for the same camera starts. The video
// engine hangs up on a camera the moment its last reader goes, and a new request's video starts at the next
// keyframe, so the overlap must be longer than the wait for that keyframe to keep the camera connection and the
// recording continuous.
const DefaultOverlap = 4 * time.Second

// OverlapMargin is how much longer than a camera's last measured wait for video the overlap is made.
const OverlapMargin = 2 * time.Second

// request is one stream request of a camera, recording or only watching for movement.
type request struct {
	watch   bool
	prev    atomic.Pointer[request]
	cancel  context.CancelFunc
	stopped atomic.Bool
	leaving atomic.Bool

	next     chan struct{}
	nextOnce sync.Once
	got      chan struct{}
	gotOnce  sync.Once
	copied   chan struct{}
	done     chan struct{}
	err      error
}

func newRequest(ctx context.Context, watch bool, prev *request) (*request, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	q := &request{watch: watch, cancel: cancel, next: make(chan struct{}), got: make(chan struct{}),
		copied: make(chan struct{}), done: make(chan struct{})}
	q.prev.Store(prev)
	return q, ctx
}

// handOver asks the camera's loop to start the next request now.
func (q *request) handOver() { q.nextOnce.Do(func() { close(q.next) }) }

// stop ends the request at once; what it was writing is thrown away.
func (q *request) stop() {
	q.stopped.Store(true)
	q.cancel()
}

// leave hands over to a next request and ends this one as soon as that one's video arrives, so the camera stays
// connected through a change between recording and only watching.
func (q *request) leave() {
	q.leaving.Store(true)
	q.handOver()
}

// arrived is called when the request's first video comes in. A predecessor that was only watching, or is leaving,
// is no longer needed then.
func (q *request) arrived() {
	q.gotOnce.Do(func() {
		close(q.got)
		if p := q.prev.Swap(nil); p != nil && (p.watch || p.leaving.Load()) {
			p.stop()
		}
	})
}

// Overlap is how long before the end of a request of the given length the next request for camera id starts:
// Options.Overlap, or the camera's last measured wait for video plus OverlapMargin when that is longer, and never
// more than a quarter of the length.
func (r *Recorder) Overlap(id string, length time.Duration) time.Duration {
	r.mu.Lock()
	wait := r.waits[id]
	r.mu.Unlock()
	return min(max(r.opt.Overlap, wait+OverlapMargin), length/4)
}

// handOverAt starts the next request Overlap before the end of this one. The engine counts a request's length from
// when it was asked for, not from its first video, so the time is counted from asked.
func (r *Recorder) handOverAt(id string, q *request, asked time.Time, length time.Duration) *time.Timer {
	return time.AfterFunc(max(0, length-r.Overlap(id, length)-time.Since(asked)), q.handOver)
}

// videoArrived notes how long camera id took from being asked to sending video.
func (r *Recorder) videoArrived(id string, asked time.Time) {
	r.mu.Lock()
	r.waits[id] = time.Since(asked)
	r.mu.Unlock()
}

// firstVideo passes the stream through and calls found once when its first video fragment starts.
func firstVideo(body io.Reader, found func()) io.Reader {
	return io.TeeReader(body, &fmp4.Spotter{Found: found})
}

// track and untrack keep the camera's running requests, so a settings change can look at them at once.
func (r *Recorder) track(id string, q *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests[id] == nil {
		r.requests[id] = map[*request]bool{}
	}
	r.requests[id][q] = true
}

func (r *Recorder) untrack(id string, q *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.requests[id], q)
}

// check applies the current settings to a running request: a recording no longer wanted hands over to watching
// when movement is still wanted and stops otherwise; a watch hands over when recording is wanted and stops when
// movement no longer is.
func (r *Recorder) check(id string, q *request) {
	rec, _ := r.Wanted(id)
	if !q.watch {
		if rec {
			return
		}
		r.setActive(id, false)
		if r.MotionWanted(id) {
			q.leave()
		} else {
			q.stop()
		}
		return
	}
	switch {
	case rec:
		q.leave()
	case !r.MotionWanted(id):
		q.stop()
	}
}

// watchSettings runs check every two seconds until the request's context ends.
func (r *Recorder) watchSettings(ctx context.Context, id string, q *request, extra func() bool) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.check(id, q)
			if extra != nil && extra() {
				q.stop()
				return
			}
		}
	}
}

// loop runs camera id's requests one after another, each starting Overlap before the previous one ends.
func (r *Recorder) loop(ctx context.Context, id string) {
	defer r.setActive(id, false)
	defer r.flush(id, false)
	defer r.pause(id)
	var prev *request
	finish := func(q *request) {
		<-q.done
		if errors.Is(q.err, errStopped) {
			return
		}
		if q.err != nil {
			r.pause(id)
		}
		if !q.watch {
			r.noteResult(id, q.err)
		}
		if q.err != nil {
			sleep(ctx, r.opt.Retry)
		}
	}
	defer func() {
		if prev != nil {
			prev.stop()
			<-prev.done
		}
	}()
	for ctx.Err() == nil {
		rec, _ := r.Wanted(id)
		watch := r.MotionWanted(id)
		if !rec {
			r.decideStale(id)
			r.clearProblem(id)
		}
		if !rec && !watch {
			if prev != nil {
				prev.stop()
				finish(prev)
				prev = nil
			}
			r.setActive(id, false)
			r.pause(id)
			r.rest(ctx)
			continue
		}
		if !rec {
			r.setActive(id, false)
		}
		q, qctx := newRequest(ctx, !rec, prev)
		var gate <-chan struct{}
		if prev != nil {
			gate = prev.copied
		}
		r.track(id, q)
		go func() {
			defer close(q.done)
			defer r.untrack(id, q)
			defer q.cancel()
			if rec {
				q.err = r.recordOne(qctx, ctx, id, q, gate)
			} else {
				q.err = r.watchOne(qctx, ctx, id, q, gate)
			}
		}()
		select {
		case <-q.next:
		case <-q.done:
		}
		if prev != nil {
			select {
			case <-q.done:
				if prev.watch || prev.leaving.Load() {
					prev.stop()
				}
			default:
			}
			finish(prev)
			q.prev.Store(nil)
		}
		prev = q
		select {
		case <-q.done:
			finish(q)
			prev = nil
		default:
		}
	}
}
