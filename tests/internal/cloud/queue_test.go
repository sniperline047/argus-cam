package cloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/cloud"
	"argus/internal/config"
)

const accessKey = "ACCESS-KEY-AKID-4242"

type recording struct {
	mu    sync.Mutex
	tried []string
	fail  error
	gate  chan struct{}
	start chan struct{}
}

func (r *recording) Upload(_ context.Context, key string, f *os.File) error {
	path := f.Name()
	if r.start != nil {
		select {
		case r.start <- struct{}{}:
		default:
		}
	}
	if r.gate != nil {
		<-r.gate
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tried = append(r.tried, key+"="+path)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return r.fail
}

func (r *recording) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.tried...)
}

type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logLines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func clipFile(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("fake video "+name), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readItems(t *testing.T, path string) []cloud.Item {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var items []cloud.Item
	if err := json.Unmarshal(data, &items); err != nil {
		t.Fatalf("queue file is not readable: %v", err)
	}
	return items
}

func writeItems(t *testing.T, path string, items []cloud.Item) {
	t.Helper()
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestQueueKeepsOrderAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	up := &recording{fail: errors.New("not yet")}
	q, err := cloud.OpenQueue(qpath, up, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range 5 {
		key := fmt.Sprintf("cam1/2026-11-30/04%02d00.mp4", i)
		p := clipFile(t, dir, fmt.Sprintf("rec/%d.mp4", i))
		if err := q.Add(p, key); err != nil {
			t.Fatal(err)
		}
		want = append(want, key+"="+p)
	}
	items := readItems(t, qpath)
	if len(items) != 5 || items[0].Key != "cam1/2026-11-30/040000.mp4" || items[4].Key != "cam1/2026-11-30/040400.mp4" {
		t.Fatalf("queue file = %+v", items)
	}

	up2 := &recording{}
	again, err := cloud.OpenQueue(qpath, up2, (&logLines{}).logf)
	if err != nil || again.Len() != 5 {
		t.Fatalf("after reopening: len %d, %v", again.Len(), err)
	}
	again.Step(context.Background())
	if got := up2.list(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("upload order = %v, want the order they were added", got)
	}
	if again.Len() != 0 || len(readItems(t, qpath)) != 0 {
		t.Error("uploaded files are still in the queue")
	}
	if st, detail := again.Status(); st != cloud.StateOK || detail != "" {
		t.Errorf("status after uploading everything = %s %q", st, detail)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".queue-") {
			t.Errorf("a temporary file was left: %s", e.Name())
		}
	}
}

func TestQueueBackoffDoublesToAnHour(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	p := clipFile(t, dir, "clip.mp4")
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour, time.Hour}
	for attempt, wait := range want {
		writeItems(t, qpath, []cloud.Item{{Path: p, Key: "k", Attempts: attempt, NextTry: time.Now().Add(-time.Second)}})
		q, err := cloud.OpenQueue(qpath, &recording{fail: errors.New("refused")}, (&logLines{}).logf)
		if err != nil {
			t.Fatal(err)
		}
		before := time.Now()
		q.Step(context.Background())
		items := readItems(t, qpath)
		if len(items) != 1 || items[0].Attempts != attempt+1 {
			t.Fatalf("after try %d: %+v", attempt+1, items)
		}
		gap := items[0].NextTry.Sub(before)
		if gap < wait-time.Second || gap > wait+5*time.Second {
			t.Errorf("after %d failed tries the wait is %s, want %s", attempt+1, gap.Round(time.Second), wait)
		}
	}
	writeItems(t, qpath, []cloud.Item{{Path: p, Key: "k", Attempts: 500, NextTry: time.Now().Add(-time.Second)}})
	q, _ := cloud.OpenQueue(qpath, &recording{fail: errors.New("refused")}, (&logLines{}).logf)
	q.Step(context.Background())
	if gap := time.Until(readItems(t, qpath)[0].NextTry); gap > time.Hour+time.Minute || gap < 58*time.Minute {
		t.Errorf("after 500 tries the wait is %s, want an hour", gap.Round(time.Second))
	}
}

func TestQueueOnlyTriesWhatIsDue(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	due := clipFile(t, dir, "due.mp4")
	later := clipFile(t, dir, "later.mp4")
	writeItems(t, qpath, []cloud.Item{
		{Path: later, Key: "later", Attempts: 3, NextTry: time.Now().Add(time.Hour)},
		{Path: due, Key: "due", Attempts: 1, NextTry: time.Now().Add(-time.Minute)},
	})
	up := &recording{}
	q, err := cloud.OpenQueue(qpath, up, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	q.Step(context.Background())
	if got := up.list(); len(got) != 1 || !strings.HasPrefix(got[0], "due=") {
		t.Errorf("tried %v, want only the file that is due", got)
	}
	if items := readItems(t, qpath); len(items) != 1 || items[0].Key != "later" || items[0].Attempts != 3 {
		t.Errorf("queue after the step = %+v", items)
	}
}

func TestDamagedQueueIsKeptAsideUntouched(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	body := `[{"path":"/x","key":"k"`
	if err := os.WriteFile(qpath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	log := &logLines{}
	q, err := cloud.OpenQueue(qpath, &recording{}, log.logf)
	if err != nil || q.Len() != 0 {
		t.Fatalf("a damaged queue: len %d, %v", q.Len(), err)
	}
	aside, _ := filepath.Glob(qpath + ".damaged-*")
	if len(aside) != 1 {
		t.Fatalf("kept aside: %v", aside)
	}
	if data, _ := os.ReadFile(aside[0]); string(data) != body {
		t.Errorf("the kept copy was changed: %q", data)
	}
	if info, _ := os.Stat(aside[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("the kept copy has mode %o", info.Mode().Perm())
	}
	if strings.Contains(log.all(), dir) || !strings.Contains(log.all(), filepath.Base(aside[0])) {
		t.Errorf("log line = %q, want the kept file named without its folder", log.all())
	}
	if _, err := os.Stat(qpath); !os.IsNotExist(err) {
		t.Error("the damaged file is still in place")
	}
	if err := q.Add(clipFile(t, dir, "a.mp4"), "a"); err != nil || len(readItems(t, qpath)) != 1 {
		t.Errorf("a fresh queue could not be saved: %v", err)
	}
	if _, err := cloud.OpenQueue(filepath.Join(dir, "is-a-folder"), &recording{}, log.logf); err != nil {
		t.Errorf("a missing queue file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := cloud.OpenQueue(filepath.Join(dir, "folder.json"), &recording{}, log.logf); err == nil {
		t.Error("a folder in place of the queue file was accepted")
	}
}

func TestQueueNeverUploadsFilesOutsideTheRecordings(t *testing.T) {
	dir := t.TempDir()
	outside := clipFile(t, t.TempDir(), "id_rsa")
	qpath := filepath.Join(dir, "queue.json")
	writeItems(t, qpath, []cloud.Item{
		{Path: outside, Key: "stolen", NextTry: time.Now().Add(-time.Minute)},
		{Path: filepath.Join(dir, "recordings", "..", "..", "etc", "passwd"), Key: "passwd", NextTry: time.Now().Add(-time.Minute)},
	})
	up := &recording{}
	q, _ := cloud.OpenQueue(qpath, up, (&logLines{}).logf)
	q.Step(context.Background())
	if got := up.list(); len(got) != 0 {
		t.Errorf("files outside the recordings folder were uploaded: %v", got)
	}
}

func TestManyAddsWhileUploading(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	up := &recording{gate: make(chan struct{}), start: make(chan struct{}, 1)}
	q, err := cloud.OpenQueue(qpath, up, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add(clipFile(t, dir, "first.mp4"), "first"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan struct{})
	go func() { defer close(ran); q.Run(ctx) }()
	<-up.start
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := q.Add(clipFile(t, dir, fmt.Sprintf("more/%d.mp4", i)), fmt.Sprintf("more-%d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(readItems(t, qpath)); n != 41 {
		t.Errorf("queue file holds %d entries while one upload is running, want 41", n)
	}
	close(up.gate)
	deadline := time.Now().Add(5 * time.Second)
	for q.Len() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d files still waiting", q.Len())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-ran
	seen := map[string]bool{}
	for _, k := range up.list() {
		if seen[k] {
			t.Errorf("uploaded twice: %s", k)
		}
		seen[k] = true
	}
	if len(seen) != 41 {
		t.Errorf("%d distinct uploads, want 41", len(seen))
	}
	if n := len(readItems(t, qpath)); n != 0 {
		t.Errorf("queue file still holds %d entries", n)
	}
}

func TestQueueWithAStorageServiceKeepsSecretsOut(t *testing.T) {
	answers := map[string]http.HandlerFunc{
		"refused": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte("<Error><Code>InvalidAccessKeyId</Code><Message>" + accessKey + " " + testSecret + "</Message></Error>"))
		},
		"broken": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte("<Error><Code>InternalError</Code></Error>"))
		},
		"slow": func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere"+r.URL.Path, http.StatusTemporaryRedirect)
		},
		"moved": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/"+r.URL.Path, http.StatusMovedPermanently)
		},
	}
	for name, h := range answers {
		srv := httptest.NewServer(h)
		s3, err := cloud.NewS3(config.Cloud{Endpoint: srv.URL, Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: testSecret})
		if err != nil {
			t.Fatal(err)
		}
		s3.Client = &http.Client{Timeout: 200 * time.Millisecond}
		dir := t.TempDir()
		qpath := filepath.Join(dir, "queue.json")
		log := &logLines{}
		q, err := cloud.OpenQueue(qpath, s3, log.logf)
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Add(clipFile(t, dir, "rec/cam1/040000.mp4"), "cam1/2026-11-30/040000.mp4"); err != nil {
			t.Fatal(err)
		}
		q.Step(context.Background())
		st, detail := q.Status()
		if st != cloud.StateError || q.Len() != 1 {
			t.Errorf("%s: state %s, %d waiting; want an error and the file kept", name, st, q.Len())
		}
		data, _ := os.ReadFile(qpath)
		for where, text := range map[string]string{"status": detail, "log": log.all(), "queue file": string(data)} {
			for _, secret := range []string{testSecret, accessKey} {
				if strings.Contains(text, secret) {
					t.Errorf("%s: the %s shows a key: %s", name, where, text)
				}
			}
		}
		if strings.Contains(detail, srv.URL) {
			t.Errorf("%s: status detail shows the storage address: %s", name, detail)
		}
		srv.Close()
	}

	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ok.Close()
	s3, _ := cloud.NewS3(config.Cloud{Endpoint: ok.URL, Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: testSecret})
	dir := t.TempDir()
	q, _ := cloud.OpenQueue(filepath.Join(dir, "queue.json"), s3, (&logLines{}).logf)
	_ = q.Add(clipFile(t, dir, "a.mp4"), "a.mp4")
	q.Step(context.Background())
	if st, _ := q.Status(); st != cloud.StateOK || q.Len() != 0 {
		t.Errorf("a 200 answer: state %s, %d waiting", st, q.Len())
	}
}

func TestQueueStatusHoldsNoFilePath(t *testing.T) {
	dir := t.TempDir()
	p := clipFile(t, dir, "rec/cam1/2026-11-30/040000.mp4")
	if err := os.Chmod(p, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	s3, _ := cloud.NewS3(config.Cloud{Endpoint: "http://127.0.0.1:1", Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: testSecret})
	logs := &logLines{}
	q, err := cloud.OpenQueue(filepath.Join(dir, "queue.json"), s3, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add(p, "cam1/2026-11-30/040000.mp4"); err != nil {
		t.Fatalf("queueing an unreadable recording: %v", err)
	}
	q.Step(context.Background())
	state, detail := q.Status()
	if state != cloud.StateError || detail != cloud.FileProblem {
		t.Errorf("status = %q %q, want %q %q", state, detail, cloud.StateError, cloud.FileProblem)
	}
	if strings.Contains(detail, dir) {
		t.Errorf("status detail shows a file system path: %s", detail)
	}
	if q.Len() != 1 {
		t.Errorf("%d files wait, want the unreadable one kept for another try", q.Len())
	}
	if l := logs.all(); !strings.Contains(l, "will try again") || !strings.Contains(l, cloud.FileProblem) {
		t.Errorf("log does not say the upload failed and will be tried again: %q", l)
	}
}

func TestAPassSavesOnceAndTheStatusOnlyOnChange(t *testing.T) {
	dir := t.TempDir()
	queue := filepath.Join(dir, "queue.json")
	status := filepath.Join(dir, cloud.StatusFile)
	up := &recording{}
	q, err := cloud.OpenQueue(queue, up, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := q.Add(clipFile(t, dir, fmt.Sprintf("rec/cam1/2026-11-30/04%02d00.mp4", i)), fmt.Sprintf("cam1/%d.mp4", i)); err != nil {
			t.Fatal(err)
		}
	}
	q.Step(context.Background())
	if len(up.list()) != 3 || q.Len() != 0 || len(readItems(t, queue)) != 0 {
		t.Fatalf("after one pass: %d tried, %d waiting, saved %v", len(up.list()), q.Len(), readItems(t, queue))
	}
	if state, _ := q.Status(); state != cloud.StateOK {
		t.Fatalf("state %q after three uploads", state)
	}
	if err := os.Remove(status); err != nil {
		t.Fatalf("no status file after the first success: %v", err)
	}
	if err := q.Add(clipFile(t, dir, "rec/cam1/2026-11-30/050000.mp4"), "cam1/5.mp4"); err != nil {
		t.Fatal(err)
	}
	q.Step(context.Background())
	if _, err := os.Stat(status); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("another success rewrote the status file although nothing changed (%v)", err)
	}
	up.fail = errors.New("refused")
	if err := q.Add(clipFile(t, dir, "rec/cam1/2026-11-30/060000.mp4"), "cam1/6.mp4"); err != nil {
		t.Fatal(err)
	}
	q.Step(context.Background())
	if _, err := os.Stat(status); err != nil {
		t.Errorf("a failure after successes did not save the status: %v", err)
	}
	if items := readItems(t, queue); len(items) != 1 || items[0].Attempts != 1 {
		t.Errorf("after a failed try the saved queue is %+v, want the one file with one attempt", items)
	}
}

func TestHalfSavedQueueCopiesAreRemovedOnOpen(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".queue-123", ".queue-abc"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("[{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(dir, "queue-notes.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &logLines{}
	if _, err := cloud.OpenQueue(filepath.Join(dir, "queue.json"), &recording{}, logs.logf); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".queue-*"))
	if len(left) != 0 {
		t.Errorf("half-saved copies left: %v", left)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("another file in the folder was removed: %v", err)
	}
	if !strings.Contains(logs.all(), "removed 2 half-saved copies") {
		t.Errorf("log: %q", logs.all())
	}
}

func TestDropCameraTakesOnlyThatCamerasFilesOutOfTheQueue(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "queue.json")
	q, err := cloud.OpenQueue(qpath, &recording{fail: errors.New("not yet")}, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"cam2/2026-12-01/a.mp4", "cam1/2026-12-01/a.mp4", "cam2/2026-11-30/b.mp4", "cam22/2026-12-01/a.mp4", "cam2.mp4"} {
		if err := q.Add(clipFile(t, dir, rel), rel); err != nil {
			t.Fatal(err)
		}
	}
	for _, none := range []string{"", "cam9", "cam", "2026-12-01", "cam2/2026-12-01", ".."} {
		if n, err := q.DropCamera(none); n != 0 || err != nil {
			t.Errorf("dropping %q: %d, %v; want nothing dropped", none, n, err)
		}
	}
	if q.Len() != 5 {
		t.Fatalf("%d files wait, want all 5 still", q.Len())
	}
	n, err := q.DropCamera("cam2")
	if n != 2 || err != nil {
		t.Fatalf("dropped %d, %v; want the camera's 2 files", n, err)
	}
	var left []string
	for _, it := range readItems(t, qpath) {
		left = append(left, it.Key)
	}
	want := []string{"cam1/2026-12-01/a.mp4", "cam22/2026-12-01/a.mp4", "cam2.mp4"}
	if strings.Join(left, " ") != strings.Join(want, " ") {
		t.Errorf("the saved queue holds %v, want %v", left, want)
	}
	again, err := cloud.OpenQueue(qpath, &recording{}, (&logLines{}).logf)
	if err != nil || again.Len() != 3 {
		t.Errorf("after reopening: %d files wait, %v", again.Len(), err)
	}

	off, err := cloud.OpenQueue(filepath.Join(dir, "off.json"), nil, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := off.DropCamera("cam1"); n != 0 || err != nil {
		t.Errorf("with cloud upload off: %d, %v", n, err)
	}
}
