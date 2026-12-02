package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"argus/internal/aside"
)

// States reported by Queue.Status. Waiting means cloud upload is set up but nothing has been sent or tested yet.
const (
	StateOff     = "off"
	StateWaiting = "waiting"
	StateOK      = "ok"
	StateError   = "error"
)

// Item is one file waiting to be uploaded. Path is relative to the recordings folder.
type Item struct {
	Path     string    `json:"path"`
	Key      string    `json:"key"`
	Attempts int       `json:"attempts"`
	NextTry  time.Time `json:"nextTry"`
}

// lastResult is the outcome kept in the status file, so it survives a restart. LastUpload is when a clip last
// reached the cloud: a failure or `cloud test` never moves it, and a file written before it existed has none.
type lastResult struct {
	State      string    `json:"state"`
	Detail     string    `json:"detail"`
	At         time.Time `json:"at"`
	LastUpload time.Time `json:"lastUpload,omitzero"`
}

// StatusFile is the name of the file, beside the queue, that keeps the last upload or test result and the time of
// the last clip upload.
const StatusFile = "cloud-status.json"

// Queue keeps files to upload in a private JSON file so they survive a restart, and uploads them in the
// background with growing waits between tries (1 minute, doubling, at most an hour). Files are read only through
// the recordings folder itself: a queue entry can never make the app upload anything outside it.
type Queue struct {
	path       string
	recordings string
	uploader   Uploader
	logf       func(format string, args ...any)
	now        func() time.Time

	mu            sync.Mutex
	items         []Item
	state         string
	detail        string
	lastUpload    time.Time
	statusUnsaved bool
	warnings      []string
	wake          chan struct{}
}

// OpenQueue is OpenQueueIn with the queue's own folder as the recordings folder.
func OpenQueue(path string, uploader Uploader, logf func(format string, args ...any)) (*Queue, error) {
	return OpenQueueIn(path, filepath.Dir(path), uploader, logf)
}

// OpenQueueIn loads the queue at path for files in recordings. With uploader nil, cloud upload is off: nothing is
// queued or sent. Entries naming a file outside recordings are dropped with a log line.
func OpenQueueIn(path, recordings string, uploader Uploader, logf func(format string, args ...any)) (*Queue, error) {
	q := &Queue{path: path, recordings: recordings, uploader: uploader, logf: logf, now: time.Now, state: StateOff,
		wake: make(chan struct{}, 1)}
	if uploader != nil {
		q.state = StateWaiting
		if data, err := os.ReadFile(q.statusPath()); err == nil {
			var r lastResult
			if json.Unmarshal(data, &r) == nil && (r.State == StateOK || r.State == StateError) {
				q.state, q.detail, q.lastUpload = r.State, plainOnly(r.Detail), r.LastUpload.UTC()
			}
		}
	}
	removeLeftovers(filepath.Dir(path), logf)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("reading the upload queue: %w", err)
	default:
		var items []Item
		if err := json.Unmarshal(data, &items); err != nil {
			kept, aerr := aside.Move(path)
			if aerr != nil {
				return nil, aerr
			}
			msg := fmt.Sprintf("the upload queue could not be read; it was kept as %s and a new one started", filepath.Base(kept))
			q.warnings = append(q.warnings, msg)
			logf("argus: %s", msg)
		}
		for _, it := range items {
			rel, ok := q.relative(it.Path)
			if !ok {
				logf("argus: a queued upload named a file outside the recordings and was dropped: %s", it.Key)
				continue
			}
			it.Path, it.NextTry = rel, it.NextTry.UTC()
			q.items = append(q.items, it)
		}
	}
	return q, nil
}

// removeLeftovers deletes half-written queue and status files that a crash or power cut left in dir.
func removeLeftovers(dir string, logf func(format string, args ...any)) {
	left, _ := filepath.Glob(filepath.Join(dir, ".queue-*"))
	n := 0
	for _, p := range left {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() && os.Remove(p) == nil {
			n++
		}
	}
	if n > 0 {
		logf("argus: removed %d half-saved copies of the upload list left by an earlier stop", n)
	}
}

func (q *Queue) statusPath() string { return filepath.Join(filepath.Dir(q.path), StatusFile) }

// SaveResult records the outcome of `cloud test` in the status file beside a queue at queuePath. A test is not a
// clip, so the time of the last clip upload already in the file is kept as it is.
func SaveResult(queuePath string, err error) error {
	path := filepath.Join(filepath.Dir(queuePath), StatusFile)
	var kept lastResult
	if data, readErr := os.ReadFile(path); readErr == nil {
		_ = json.Unmarshal(data, &kept)
	}
	r := lastResult{State: StateOK, At: time.Now().UTC().Truncate(time.Second), LastUpload: kept.LastUpload}
	if err != nil {
		r.State, r.Detail = StateError, plainOf(err)
	}
	data, _ := json.Marshal(r)
	return writeFile(path, data)
}

func plainOf(err error) string {
	plain, _ := Explain(err)
	return plain
}

// plainOnly keeps a saved detail only if it is one of the known sentences.
func plainOnly(s string) string {
	switch s {
	case Unreachable, SignInRefused, BucketNotFound, ServiceProblem, FileProblem:
		return s
	}
	return ""
}

// relative turns path into a clean path relative to the recordings folder, refusing anything that leaves it.
func (q *Queue) relative(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(q.recordings, path)
		if err != nil {
			return "", false
		}
		path = rel
	}
	path = filepath.Clean(path)
	if path == "." || strings.HasPrefix(path, "..") || filepath.IsAbs(path) || filepath.Ext(path) != ".mp4" {
		return "", false
	}
	return path, true
}

// Status returns off, waiting, ok or error, and for error one of the plain sentences of this package.
func (q *Queue) Status() (state, detail string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.state, q.detail
}

// Warnings lists problems found when opening, in plain words.
func (q *Queue) Warnings() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.warnings...)
}

// LastUpload reports when a clip last reached the cloud, kept across restarts; the zero time when none is known.
// A failed upload or `cloud test` does not move it.
func (q *Queue) LastUpload() time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.lastUpload
}

// Len reports how many files wait.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// Add queues the file at path, which must be inside the recordings folder, for upload under key. It does nothing
// while cloud upload is off.
func (q *Queue) Add(path, key string) error {
	if q.uploader == nil {
		return nil
	}
	rel, ok := q.relative(path)
	if !ok {
		return fmt.Errorf("cloud: only recordings can be uploaded, not %s", key)
	}
	q.mu.Lock()
	q.items = append(q.items, Item{Path: rel, Key: key, NextTry: q.now().UTC()})
	err := q.saveLocked()
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return err
}

// DropCamera takes every waiting file of camera id out of the queue, for when the camera and its recordings are
// removed, and returns how many there were.
func (q *Queue) DropCamera(id string) (int, error) {
	if id == "" {
		return 0, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	before := len(q.items)
	q.items = slices.DeleteFunc(q.items, func(it Item) bool {
		first, _, _ := strings.Cut(filepath.ToSlash(it.Path), "/")
		return first == id
	})
	n := before - len(q.items)
	if n == 0 {
		return 0, nil
	}
	return n, q.saveLocked()
}

// Run uploads waiting files until ctx ends.
func (q *Queue) Run(ctx context.Context) {
	if q.uploader == nil {
		return
	}
	for {
		q.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case <-time.After(30 * time.Second):
		}
	}
}

// open opens rel through the recordings folder, so neither ".." nor a symbolic link can lead outside it.
func (q *Queue) open(rel string) (*os.File, error) {
	root, err := os.OpenRoot(q.recordings)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return root.Open(rel)
}

// Step tries every file whose time has come, once. An upload cut short by shutdown is not counted as a try. The
// queue is saved once at the end, and with it the time of the last upload when a clip went up.
func (q *Queue) Step(ctx context.Context) {
	changed := false
	defer func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if changed {
			_ = q.saveLocked()
		}
		if q.statusUnsaved {
			q.saveStatusLocked()
		}
	}()
	q.mu.Lock()
	var due []Item
	now := q.now()
	for _, it := range q.items {
		if !it.NextTry.After(now) {
			due = append(due, it)
		}
	}
	q.mu.Unlock()
	for _, it := range due {
		if ctx.Err() != nil {
			return
		}
		var err error
		f, openErr := q.open(it.Path)
		if openErr != nil {
			err = openErr
		} else {
			err = q.uploader.Upload(ctx, it.Key, f)
			f.Close()
		}
		if ctx.Err() != nil {
			return
		}
		q.mu.Lock()
		for i := range q.items {
			if q.items[i].Key != it.Key || q.items[i].Path != it.Path {
				continue
			}
			switch {
			case err == nil:
				q.items = append(q.items[:i], q.items[i+1:]...)
				q.setResultLocked(nil)
			case openErr != nil && (errors.Is(openErr, fs.ErrNotExist) || isOutside(openErr)):
				q.items = append(q.items[:i], q.items[i+1:]...)
				q.logf("argus: a recording waiting for upload is no longer there and was dropped: %s", it.Key)
			default:
				if openErr != nil {
					err = &Failure{Plain: FileProblem, Cause: plainFileError(openErr).Error()}
				}
				q.items[i].Attempts++
				wait := time.Minute << min(q.items[i].Attempts-1, 6)
				q.items[i].NextTry = q.now().UTC().Add(min(wait, time.Hour))
				q.setResultLocked(err)
				said, cause := ExplainForLog(err)
				q.logf("argus: upload of %s failed, will try again: %s (%s)", it.Key, said, cause)
			}
			changed = true
			break
		}
		q.mu.Unlock()
	}
}

func isOutside(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && strings.Contains(pe.Err.Error(), "escapes")
}

// setResultLocked takes in the outcome of one clip upload. A change of state is saved at once; a further success
// only moves the time of the last upload, which Step saves at the end of its pass.
func (q *Queue) setResultLocked(err error) {
	state, detail := StateOK, ""
	if err != nil {
		state, detail = StateError, plainOf(err)
	} else {
		q.lastUpload = q.now().UTC().Truncate(time.Second)
		q.statusUnsaved = true
	}
	if state != q.state || detail != q.detail {
		q.state, q.detail = state, detail
		q.saveStatusLocked()
	}
}

func (q *Queue) saveStatusLocked() {
	q.statusUnsaved = false
	data, _ := json.Marshal(lastResult{State: q.state, Detail: q.detail, At: q.now().UTC().Truncate(time.Second), LastUpload: q.lastUpload})
	_ = writeFile(q.statusPath(), data)
}

func (q *Queue) saveLocked() error {
	data, err := json.MarshalIndent(q.items, "", "  ")
	if err != nil {
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	return writeFile(q.path, data)
}

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".queue-*")
	if err != nil {
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("saving the upload queue: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}
