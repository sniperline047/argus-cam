package recorder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"argus/internal/config"
)

// cameraLoop is one camera's running loop.
type cameraLoop struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// HoldWait is the longest Hold waits for the running requests to end.
const HoldWait = 8 * time.Second

// startLocked starts camera id's loop. The caller holds r.loopMu and has checked that Run is going.
func (r *Recorder) startLocked(id string) {
	if r.loops[id] != nil || r.running == nil || r.running.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.running)
	l := &cameraLoop{cancel: cancel, done: make(chan struct{})}
	r.loops[id] = l
	go func() {
		defer close(l.done)
		defer cancel()
		r.loop(ctx, id)
	}()
}

// SetCameras replaces the camera list while the recorder runs. A camera that is new starts being recorded as its
// settings ask; a camera no longer listed stops, and SetCameras returns only once its loop has ended, so nothing
// is still writing in its folder. Its recordings stay on the drive until DeleteCamera.
func (r *Recorder) SetCameras(cams []config.Camera) {
	ids := make([]string, 0, len(cams))
	for _, c := range cams {
		ids = append(ids, c.ID)
	}
	r.loopMu.Lock()
	r.ids.Store(&ids)
	var stopped []*cameraLoop
	for id, l := range r.loops {
		if !slices.Contains(ids, id) {
			l.cancel()
			stopped = append(stopped, l)
			delete(r.loops, id)
		}
	}
	for _, id := range ids {
		r.startLocked(id)
	}
	r.loopMu.Unlock()
	for _, l := range stopped {
		<-l.done
	}
}

func (r *Recorder) onHold() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held > 0
}

// rest waits Options.Poll, or less when a hold is released or ctx ends.
func (r *Recorder) rest(ctx context.Context) {
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	t := time.NewTimer(r.opt.Poll)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-idle:
	case <-t.C:
	}
}

// Hold stops every recording and every watch for movement, keeping what was recorded so far as finished files,
// and keeps new ones from starting until the returned function is called. It is used around a change of the video
// engine, so no recording is cut off part-way by the engine going away. It waits at most HoldWait for the running
// requests to end. The returned function may be called more than once.
func (r *Recorder) Hold() (release func()) {
	r.mu.Lock()
	r.held++
	r.mu.Unlock()
	deadline := time.Now().Add(HoldWait)
	for {
		r.Reconsider()
		r.mu.Lock()
		busy := 0
		for _, set := range r.requests {
			busy += len(set)
		}
		r.mu.Unlock()
		if busy == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			r.held--
			var wake chan struct{}
			if r.held == 0 {
				wake, r.idle = r.idle, make(chan struct{})
			}
			r.mu.Unlock()
			if wake != nil {
				close(wake)
			}
		})
	}
}

// UsedBytes is the space camera id's recordings use, as the recorder's own list has it.
func (r *Recorder) UsedBytes(id string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for _, s := range r.index[id] {
		n += s.Bytes
	}
	return n
}

// ErrInUse is returned by DeleteCamera for a camera that is still in the list.
var ErrInUse = errors.New("the camera is still in the list")

// DeleteCamera deletes every recording of camera id, which must no longer be in the list (see SetCameras), and
// returns how many bytes the deleted files held. Only the camera's own folder inside the recordings folder is
// touched: the id must be a single plain folder name, and the folder is reached through the recordings folder
// itself, so neither ".." nor a symbolic link can lead anywhere else. A symbolic link standing in the folder's
// place is removed without being followed.
func (r *Recorder) DeleteCamera(id string) (int64, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return 0, fmt.Errorf("deleting recordings: %q is not a camera", id)
	}
	if slices.Contains(r.cameraIDs(), id) {
		return 0, ErrInUse
	}
	r.mu.Lock()
	delete(r.index, id)
	delete(r.active, id)
	delete(r.failing, id)
	delete(r.failures, id)
	delete(r.lastErr, id)
	delete(r.reported, id)
	delete(r.requests, id)
	delete(r.motion, id)
	delete(r.waits, id)
	r.mu.Unlock()

	root := r.folder()
	if root == nil {
		if _, err := os.Lstat(r.opt.Root); errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		if err := r.openRoot(); err != nil {
			return 0, err
		}
		root = r.folder()
	}
	info, err := root.Lstat(id)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("deleting the recordings of %s: %w", id, err)
	}
	if !info.IsDir() {
		if err := root.Remove(id); err != nil {
			return 0, fmt.Errorf("deleting the recordings of %s: %w", id, err)
		}
		return 0, nil
	}
	var total int64
	_ = fs.WalkDir(root.FS(), id, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	if err := root.RemoveAll(id); err != nil {
		return 0, fmt.Errorf("deleting the recordings of %s: %w", id, err)
	}
	syncDir(r.opt.Root, ".")
	return total, nil
}
