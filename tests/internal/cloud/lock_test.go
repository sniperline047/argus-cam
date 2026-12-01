package cloud_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"argus/internal/cloud"
	"argus/internal/config"
	"argus/internal/lockbox"
)

const lockSecret = "SECRET-KEY-lock-tests-31337"

// put is one request the fake storage service received.
type put struct {
	method, path, contentType, declaredHash string
	length                                  int64
	body                                    []byte
}

// fakeS3 is a storage service that keeps everything sent to it and answers with status (200 when zero).
type fakeS3 struct {
	mu     sync.Mutex
	puts   []put
	status []int
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.puts = append(f.puts, put{r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("X-Amz-Content-Sha256"), r.ContentLength, body})
	status := 0
	if len(f.status) > 0 {
		status, f.status = f.status[0], f.status[1:]
	}
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
	}
}

func (f *fakeS3) got() []put {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]put(nil), f.puts...)
}

// video makes n bytes with a line of readable words every 4096 bytes, so plain video is easy to spot in a request.
func video(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i * 131 >> 3)
	}
	for at := 0; at+len(videoMarker) <= n; at += 4096 {
		copy(out[at:], videoMarker)
	}
	return out
}

const videoMarker = "PLAIN-VIDEO-FROM-THE-PATIO-CAMERA"

func holdsPlainVideo(body, plain []byte) bool {
	if bytes.Contains(body, []byte(videoMarker)) || bytes.Contains(body, []byte("ftyp")) {
		return true
	}
	for at := 0; at+48 <= len(plain); at += 1009 {
		if bytes.Contains(body, plain[at:at+48]) {
			return true
		}
	}
	return false
}

type lockRig struct {
	s3         *fakeS3
	queue      *cloud.Queue
	recordings string
	state      string
	logs       *logLines
	key        lockbox.PrivateKey
}

// newLockRig builds a queue over the uploader the settings ask for, pointed at a fake storage service. change may
// alter the cloud settings, which start with a locking key.
func newLockRig(t *testing.T, change func(*config.Cloud)) *lockRig {
	t.Helper()
	r := &lockRig{s3: &fakeS3{}, logs: &logLines{}, state: t.TempDir()}
	srv := httptest.NewServer(r.s3)
	t.Cleanup(srv.Close)
	key, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	r.key = key
	c := config.Cloud{Endpoint: srv.URL, Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: lockSecret, LockKey: key.Public()}
	if change != nil {
		change(&c)
	}
	up, err := cloud.NewUploader(c, r.state)
	if err != nil {
		t.Fatal(err)
	}
	r.recordings = filepath.Join(r.state, "recordings")
	r.queue, err = cloud.OpenQueueIn(filepath.Join(r.state, "cloud-queue.json"), r.recordings, up, r.logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *lockRig) add(t *testing.T, key string, content []byte) {
	t.Helper()
	path := filepath.Join(r.recordings, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.queue.Add(path, key); err != nil {
		t.Fatal(err)
	}
}

func (r *lockRig) leftovers(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(r.state)
	if err != nil {
		t.Fatal(err)
	}
	var odd []string
	for _, e := range entries {
		if n := e.Name(); n != "recordings" && n != "cloud-queue.json" && n != cloud.StatusFile {
			odd = append(odd, n)
		}
	}
	return odd
}

func TestTheUploadQueueSendsLockedClipsNeverPlainOnes(t *testing.T) {
	r := newLockRig(t, nil)
	clips := map[string][]byte{
		"cam1/2026-12-01/20261201T093000.250Z-58750ms.mp4": video(3*lockbox.ChunkSize + 4321),
		"cam2/2026-12-01/20261201T093100.000Z-60000ms.mp4": video(700),
		"cam2/2026-12-01/20261201T093200.000Z-1ms.mp4":     {},
	}
	for key, content := range clips {
		r.add(t, key, content)
	}
	r.queue.Step(context.Background())

	if st, detail := r.queue.Status(); st != cloud.StateOK || r.queue.Len() != 0 {
		t.Fatalf("state %s (%s), %d still waiting; log: %s", st, detail, r.queue.Len(), r.logs.all())
	}
	got := r.s3.got()
	if len(got) != len(clips) {
		t.Fatalf("%d requests reached the storage service, want %d", len(got), len(clips))
	}
	for _, p := range got {
		key, isLocked := strings.CutSuffix(strings.TrimPrefix(p.path, "/home-videos/"), lockbox.Suffix)
		plain, known := clips[key]
		if p.method != http.MethodPut || !isLocked || !known {
			t.Errorf("unexpected request %s %s; every clip must go up under its name plus %s", p.method, p.path, lockbox.Suffix)
			continue
		}
		if holdsPlainVideo(p.body, plain) {
			t.Fatalf("%s: plain video left the hub", p.path)
		}
		if !bytes.HasPrefix(p.body, []byte(lockbox.Magic)) {
			t.Errorf("%s: the upload does not start with the locked-file mark", p.path)
		}
		if want := lockbox.LockedSize(int64(len(plain)), key); p.length != want || int64(len(p.body)) != want {
			t.Errorf("%s: sent %d bytes, declared %d, want %d", p.path, len(p.body), p.length, want)
		}
		if sum := sha256.Sum256(p.body); p.declaredHash != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: the request was signed for other bytes than the ones sent", p.path)
		}
		if p.contentType != "application/octet-stream" {
			t.Errorf("%s: declared as %q; a locked clip is not a playable video", p.path, p.contentType)
		}
		var back bytes.Buffer
		name, err := lockbox.Unlock(&back, bytes.NewReader(p.body), r.key)
		if err != nil || name != key || !bytes.Equal(back.Bytes(), plain) {
			t.Errorf("%s: the owner's key does not give the clip back (name %q): %v", p.path, name, err)
		}
	}
	if odd := r.leftovers(t); len(odd) != 0 {
		t.Errorf("files left in the state folder after uploading: %v", odd)
	}
	for key, plain := range clips {
		kept, err := os.ReadFile(filepath.Join(r.recordings, filepath.FromSlash(key)))
		if err != nil || !bytes.Equal(kept, plain) {
			t.Errorf("%s: the recording on the hub was changed by uploading it: %v", key, err)
		}
	}
}

func TestEveryTryOfAFailedUploadIsLockedAfresh(t *testing.T) {
	r := newLockRig(t, nil)
	r.s3.status = []int{500}
	plain := video(lockbox.ChunkSize + 99)
	r.add(t, "cam1/2026-12-01/a.mp4", plain)
	r.queue.Step(context.Background())
	if st, _ := r.queue.Status(); st != cloud.StateError || r.queue.Len() != 1 {
		t.Fatalf("after a refused upload: state %s, %d waiting", st, r.queue.Len())
	}
	if odd := r.leftovers(t); len(odd) != 0 {
		t.Errorf("files left in the state folder after a failed upload: %v", odd)
	}
	up := cloud.Locking(sendTo{r}, r.key.Public(), r.state)
	f, err := os.Open(filepath.Join(r.recordings, "cam1", "2026-12-01", "a.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := up.Upload(context.Background(), "cam1/2026-12-01/a.mp4", f); err != nil {
		t.Fatal(err)
	}
	got := r.s3.got()
	if len(got) != 2 {
		t.Fatalf("%d requests, want the failed one and the second try", len(got))
	}
	if bytes.Equal(got[0].body, got[1].body) {
		t.Error("the second try sent the very same bytes; each locked copy must be made afresh")
	}
	for i, p := range got {
		if holdsPlainVideo(p.body, plain) {
			t.Fatalf("try %d: plain video left the hub", i+1)
		}
		var back bytes.Buffer
		if _, err := lockbox.Unlock(&back, bytes.NewReader(p.body), r.key); err != nil || !bytes.Equal(back.Bytes(), plain) {
			t.Errorf("try %d does not unlock to the clip: %v", i+1, err)
		}
	}
	if text := r.logs.all(); strings.Contains(text, lockSecret) || strings.Contains(text, r.state) {
		t.Errorf("the log shows a key or a path: %s", text)
	}
}

// sendTo is an uploader that files what it is given with the rig's fake storage service, for a second try that
// does not have to wait out the queue's pause after a failure.
type sendTo struct{ r *lockRig }

func (s sendTo) Upload(ctx context.Context, key string, f *os.File) error {
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	s.r.s3.mu.Lock()
	defer s.r.s3.mu.Unlock()
	s.r.s3.puts = append(s.r.s3.puts, put{http.MethodPut, "/home-videos/" + key, cloud.ContentType(key), "", int64(len(data)), data})
	return nil
}

func TestPlainUploadsOnlyWhenTheOwnerSaidSo(t *testing.T) {
	r := newLockRig(t, func(c *config.Cloud) { c.LockKey, c.Unlocked = lockbox.PublicKey{}, true })
	plain := video(5000)
	r.add(t, "cam1/2026-12-01/a.mp4", plain)
	r.queue.Step(context.Background())
	got := r.s3.got()
	if len(got) != 1 || got[0].path != "/home-videos/cam1/2026-12-01/a.mp4" || !bytes.Equal(got[0].body, plain) || got[0].contentType != "video/mp4" {
		t.Fatalf("with CLOUD_ENCRYPT=off the clip should go up as it is, under its own name: %d requests", len(got))
	}

	both := newLockRig(t, func(c *config.Cloud) { c.Unlocked = true })
	both.add(t, "cam1/2026-12-01/a.mp4", plain)
	both.queue.Step(context.Background())
	got = both.s3.got()
	if len(got) != 1 || !strings.HasSuffix(got[0].path, lockbox.Suffix) || holdsPlainVideo(got[0].body, plain) {
		t.Error("settings holding both a locking key and the plain-upload switch must lock")
	}
}

func TestNoUploaderWithoutALockingKeyOrAPlainNo(t *testing.T) {
	on := config.Cloud{Endpoint: "https://s3.example.com", Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: lockSecret}
	up, err := cloud.NewUploader(on, t.TempDir())
	if up != nil || err == nil || err.Error() != config.NoLockKey {
		t.Errorf("cloud upload with no locking key: uploader %v, %v; want none and the refusal that says what to do", up, err)
	}
	if err != nil && (strings.Contains(err.Error(), lockSecret) || strings.Contains(err.Error(), accessKey)) {
		t.Error("the refusal shows a key")
	}
	up, err = cloud.NewUploader(config.Cloud{}, t.TempDir())
	if up != nil || err != nil {
		t.Errorf("cloud upload off: uploader %v, %v; want none and no complaint", up, err)
	}
	queue, err := cloud.OpenQueueIn(filepath.Join(t.TempDir(), "cloud-queue.json"), t.TempDir(), up, (&logLines{}).logf)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := queue.Status(); st != cloud.StateOff {
		t.Errorf("a queue with no uploader reports %s, want off", st)
	}
	key, _ := lockbox.GenerateKey()
	on.LockKey, on.Endpoint = key.Public(), "not an address"
	if up, err := cloud.NewUploader(on, t.TempDir()); up != nil || err == nil {
		t.Errorf("a storage address that is not one: uploader %v, %v", up, err)
	}
}

type failingUploader struct{ err error }

func (f failingUploader) Upload(context.Context, string, *os.File) error { return f.err }

// refusing is an uploader that must never be reached.
type refusing struct{ calls int }

func (r *refusing) Upload(context.Context, string, *os.File) error {
	r.calls++
	return nil
}

func TestAClipThatCannotBeLockedIsNotSent(t *testing.T) {
	key, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	clipPath := clipFile(t, dir, "a.mp4")
	open := func() *os.File {
		f, err := os.Open(clipPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}

	next := &refusing{}
	gone := filepath.Join(dir, "no-such-folder")
	err = cloud.Locking(next, key.Public(), gone).Upload(context.Background(), "cam1/a.mp4", open())
	plain, cause := cloud.Explain(err)
	if err == nil || plain != cloud.FileProblem || next.calls != 0 {
		t.Errorf("no scratch folder: %v, %d uploads; want a file problem and nothing sent", err, next.calls)
	}
	if strings.Contains(cause, dir) || strings.Contains(err.Error(), dir) {
		t.Errorf("the failure shows a path: %s / %s", err, cause)
	}

	closed := open()
	closed.Close()
	err = cloud.Locking(next, key.Public(), dir).Upload(context.Background(), "cam1/a.mp4", closed)
	plain, cause = cloud.Explain(err)
	if err == nil || plain != cloud.FileProblem || next.calls != 0 {
		t.Errorf("an unreadable recording: %v, %d uploads; want a file problem and nothing sent", err, next.calls)
	}
	if strings.Contains(cause, dir) {
		t.Errorf("the failure shows a path: %s", cause)
	}

	err = cloud.Locking(next, key.Public(), dir).Upload(context.Background(), strings.Repeat("n", lockbox.MaxName+1), open())
	if plain, _ := cloud.Explain(err); err == nil || plain != cloud.FileProblem || next.calls != 0 {
		t.Errorf("a name too long to carry: %v, %d uploads", err, next.calls)
	}

	failing := errors.New("refused")
	err = cloud.Locking(failingUploader{failing}, key.Public(), dir).Upload(context.Background(), "cam1/a.mp4", open())
	if !errors.Is(err, failing) {
		t.Errorf("a failure of the upload itself must come back as it is: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".queue-*")); len(left) != 0 {
		t.Errorf("scratch files left behind: %v", left)
	}
}

func TestAFullDriveIsNotLoggedAsARecordingThatCouldNotBeRead(t *testing.T) {
	key, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	recordings := filepath.Join(state, "recordings")
	scratchDir := t.TempDir()
	for what, scratch := range map[string]func() (*os.File, error){
		"no room to start the locked copy": func() (*os.File, error) {
			return nil, &os.PathError{Op: "open", Path: filepath.Join(scratchDir, ".queue-locked-1"), Err: syscall.ENOSPC}
		},
		"no room to write the locked copy": func() (*os.File, error) {
			made, err := os.CreateTemp(scratchDir, cloud.ScratchPattern)
			if err != nil {
				return nil, err
			}
			made.Close()
			return os.Open(made.Name())
		},
	} {
		next := &refusing{}
		logs := &logLines{}
		queue, err := cloud.OpenQueueIn(filepath.Join(t.TempDir(), "cloud-queue.json"), recordings, cloud.LockingWith(next, key.Public(), scratch), logs.logf)
		if err != nil {
			t.Fatal(err)
		}
		if err := queue.Add(clipFile(t, recordings, "cam1/2026-12-01/a.mp4"), "cam1/2026-12-01/a.mp4"); err != nil {
			t.Fatal(err)
		}
		queue.Step(context.Background())
		text := logs.all()
		if next.calls != 0 || queue.Len() != 1 {
			t.Errorf("%s: %d uploads, %d waiting; want nothing sent and the recording kept for another try", what, next.calls, queue.Len())
		}
		if !strings.Contains(text, "upload of cam1/2026-12-01/a.mp4 failed, will try again: "+cloud.CopyProblem) {
			t.Errorf("%s: the log does not say that the locked copy could not be written: %s", what, text)
		}
		if strings.Contains(text, cloud.FileProblem) || strings.Contains(text, "could not be read") {
			t.Errorf("%s: the log blames a recording that could not be read: %s", what, text)
		}
		if strings.Contains(text, scratchDir) || strings.Contains(text, state) {
			t.Errorf("%s: the log shows a path: %s", what, text)
		}
		if st, detail := queue.Status(); st != cloud.StateError || detail != cloud.FileProblem {
			t.Errorf("%s: the page is told %s, %q; its sentence must stay one of the known ones", what, st, detail)
		}
		if left, _ := filepath.Glob(filepath.Join(scratchDir, ".queue-*")); len(left) != 0 {
			t.Errorf("%s: scratch files left behind: %v", what, left)
		}
	}
	logs := &logLines{}
	full := cloud.LockingWith(&refusing{}, key.Public(), func() (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(scratchDir, ".queue-locked-1"), Err: syscall.ENOSPC}
	})
	queue, err := cloud.OpenQueueIn(filepath.Join(t.TempDir(), "cloud-queue.json"), recordings, full, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Add(clipFile(t, recordings, "cam1/2026-12-01/b.mp4"), "cam1/2026-12-01/b.mp4"); err != nil {
		t.Fatal(err)
	}
	queue.Step(context.Background())
	if !strings.Contains(logs.all(), "no space left on device") {
		t.Errorf("the log does not give the cause of a full drive: %s", logs.all())
	}

	gone := clipFile(t, recordings, "cam1/2026-12-01/c.mp4")
	closed, err := os.Open(gone)
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	err = cloud.Locking(&refusing{}, key.Public(), scratchDir).Upload(context.Background(), "cam1/2026-12-01/c.mp4", closed)
	if said, _ := cloud.ExplainForLog(err); said != cloud.FileProblem {
		t.Errorf("a recording that really could not be read is logged as %q, want %q", said, cloud.FileProblem)
	}
	err = cloud.Locking(&refusing{}, key.Public(), scratchDir).Upload(context.Background(), strings.Repeat("n", lockbox.MaxName+1), closed)
	if said, _ := cloud.ExplainForLog(err); said != cloud.LockProblem {
		t.Errorf("a name too long to carry is logged as %q, want %q", said, cloud.LockProblem)
	}
}

func TestTheStartUpLineShowsTheKeyNumberClipsAreLockedWith(t *testing.T) {
	key, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err := key.Text()
	if err != nil {
		t.Fatal(err)
	}
	c := config.Cloud{Endpoint: "https://s3.example.com", Bucket: "home-videos", Region: "auto", AccessKey: accessKey, SecretKey: lockSecret, LockKey: key.Public()}
	line := cloud.UploadNotice(c)
	if !strings.HasPrefix(line, "argus: cloud upload is set up for bucket home-videos; every clip is locked on this machine before it is uploaded") ||
		!strings.Contains(line, "key number "+key.Public().Number()) {
		t.Errorf("with a locking key the line is %q, want the bucket and the key number %s", line, key.Public().Number())
	}
	c.LockKey, c.Unlocked = lockbox.PublicKey{}, true
	plain := cloud.UploadNotice(c)
	if !strings.HasPrefix(plain, "argus: warning: ") || !strings.Contains(plain, "uploaded unlocked (CLOUD_ENCRYPT=off)") || strings.Contains(plain, "key number") {
		t.Errorf("with plain uploads the line is %q", plain)
	}
	if off := cloud.UploadNotice(config.Cloud{LockKey: key.Public()}); off != "" {
		t.Errorf("with cloud upload off the line is %q, want none", off)
	}
	for _, text := range []string{line, plain} {
		if strings.Contains(text, lockSecret) || strings.Contains(text, accessKey) || strings.Contains(text, strings.TrimPrefix(private, lockbox.PrivatePrefix)) ||
			strings.Contains(text, strings.TrimPrefix(key.Public().String(), lockbox.PublicPrefix)) || strings.Contains(text, "s3.example.com") {
			t.Errorf("the line shows a key or the address: %s", text)
		}
	}
}
