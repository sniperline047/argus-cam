package cloud_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

const testSecret = "SECRET-KEY-0123456789"

type seen struct {
	method, path, auth, hash, ctype, date string
	body                                  []byte
}

func fakeStore(t *testing.T, status int, reply string) (*httptest.Server, *[]seen, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization"), r.Header.Get("X-Amz-Content-Sha256"),
			r.Header.Get("Content-Type"), r.Header.Get("X-Amz-Date"), data})
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv, &got, &mu
}

func client(t *testing.T, endpoint string) *cloud.S3 {
	t.Helper()
	c, err := cloud.NewS3(config.Cloud{Endpoint: endpoint, Bucket: "home-videos", Region: "eu-central-1",
		AccessKey: "AKIDEXAMPLE", SecretKey: testSecret, Prefix: "argus"})
	if err != nil {
		t.Fatal(err)
	}
	c.Now = func() time.Time { return time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC) }
	return c
}

func TestUploadIsPathStyleAndSigned(t *testing.T) {
	srv, got, mu := fakeStore(t, 200, "")
	path := filepath.Join(t.TempDir(), "clip.mp4")
	body := []byte("fake mp4 bytes")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	c := client(t, srv.URL)
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := c.Upload(context.Background(), "cam1/2026-11-30/clip 1.mp4", file); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(context.Background(), "cam1/2026-11-30/clip 1.mp4"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	sum := sha256.Sum256(body)
	put, del := (*got)[0], (*got)[1]
	if put.method != "PUT" || put.path != "/home-videos/argus/cam1/2026-11-30/clip%201.mp4" || string(put.body) != string(body) {
		t.Errorf("put = %s %s %q", put.method, put.path, put.body)
	}
	if put.hash != hex.EncodeToString(sum[:]) || put.ctype != "video/mp4" || put.date != "20261130T040000Z" {
		t.Errorf("put headers: hash %s type %s date %s", put.hash, put.ctype, put.date)
	}
	if !strings.HasPrefix(put.auth, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20261130/eu-central-1/s3/aws4_request,SignedHeaders=content-type;host;x-amz-content-sha256;x-amz-date,Signature=") {
		t.Errorf("authorization = %s", put.auth)
	}
	if del.method != "DELETE" || del.hash != cloud.EmptyHash {
		t.Errorf("delete = %s hash %s", del.method, del.hash)
	}
	if strings.Contains(put.auth, testSecret) {
		t.Error("the secret key was sent")
	}
}

func TestRefusalsAndFailuresAreReadableAndKeepSecrets(t *testing.T) {
	srv, _, _ := fakeStore(t, 403, "<Error><Code>SignatureDoesNotMatch</Code><Message>"+testSecret+"</Message></Error>")
	err := client(t, srv.URL).PutBytes(context.Background(), "x.txt", []byte("x"), "text/plain")
	plain, cause := cloud.Explain(err)
	if err == nil || plain != cloud.SignInRefused || cause != "HTTP 403 SignatureDoesNotMatch" || strings.Contains(err.Error(), "403") {
		t.Errorf("refused upload: %v (%q, %q), want the plain sign-in sentence, the code only in the cause", err, plain, cause)
	}
	for status, code := range map[int]string{404: "SignatureDoesNotMatch", 500: "NoSuchBucket"} {
		srv, _, _ := fakeStore(t, status, "<Error><Code>"+code+"</Code></Error>")
		_, cause := cloud.Explain(client(t, srv.URL).PutBytes(context.Background(), "x.txt", []byte("x"), "text/plain"))
		if strings.Contains(cause, code) {
			t.Errorf("HTTP %d: cause %q echoes a code that does not fit the status", status, cause)
		}
	}
	redirect, got, mu := fakeStore(t, 307, "")
	err = client(t, redirect.URL).PutBytes(context.Background(), "x.txt", []byte("x"), "text/plain")
	mu.Lock()
	n := len(*got)
	mu.Unlock()
	if plain, _ := cloud.Explain(err); err == nil || plain != cloud.ServiceProblem || n != 1 {
		t.Errorf("a redirect: %v after %d requests, want a failure and no second request", err, n)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	addr := gone.URL
	gone.Close()
	err = client(t, addr+"").PutBytes(context.Background(), "secret-object-name.txt", []byte("x"), "text/plain")
	if err == nil {
		t.Fatal("upload to a closed server succeeded")
	}
	for _, leak := range []string{testSecret, "secret-object-name", addr} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q shows %q", err, leak)
		}
	}
}

type flaky struct {
	mu    sync.Mutex
	fails int
	done  []string
}

func (f *flaky) Upload(_ context.Context, key string, file *os.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fails > 0 {
		f.fails--
		return io.ErrUnexpectedEOF
	}
	f.done = append(f.done, key)
	return nil
}

func TestQueueSurvivesRestartAndBacksOff(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "cloud-queue.json")
	clip := filepath.Join(dir, "clip.mp4")
	_ = os.WriteFile(clip, []byte("x"), 0o600)
	up := &flaky{fails: 1}
	q, err := cloud.OpenQueue(qpath, up, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add(clip, "cam1/clip.mp4"); err != nil {
		t.Fatal(err)
	}
	q.Step(context.Background())
	if st, detail := q.Status(); st != cloud.StateError || detail == "" || q.Len() != 1 {
		t.Errorf("after a failure: %s %q len %d", st, detail, q.Len())
	}
	q.Step(context.Background())
	if len(up.done) != 0 {
		t.Error("a failed upload was tried again before its wait was over")
	}
	info, _ := os.Stat(qpath)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("queue file mode = %o", info.Mode().Perm())
	}

	again, err := cloud.OpenQueue(qpath, up, func(string, ...any) {})
	if err != nil || again.Len() != 1 {
		t.Fatalf("after reopening: len %d, %v", again.Len(), err)
	}

	off, _ := cloud.OpenQueue(filepath.Join(dir, "off.json"), nil, func(string, ...any) {})
	if st, _ := off.Status(); st != cloud.StateOff {
		t.Errorf("without an uploader the state is %q, want off", st)
	}
	_ = off.Add(clip, "x")
	if off.Len() != 0 {
		t.Error("a file was queued while cloud upload is off")
	}
}

func TestQueueDropsFilesThatAreGone(t *testing.T) {
	dir := t.TempDir()
	up := &flaky{}
	q, _ := cloud.OpenQueue(filepath.Join(dir, "q.json"), up, func(string, ...any) {})
	_ = q.Add(filepath.Join(dir, "missing.mp4"), "x")
	q.Step(context.Background())
	if q.Len() != 0 {
		t.Error("a file that no longer exists stayed queued")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if q, err := cloud.OpenQueue(filepath.Join(dir, "bad.json"), up, func(string, ...any) {}); err != nil || q.Len() != 0 {
		t.Errorf("a damaged queue file: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "bad.json.damaged-*")); len(m) != 1 {
		t.Error("the damaged queue file was not kept aside")
	}
}

type blocking struct{ started chan struct{} }

func (b *blocking) Upload(ctx context.Context, _ string, _ *os.File) error {
	close(b.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestQueueStatusLifeAndSafety(t *testing.T) {
	dir := t.TempDir()
	recs := filepath.Join(dir, "recordings")
	clip := filepath.Join(recs, "cam1", "2026-11-30", "20261130T040000Z-60.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(clip, []byte("x"), 0o600)
	qpath := filepath.Join(dir, "cloud-queue.json")
	var logged []string
	logf := func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }

	up := &flaky{fails: 1}
	q, err := cloud.OpenQueueIn(qpath, recs, up, logf)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := q.Status(); st != cloud.StateWaiting {
		t.Errorf("set up but nothing sent yet: %q, want waiting", st)
	}
	if err := q.Add(clip, "k1"); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(filepath.Join(dir, "devices.json"), "stolen"); err == nil {
		t.Error("a file outside the recordings was queued")
	}
	data, _ := os.ReadFile(qpath)
	if strings.Contains(string(data), dir) || !strings.Contains(string(data), `"cam1/2026-11-30/20261130T040000Z-60.mp4"`) {
		t.Errorf("queue file does not hold a path relative to the recordings: %s", data)
	}
	q.Step(context.Background())
	if st, detail := q.Status(); st != cloud.StateError || detail != cloud.ServiceProblem && detail != cloud.FileProblem && detail != cloud.Unreachable {
		t.Errorf("after a failure: %q %q", st, detail)
	}
	again, _ := cloud.OpenQueueIn(qpath, recs, up, logf)
	if st, _ := again.Status(); st != cloud.StateError {
		t.Errorf("the last result did not survive a restart: %q", st)
	}

	items := []cloud.Item{{Path: "../devices.json", Key: "a"}, {Path: "/etc/passwd", Key: "b"}, {Path: "cam1/x.mp4", Key: "c"}}
	raw, _ := json.Marshal(items)
	_ = os.WriteFile(qpath, raw, 0o600)
	logged = nil
	tampered, _ := cloud.OpenQueueIn(qpath, recs, up, logf)
	if tampered.Len() != 1 || strings.Count(strings.Join(logged, "\n"), "outside the recordings") != 2 {
		t.Errorf("tampered queue: %d kept, log %v", tampered.Len(), logged)
	}
	logged = nil
	tampered.Step(context.Background())
	if tampered.Len() != 0 || !strings.Contains(strings.Join(logged, "\n"), "no longer there and was dropped: c") {
		t.Errorf("a missing recording: %d left, log %v", tampered.Len(), logged)
	}

	block := &blocking{started: make(chan struct{})}
	_ = os.Remove(qpath)
	slow, _ := cloud.OpenQueueIn(qpath, recs, block, logf)
	_ = slow.Add(clip, "k2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { slow.Step(ctx); close(done) }()
	<-block.started
	logged = nil
	cancel()
	<-done
	var left []cloud.Item
	data, _ = os.ReadFile(qpath)
	_ = json.Unmarshal(data, &left)
	if len(left) != 1 || left[0].Attempts != 0 || len(logged) != 0 {
		t.Errorf("an upload cut off by shutdown was counted: %+v, log %v", left, logged)
	}

	_ = os.WriteFile(qpath, []byte("{broken"), 0o600)
	damaged, _ := cloud.OpenQueueIn(qpath, recs, up, logf)
	if w := damaged.Warnings(); len(w) != 1 || !strings.Contains(w[0], "could not be read") {
		t.Errorf("warnings = %v", w)
	}
}

func TestUploadDeadlineGrowsWithTheFile(t *testing.T) {
	if got := cloud.UploadDeadline(0); got != 2*time.Minute {
		t.Errorf("empty file: %s, want 2m", got)
	}
	if got := cloud.UploadDeadline(60 << 20); got != 2*time.Minute+3840*time.Second {
		t.Errorf("60 MB: %s, want 2m plus 3840s (16 KB a second)", got)
	}
}
