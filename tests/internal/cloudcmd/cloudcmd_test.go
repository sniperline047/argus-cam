package cloudcmd_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"

	"argus/internal/cloudcmd"
	"argus/internal/lockbox"
)

const base = "CAMERA_USERNAME=u\nCAMERA_PASSWORD=p\nRTSP_PORT=554\nRTSP_PATH_HD=/hd\nRTSP_PATH_SD=/sd\nONVIF_PORT=80\nCAMERA_1_IP=192.0.2.1\n"

func env(t *testing.T, extra string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(p, []byte(base+"APP_STATE_DIR="+t.TempDir()+"\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloudTestUploadsAndDeletes(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
	}))
	defer srv.Close()
	e := env(t, "CLOUD_ENDPOINT="+srv.URL+"\nCLOUD_BUCKET=my-bucket\nCLOUD_REGION=us-east-1\nCLOUD_ACCESS_KEY=AK\nCLOUD_SECRET_KEY=SK\n")
	var out bytes.Buffer
	if err := cloudcmd.Run(e, []string{"cloud", "test"}, &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "PUT /my-bucket/argus-test-") || !strings.HasPrefix(calls[1], "DELETE /my-bucket/argus-test-") {
		t.Errorf("calls = %v", calls)
	}
	if !strings.Contains(out.String(), "the cloud settings work") {
		t.Errorf("output = %q", out.String())
	}
}

func TestCloudTestNeedsSettingsAndRightArgs(t *testing.T) {
	if err := cloudcmd.Run(env(t, ""), []string{"cloud", "test"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not set up") {
		t.Errorf("without CLOUD_ keys: %v", err)
	}
	for _, args := range [][]string{{"cloud"}, {"cloud", "upload"}, {"cloud", "test", "x"}} {
		if err := cloudcmd.Run(env(t, ""), args, &bytes.Buffer{}); !errors.Is(err, cloudcmd.ErrUsage) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

const (
	secretKey = "SECRET-KEY-cloudcmd-777"
	accessKey = "ACCESS-KEY-cloudcmd-888"
)

func cloudEnv(t *testing.T, endpoint string) string {
	t.Helper()
	return env(t, "CLOUD_ENDPOINT="+endpoint+"\nCLOUD_BUCKET=my-bucket\nCLOUD_REGION=us-east-1\nCLOUD_ACCESS_KEY="+accessKey+"\nCLOUD_SECRET_KEY="+secretKey+"\nCLOUD_PREFIX=house/cams\n")
}

func noKeysOrAddress(t *testing.T, what, text, address string) {
	t.Helper()
	for _, leak := range []string{secretKey, accessKey, address} {
		if leak != "" && strings.Contains(text, leak) {
			t.Errorf("%s shows %q: %s", what, leak, text)
		}
	}
	if strings.Contains(text, "%!") || strings.Contains(text, "<nil>") {
		t.Errorf("%s is not plain words: %s", what, text)
	}
}

func TestCloudTestFailuresInPlainWords(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"refused upload": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte("<Error><Code>InvalidAccessKeyId</Code><Message>" + accessKey + "</Message></Error>"))
		}, "uploading a test file failed"},
		"server error": {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }, "the storage service had a problem"},
		"delete refused": {func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				w.WriteHeader(403)
			}
		}, "could not be deleted; delete it by hand"},
		"wrong bucket": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(404)
			_, _ = w.Write([]byte("<Error><Code>NoSuchBucket</Code></Error>"))
		}, "the bucket was not found"},
	} {
		srv := httptest.NewServer(tc.handler)
		var out bytes.Buffer
		err := cloudcmd.Run(cloudEnv(t, srv.URL), []string{"cloud", "test"}, &out)
		if err == nil {
			t.Errorf("%s: reported success", name)
		} else {
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: %q, want it to say %q", name, err, tc.want)
			}
			noKeysOrAddress(t, name+" error", err.Error(), srv.URL)
		}
		if strings.Contains(out.String(), "settings work") {
			t.Errorf("%s: the output still says the settings work: %q", name, out.String())
		}
		srv.Close()
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	addr := gone.URL
	gone.Close()
	err := cloudcmd.Run(cloudEnv(t, addr), []string{"cloud", "test"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "could not reach the storage service") {
		t.Errorf("unreachable service: %v", err)
	} else {
		noKeysOrAddress(t, "unreachable error", err.Error(), "")
	}
}

func TestCloudTestUsesThePrefixAndSaysTheBucket(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := cloudcmd.Run(cloudEnv(t, srv.URL), []string{"cloud", "test"}, &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || !strings.HasPrefix(paths[0], "PUT /my-bucket/house/cams/argus-test-") || paths[1] != strings.Replace(paths[0], "PUT", "DELETE", 1) {
		t.Errorf("requests = %v, want a PUT and a DELETE of the same object under the prefix", paths)
	}
	first, rest, _ := strings.Cut(out.String(), "\n")
	if first != "Uploaded and deleted a test file in bucket my-bucket: the cloud settings work." {
		t.Errorf("output = %q", out.String())
	}
	if !strings.HasPrefix(rest, "The app will not start with these settings yet: ") || !strings.Contains(rest, "argus cloud keygen -out") || !strings.Contains(rest, "CLOUD_ENCRYPT=off") {
		t.Errorf("with no locking key the test should say the app will not start and what to do; it said %q", rest)
	}
	noKeysOrAddress(t, "output", out.String(), srv.URL)
}

func TestCloudTestMissingOrPartSettings(t *testing.T) {
	for name, extra := range map[string]string{
		"only an endpoint":   "CLOUD_ENDPOINT=https://s3.example.com\n",
		"no secret":          "CLOUD_ENDPOINT=https://s3.example.com\nCLOUD_BUCKET=b-1\nCLOUD_REGION=r\nCLOUD_ACCESS_KEY=" + accessKey + "\n",
		"endpoint with path": "CLOUD_ENDPOINT=https://s3.example.com/my-bucket\nCLOUD_BUCKET=my-bucket\nCLOUD_REGION=r\nCLOUD_ACCESS_KEY=" + accessKey + "\nCLOUD_SECRET_KEY=" + secretKey + "\n",
		"bad bucket":         "CLOUD_ENDPOINT=https://s3.example.com\nCLOUD_BUCKET=My_Bucket\nCLOUD_REGION=r\nCLOUD_ACCESS_KEY=" + accessKey + "\nCLOUD_SECRET_KEY=" + secretKey + "\n",
		"not a web address":  "CLOUD_ENDPOINT=s3.example.com\nCLOUD_BUCKET=my-bucket\nCLOUD_REGION=r\nCLOUD_ACCESS_KEY=" + accessKey + "\nCLOUD_SECRET_KEY=" + secretKey + "\n",
		"prefix only":        "CLOUD_PREFIX=cams\n",
	} {
		var out bytes.Buffer
		err := cloudcmd.Run(env(t, extra), []string{"cloud", "test"}, &out)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !strings.Contains(err.Error(), "CLOUD_") {
			t.Errorf("%s: %q does not say which setting to fix", name, err)
		}
		noKeysOrAddress(t, name, err.Error(), "")
		if out.Len() != 0 {
			t.Errorf("%s: printed %q", name, out.String())
		}
	}
	open := env(t, "")
	if err := os.Chmod(open, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cloudcmd.Run(open, []string{"cloud", "test"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a settings file other users can read: %v", err)
	}
	if err := cloudcmd.Run(filepath.Join(t.TempDir(), "missing.env"), []string{"cloud", "nope"}, &bytes.Buffer{}); !errors.Is(err, cloudcmd.ErrUsage) {
		t.Errorf("wrong arguments are reported before the settings file is read: %v", err)
	}
}

// stored is a storage service that keeps what is sent to it.
type stored struct {
	mu     sync.Mutex
	calls  []string
	bodies [][]byte
	types  []string
}

func (s *stored) ServeHTTP(_ http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	s.bodies = append(s.bodies, body)
	s.types = append(s.types, r.Header.Get("Content-Type"))
}

func newPair(t *testing.T) (key lockbox.PrivateKey, private string) {
	t.Helper()
	key, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err = key.Text()
	if err != nil {
		t.Fatal(err)
	}
	return key, private
}

func TestCloudTestLocksItsFileWhenALockingKeyIsSet(t *testing.T) {
	store := &stored{}
	srv := httptest.NewServer(store)
	defer srv.Close()
	key, private := newPair(t)
	e := cloudEnv(t, srv.URL)
	appendTo(t, e, "CLOUD_ENCRYPT_PUBLIC_KEY="+key.Public().String()+"\n")
	var out bytes.Buffer
	if err := cloudcmd.Run(e, []string{"cloud", "test"}, &out); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.calls) != 2 || !strings.HasPrefix(store.calls[0], "PUT /my-bucket/house/cams/argus-test-") || !strings.HasSuffix(store.calls[0], ".txt"+lockbox.Suffix) ||
		store.calls[1] != strings.Replace(store.calls[0], "PUT", "DELETE", 1) {
		t.Fatalf("requests = %v, want a PUT and a DELETE of the same locked object", store.calls)
	}
	body := store.bodies[0]
	if !bytes.HasPrefix(body, []byte(lockbox.Magic)) || bytes.Contains(body, []byte("argus cloud test")) || store.types[0] != "application/octet-stream" {
		t.Errorf("the test file went up unlocked or declared as %q", store.types[0])
	}
	var plain bytes.Buffer
	name, err := lockbox.Unlock(&plain, bytes.NewReader(body), key)
	if err != nil || plain.String() != "argus cloud test; safe to delete\n" || "PUT /my-bucket/house/cams/"+name+lockbox.Suffix != store.calls[0] {
		t.Errorf("the owner's key does not open the test file (name %q): %v", name, err)
	}
	first, rest, _ := strings.Cut(out.String(), "\n")
	if first != "Uploaded and deleted a locked test file in bucket my-bucket: the cloud settings work." {
		t.Errorf("output = %q", out.String())
	}
	if strings.Contains(out.String(), "locking key work") {
		t.Errorf("the test claims the locking key works, which it cannot know: %q", out.String())
	}
	if !strings.Contains(rest, "key number "+key.Public().Number()) || !strings.Contains(rest, "cannot check") || !strings.Contains(rest, "argus cloud keynumber -key KEY-FILE") {
		t.Errorf("the test should show the key number of the locking key in the settings and say how to compare it; it said %q", rest)
	}
	noKeysOrAddress(t, "output", out.String(), srv.URL)
	if strings.Contains(out.String(), strings.TrimPrefix(private, lockbox.PrivatePrefix)) {
		t.Error("the output shows the unlocking key")
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestCloudTestSaysWhenClipsWillGoUpUnlocked(t *testing.T) {
	store := &stored{}
	srv := httptest.NewServer(store)
	defer srv.Close()
	e := cloudEnv(t, srv.URL)
	appendTo(t, e, "CLOUD_ENCRYPT=off\n")
	var out bytes.Buffer
	if err := cloudcmd.Run(e, []string{"cloud", "test"}, &out); err != nil {
		t.Fatal(err)
	}
	want := "Uploaded and deleted a test file in bucket my-bucket: the cloud settings work.\nClips will be uploaded unlocked, because the settings file says CLOUD_ENCRYPT=off.\n"
	if out.String() != want {
		t.Errorf("output = %q", out.String())
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.bodies) != 2 || string(store.bodies[0]) != "argus cloud test; safe to delete\n" {
		t.Errorf("with locking switched off the test file should go up as it is: %v", store.calls)
	}
}

// nowhere is a settings file path that does not exist: keygen and unlock must not need one.
func nowhere(t *testing.T) string {
	return filepath.Join(t.TempDir(), "no-settings-here.env")
}

func TestKeygenWritesAPrivateKeyFileAndPrintsTheSettingsLine(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "unlocking-key.txt")
	var out bytes.Buffer
	if err := cloudcmd.Run(nowhere(t), []string{"cloud", "keygen", "-out", keyFile}, &out); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(keyFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file: %v, mode %v; want it readable by its owner only", err, info.Mode().Perm())
	}
	data, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), lockbox.PrivatePrefix) || strings.Count(string(data), "\n") != 1 || len(data) > 80 {
		t.Fatalf("the key file is not one short line starting with %s (%d bytes)", lockbox.PrivatePrefix, len(data))
	}
	private, err := lockbox.ParsePrivateKey(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), strings.TrimSpace(strings.TrimPrefix(string(data), lockbox.PrivatePrefix))) {
		t.Fatal("keygen printed the unlocking key")
	}
	var line string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "CLOUD_ENCRYPT_PUBLIC_KEY=") {
			line = l
		}
	}
	if line != "CLOUD_ENCRYPT_PUBLIC_KEY="+private.Public().String() {
		t.Errorf("the settings line printed is %q, want the locking key that belongs to the key file", line)
	}
	for _, need := range []string{keyFile, "password manager", "keep it private", "look as if they came from your cameras", "can never be opened",
		"key number " + private.Public().Number(), "argus cloud lock -to " + private.Public().String(), "argus cloud unlock -key " + keyFile} {
		if !strings.Contains(out.String(), need) {
			t.Errorf("keygen does not mention %q: %s", need, out.String())
		}
	}
	if strings.Contains(out.String(), "not a secret") {
		t.Errorf("keygen calls the locking key not a secret: %s", out.String())
	}

	settings := env(t, "CLOUD_ENCRYPT_PUBLIC_KEY="+strings.TrimPrefix(line, "CLOUD_ENCRYPT_PUBLIC_KEY=")+"\n")
	if err := cloudcmd.Run(settings, []string{"cloud", "test"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "cloud upload is not set up") {
		t.Errorf("the printed line was not accepted by the settings file: %v", err)
	}
}

func TestKeygenNeverReplacesAFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "unlocking-key.txt")
	if err := os.WriteFile(keyFile, []byte("the only copy of an older key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := cloudcmd.Run(nowhere(t), []string{"cloud", "keygen", "-out", keyFile}, &out)
	if err == nil || !strings.Contains(err.Error(), "already exists and was left as it is") {
		t.Errorf("keygen over an existing file: %v", err)
	}
	if data, _ := os.ReadFile(keyFile); string(data) != "the only copy of an older key\n" {
		t.Errorf("the existing file was changed to %q", data)
	}
	if out.Len() != 0 {
		t.Errorf("keygen printed a settings line for a key it did not save: %q", out.String())
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(filepath.Join(dir, "not-there-yet.txt"), link); err != nil {
		t.Fatal(err)
	}
	if err := cloudcmd.Run(nowhere(t), []string{"cloud", "keygen", "-out", link}, &out); err == nil {
		t.Error("keygen wrote through a link")
	}
	if _, err := os.Stat(filepath.Join(dir, "not-there-yet.txt")); err == nil {
		t.Error("keygen created the file a link pointed at")
	}

	out.Reset()
	if err := cloudcmd.Run(nowhere(t), []string{"cloud", "keygen", "-out", filepath.Join(dir, "no-such-folder", "key.txt")}, &out); err == nil || out.Len() != 0 {
		t.Errorf("keygen into a folder that is not there: %v, printed %q", err, out.String())
	}
	for _, args := range [][]string{{"cloud", "keygen"}, {"cloud", "keygen", "-out"}, {"cloud", "keygen", "-out", ""}, {"cloud", "keygen", "key.txt"},
		{"cloud", "keygen", "-out", filepath.Join(dir, "a.txt"), "extra"}, {"cloud", "keygen", "-force", "-out", filepath.Join(dir, "b.txt")}} {
		if err := cloudcmd.Run(nowhere(t), args, &out); !errors.Is(err, cloudcmd.ErrUsage) {
			t.Errorf("%v: %v, want the usage", args, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "?.txt")); len(left) != 0 {
		t.Errorf("a refused keygen left files: %v", left)
	}
}

type unlockRig struct {
	dir, keyFile, private string
	key                   lockbox.PrivateKey
	plain                 []byte
}

const lockedAs = "cam1/2026-12-01/20261201T093000.250Z-58750ms.mp4"

func newUnlockRig(t *testing.T) *unlockRig {
	t.Helper()
	r := &unlockRig{dir: t.TempDir()}
	r.key, r.private = newPair(t)
	r.keyFile = filepath.Join(r.dir, "key.txt")
	if err := os.WriteFile(r.keyFile, []byte(r.private+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.plain = make([]byte, 2*lockbox.ChunkSize+333)
	for i := range r.plain {
		r.plain[i] = byte(i * 7 >> 2)
	}
	return r
}

// locked writes a locked copy of the rig's clip as name inside the rig's folder, locked under the name the hub
// would have given it there, and returns its path.
func (r *unlockRig) locked(t *testing.T, name string, to lockbox.PublicKey) string {
	t.Helper()
	return r.lockedUnder(t, "cam1/2026-12-01/"+strings.TrimSuffix(filepath.Base(name), lockbox.Suffix), name, to)
}

// lockedUnder writes a locked copy of the rig's clip, locked under the name sealed, as name inside the rig's folder.
func (r *unlockRig) lockedUnder(t *testing.T, sealed, name string, to lockbox.PublicKey) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := lockbox.Lock(&buf, bytes.NewReader(r.plain), to, sealed); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func (r *unlockRig) noSecret(t *testing.T, what, text string) {
	t.Helper()
	if strings.Contains(text, strings.TrimPrefix(r.private, lockbox.PrivatePrefix)) {
		t.Errorf("%s shows the unlocking key: %s", what, text)
	}
	if strings.Contains(text, "%!") || strings.Contains(text, "<nil>") {
		t.Errorf("%s is not plain words: %s", what, text)
	}
}

func TestUnlockOpensADownloadedClipWithTheKeyFile(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "20261201T093000.250Z-58750ms.mp4.enc", r.key.Public())
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, locked}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	clip := strings.TrimSuffix(locked, ".enc")
	got, err := os.ReadFile(clip)
	if err != nil || !bytes.Equal(got, r.plain) {
		t.Fatalf("the unlocked clip is not the original: %v", err)
	}
	if info, _ := os.Stat(clip); info.Mode().Perm() != 0o600 {
		t.Errorf("the unlocked clip has mode %v, want it private", info.Mode().Perm())
	}
	if !strings.Contains(out.String(), "Unlocked "+locked+" into "+clip) || !strings.Contains(out.String(), `"`+lockedAs+`"`) {
		t.Errorf("output = %q", out.String())
	}
	r.noSecret(t, "output", out.String())

	elsewhere := filepath.Join(r.dir, "patio.mp4")
	out.Reset()
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-out", elsewhere, "-key", r.keyFile, locked}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(elsewhere); !bytes.Equal(got, r.plain) {
		t.Error("-out did not get the clip")
	}
}

func TestUnlockReadsTheKeyFromStandardInput(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", locked}, strings.NewReader(r.private+"\nanything after the first line is not read as a key\n"), &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.dir, "a.mp4")); !bytes.Equal(got, r.plain) {
		t.Error("the clip was not unlocked with the key from standard input")
	}
	if !strings.HasPrefix(out.String(), "Unlocked ") || strings.Contains(out.String(), "Paste") {
		t.Errorf("output = %q; want no prompt, because the key is never typed or pasted", out.String())
	}
	r.noSecret(t, "output", out.String())

	second := r.locked(t, "b.mp4.enc", r.key.Public())
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", second}, strings.NewReader(r.private), &out); err != nil {
		t.Errorf("a key piped in with no line end: %v", err)
	}
	third := r.locked(t, "c.mp4.enc", r.key.Public())
	for what, typed := range map[string]string{"nothing": "", "a blank line": "\n", "something else": "my-password-123\n", "the locking key": r.key.Public().String() + "\n"} {
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", third}, strings.NewReader(typed), &out)
		if err == nil || !strings.Contains(err.Error(), "not an unlocking key") {
			t.Errorf("%s typed as the key: %v", what, err)
		}
		if err != nil && strings.Contains(err.Error(), "my-password-123") {
			t.Error("the refusal repeats what was typed")
		}
		if _, statErr := os.Stat(filepath.Join(r.dir, "c.mp4")); statErr == nil {
			t.Fatalf("%s typed as the key still made a clip file", what)
		}
	}
	for _, args := range [][]string{{"cloud", "unlock", r.private, third}, {"cloud", "unlock", third, r.private}, {"cloud", "unlock"}, {"cloud", "unlock", "-key", r.keyFile},
		{"cloud", "unlock", "-password", "x", third}} {
		if err := cloudcmd.RunWith(nowhere(t), args, strings.NewReader(""), &out); !errors.Is(err, cloudcmd.ErrUsage) {
			t.Errorf("%d arguments after unlock: %v, want the usage (the key is never taken from the command line)", len(args)-2, err)
		}
	}
}

func TestUnlockRefusesAKeyFileOthersCanRead(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	clip := filepath.Join(r.dir, "a.mp4")
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o660} {
		if err := os.Chmod(r.keyFile, mode); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, locked}, strings.NewReader(r.private+"\n"), &out)
		if err == nil || !strings.Contains(err.Error(), "can be read by other users") || !strings.Contains(err.Error(), "chmod 600 "+r.keyFile) {
			t.Errorf("a key file with mode %v: %v", mode, err)
		}
		if _, statErr := os.Stat(clip); statErr == nil {
			t.Fatalf("a key file with mode %v still unlocked the clip", mode)
		}
		if err != nil {
			r.noSecret(t, "the refusal", err.Error())
		}
	}
	for what, path := range map[string]string{"a folder": r.dir, "a missing file": filepath.Join(r.dir, "nope.txt")} {
		if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", path, locked}, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Errorf("%s as the key file was accepted", what)
		}
	}
	notKey := filepath.Join(r.dir, "notes.txt")
	if err := os.WriteFile(notKey, []byte("shopping list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", notKey, locked}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not an unlocking key") || strings.Contains(err.Error(), "shopping") {
		t.Errorf("a file that holds no key: %v", err)
	}
}

func TestUnlockKeepsNothingFromAFileThatDoesNotCheckOut(t *testing.T) {
	r := newUnlockRig(t)
	other, _ := newPair(t)
	good := r.locked(t, "good.mp4.enc", r.key.Public())
	data, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(data)
	changed[len(changed)-40] ^= 1
	files := map[string]struct {
		content []byte
		want    string
	}{
		"other-key.mp4.enc": {nil, "is marked as locked with key number " + other.Public().Number() + ", and the key given has key number " + r.key.Public().Number()},
		"changed.mp4.enc":   {changed, "damaged or incomplete"},
		"cut.mp4.enc":       {data[:len(data)-lockbox.ChunkSize], "damaged or incomplete"},
		"plain.mp4.enc":     {r.plain, "not a file locked by argus"},
	}
	for name, tc := range files {
		path := filepath.Join(r.dir, name)
		if tc.content == nil {
			path = r.locked(t, name, other.Public())
		} else if err := os.WriteFile(path, tc.content, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, path}, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was kept") {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, tc.want)
		}
		if left, _ := filepath.Glob(strings.TrimSuffix(path, ".enc") + "*"); len(left) != 1 {
			t.Errorf("%s: files were left behind: %v", name, left)
		}
		if strings.Contains(out.String(), "Unlocked") {
			t.Errorf("%s: the output claims success: %q", name, out.String())
		}
		if err != nil {
			r.noSecret(t, name, err.Error())
		}
	}
}

func TestUnlockNeverReplacesAFileAndNeedsToKnowWhereToWrite(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	clip := filepath.Join(r.dir, "a.mp4")
	if err := os.WriteFile(clip, []byte("already here"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, locked}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "already exists and was left as it is") {
		t.Errorf("unlocking over an existing file: %v", err)
	}
	if data, _ := os.ReadFile(clip); string(data) != "already here" {
		t.Error("the existing file was replaced")
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, "-out", clip, locked}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("unlocking with -out over an existing file: %v", err)
	}

	bare := r.lockedUnder(t, lockedAs, "download", r.key.Public())
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, "-out", filepath.Join(r.dir, "from-download.mp4"), bare}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "-renamed") {
		t.Errorf("a locked file saved under a name of the owner's own, with -out only: %v", err)
	}
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, "-renamed", "-out", filepath.Join(r.dir, "from-download.mp4"), bare}, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Errorf("the same file with -out and -renamed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.dir, "from-download.mp4")); !bytes.Equal(got, r.plain) {
		t.Error("-out did not get the clip of a renamed file")
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, filepath.Join(r.dir, "missing.mp4.enc")}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "opening the locked file") {
		t.Errorf("a locked file that is not there: %v", err)
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, "-out", filepath.Join(r.dir, "no-folder", "x.mp4"), locked}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no such file or directory") {
		t.Errorf("-out into a folder that is not there: %v", err)
	}
}

// arriving is a locked file that reaches the unlock command through a named pipe, so a test can look at the folder
// while only part of it has arrived.
type arriving struct {
	path string
	sent chan error
	rest chan []byte
	done chan error
	out  bytes.Buffer
}

// arrive starts "cloud unlock" on a named pipe called name in the rig's folder and returns once the first bytes of
// data have been taken. Sending on rest delivers what is sent and then ends the file.
func (r *unlockRig) arrive(t *testing.T, name string, data []byte, first int) *arriving {
	t.Helper()
	a := &arriving{path: filepath.Join(r.dir, name), sent: make(chan error, 1), rest: make(chan []byte), done: make(chan error, 1)}
	if err := syscall.Mkfifo(a.path, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		a.done <- cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, a.path}, strings.NewReader(""), &a.out)
	}()
	go func() {
		w, err := os.OpenFile(a.path, os.O_WRONLY, 0)
		if err != nil {
			a.sent <- err
			return
		}
		defer w.Close()
		_, err = w.Write(data[:first])
		a.sent <- err
		_, _ = w.Write(<-a.rest)
	}()
	select {
	case err := <-a.sent:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-a.done:
		t.Fatalf("the command ended before the locked file had arrived: %v", err)
	}
	return a
}

// longClip gives the rig a clip of 40 chunks, far more than a pipe holds, and returns it locked under lockedAs.
func (r *unlockRig) longClip(t *testing.T) []byte {
	t.Helper()
	r.plain = make([]byte, 40*lockbox.ChunkSize)
	for i := range r.plain {
		r.plain[i] = byte(i*13 + i>>9)
	}
	var buf bytes.Buffer
	if _, err := lockbox.Lock(&buf, bytes.NewReader(r.plain), r.key.Public(), lockedAs); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAnUnlockStoppedPartWayNeverLeavesAFileThatLooksLikeAClip(t *testing.T) {
	r := newUnlockRig(t)
	data := r.longClip(t)
	clip := filepath.Join(r.dir, filepath.Base(lockedAs))
	a := r.arrive(t, filepath.Base(lockedAs)+".enc", data, len(data)/2)
	if _, err := os.Lstat(clip); err == nil {
		t.Error("with half the locked file arrived there is already a file under the clip's own name; a stop now would leave it looking like a clip")
	}
	info, err := os.Lstat(clip + cloudcmd.PartSuffix)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("with half the locked file arrived: %v; want the working copy %s, readable by its owner only", err, filepath.Base(clip)+cloudcmd.PartSuffix)
	}
	a.rest <- nil
	err = <-a.done
	if err == nil || !strings.Contains(err.Error(), "damaged or incomplete") || !strings.Contains(err.Error(), "nothing was kept") {
		t.Errorf("a locked file that stopped half way: %v", err)
	}
	if left, _ := filepath.Glob(clip + "*"); len(left) != 1 {
		t.Errorf("after the refusal these are left: %v; want only the locked file", left)
	}
	if strings.Contains(a.out.String(), "Unlocked") {
		t.Errorf("the output claims success: %q", a.out.String())
	}

	whole := r.arrive(t, "second.mp4.enc", data, len(data)/2)
	whole.rest <- data[len(data)/2:]
	if err := <-whole.done; err == nil || !strings.Contains(err.Error(), "-renamed") {
		t.Fatalf("the whole file under another label: %v", err)
	}
}

func TestAWorkingCopyLeftByAStoppedRunDoesNotBlockTheNextOne(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	clip := filepath.Join(r.dir, "a.mp4")
	if err := os.WriteFile(clip+cloudcmd.PartSuffix, append(bytes.Clone(r.plain[:5000]), "left by a run that was stopped"...), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, locked}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("with a working copy left behind by an earlier run: %v", err)
	}
	got, err := os.ReadFile(clip)
	if err != nil || !bytes.Equal(got, r.plain) {
		t.Errorf("the clip is not the original: %v", err)
	}
	if info, err := os.Stat(clip); err == nil && info.Mode().Perm() != 0o600 {
		t.Errorf("the clip has mode %v, want it private even when the leftover was not", info.Mode().Perm())
	}
	if _, err := os.Lstat(clip + cloudcmd.PartSuffix); err == nil {
		t.Error("the working copy is still there after a finished unlock")
	}

	other := r.locked(t, "b.mp4.enc", r.key.Public())
	if err := os.Mkdir(filepath.Join(r.dir, "b.mp4"+cloudcmd.PartSuffix), 0o700); err != nil {
		t.Fatal(err)
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, other}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "b.mp4"+cloudcmd.PartSuffix) {
		t.Errorf("a folder where the working copy belongs: %v; want a refusal that names it", err)
	}
	if _, err := os.Lstat(filepath.Join(r.dir, "b.mp4")); err == nil {
		t.Error("a clip was written although its working copy could not be made")
	}

	itself := r.lockedUnder(t, "cam1/2026-12-01/c.mp4", "c.mp4"+cloudcmd.PartSuffix, r.key.Public())
	before, _ := os.ReadFile(itself)
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-renamed", "-key", r.keyFile, itself}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "left as it is") {
		t.Errorf("a locked file that has the very name the working copy would get: %v", err)
	}
	if after, _ := os.ReadFile(itself); !bytes.Equal(after, before) || len(before) == 0 {
		t.Error("the locked file was emptied to make room for the working copy")
	}
}

func TestUnlockDoesNotSayNothingWasKeptWhenTheUnfinishedCopyIsStillThere(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the administrator can always remove files")
	}
	r := newUnlockRig(t)
	data := r.longClip(t)
	clip := filepath.Join(r.dir, filepath.Base(lockedAs))
	a := r.arrive(t, filepath.Base(lockedAs)+".enc", data, len(data)/2)
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
	a.rest <- nil
	err := <-a.done
	if err == nil || !strings.Contains(err.Error(), "damaged or incomplete") {
		t.Fatalf("a locked file that stopped half way: %v", err)
	}
	var left []string
	for _, path := range []string{clip, clip + cloudcmd.PartSuffix} {
		if _, statErr := os.Lstat(path); statErr == nil {
			left = append(left, path)
		}
	}
	if len(left) != 1 || left[0] != clip+cloudcmd.PartSuffix {
		t.Fatalf("in a folder nothing can be removed from, these are left: %v; want only the working copy", left)
	}
	if strings.Contains(err.Error(), "nothing was kept") {
		t.Errorf("the refusal says nothing was kept while %s is still there: %v", left[0], err)
	}
	if !strings.Contains(err.Error(), left[0]) || !strings.Contains(err.Error(), "delete it by hand") {
		t.Errorf("the refusal does not say which file is left and what to do with it: %v", err)
	}
	r.noSecret(t, "the refusal", err.Error())
}

var keyNumber = regexp.MustCompile(`[0-9A-F]{4}(-[0-9A-F]{4}){3}`)

func TestKeynumberSaysWhichPairAnUnlockingKeyBelongsTo(t *testing.T) {
	r := newUnlockRig(t)
	before, _ := os.ReadDir(r.dir)
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "keynumber", "-key", r.keyFile}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := keyNumber.FindAllString(out.String(), -1); len(got) != 1 || got[0] != r.key.Public().Number() {
		t.Errorf("output = %q, want the key number %s once", out.String(), r.key.Public().Number())
	}
	r.noSecret(t, "output", out.String())
	out.Reset()
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "keynumber"}, strings.NewReader(r.private+"\n"), &out); err != nil || !strings.Contains(out.String(), r.key.Public().Number()) {
		t.Errorf("the key piped in: %v, %q", err, out.String())
	}
	if after, _ := os.ReadDir(r.dir); len(after) != len(before) {
		t.Error("keynumber wrote a file")
	}
	err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "keynumber", "-key", r.private}, strings.NewReader(""), &out)
	if err == nil {
		t.Error("the key itself after -key was accepted")
	} else {
		r.noSecret(t, "the refusal", err.Error())
	}
	for _, args := range [][]string{{"cloud", "keynumber", r.keyFile}, {"cloud", "keynumber", "-key"}, {"cloud", "keynumber", "-out", "x"}} {
		if err := cloudcmd.RunWith(nowhere(t), args, strings.NewReader(""), &out); !errors.Is(err, cloudcmd.ErrUsage) {
			t.Errorf("%v: %v, want the usage", args[2:], err)
		}
	}
}

func TestATrialFileLockedWithTheLockingKeyOpensWithItsUnlockingKey(t *testing.T) {
	r := newUnlockRig(t)
	trial := filepath.Join(r.dir, "trial.txt")
	if err := os.WriteFile(trial, r.plain, 0o600); err != nil {
		t.Fatal(err)
	}
	public := r.key.Public().String()
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "lock", "-to", cloudcmd.SettingsName + public, trial}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	locked, err := os.ReadFile(trial + ".enc")
	if err != nil || !bytes.HasPrefix(locked, []byte(lockbox.Magic)) || bytes.Contains(locked, r.plain[:64]) {
		t.Fatalf("the trial file was not locked into %s: %v", trial+".enc", err)
	}
	if info, _ := os.Stat(trial + ".enc"); info.Mode().Perm() != 0o600 {
		t.Errorf("the locked trial file has mode %v", info.Mode().Perm())
	}
	if !strings.Contains(out.String(), "key number "+r.key.Public().Number()) || !strings.Contains(out.String(), trial+".enc") {
		t.Errorf("output = %q, want the locked file and the key number it was locked with", out.String())
	}
	back := filepath.Join(r.dir, "trial-unlocked.txt")
	out.Reset()
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, "-out", back, trial + ".enc"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("unlocking the trial file with the key of the same pair: %v", err)
	}
	if got, _ := os.ReadFile(back); !bytes.Equal(got, r.plain) {
		t.Error("the trial file did not come back as it was")
	}
	if !strings.Contains(out.String(), `"trial.txt"`) || strings.Contains(out.String(), "Only the file name") {
		t.Errorf("output = %q", out.String())
	}

	_, strangerText := newPair(t)
	strangerFile := filepath.Join(r.dir, "stranger.txt")
	if err := os.WriteFile(strangerFile, []byte(strangerText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", strangerFile, "-out", filepath.Join(r.dir, "never.txt"), trial + ".enc"}, strings.NewReader(""), &out)
	if err == nil || !errors.Is(err, lockbox.ErrWrongKey) || !strings.Contains(err.Error(), r.key.Public().Number()) {
		t.Errorf("the trial with the unlocking key of another pair: %v; want a refusal that names the key number the file was locked with", err)
	}

	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "lock", "-to", public, trial}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "already exists and was left as it is") {
		t.Errorf("locking over an existing locked file: %v", err)
	}
	if again, _ := os.ReadFile(trial + ".enc"); !bytes.Equal(again, locked) {
		t.Error("the existing locked file was replaced")
	}
	elsewhere := filepath.Join(r.dir, "other.enc")
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "lock", "-out", elsewhere, "-to", public, trial}, strings.NewReader(""), &out); err != nil {
		t.Errorf("lock with -out: %v", err)
	}
	err = cloudcmd.RunWith(nowhere(t), []string{"cloud", "lock", "-out", filepath.Join(r.dir, "mistake.enc"), "-to", r.private, trial}, strings.NewReader(""), &out)
	if err == nil || !errors.Is(err, lockbox.ErrPrivateGiven) || !strings.Contains(err.Error(), "command history") {
		t.Errorf("the unlocking key given as the locking key: %v", err)
	} else {
		r.noSecret(t, "the refusal", err.Error())
	}
	for what, args := range map[string][]string{
		"not a key":      {"cloud", "lock", "-to", "my-password-123", trial},
		"a missing file": {"cloud", "lock", "-out", filepath.Join(r.dir, "m.enc"), "-to", public, filepath.Join(r.dir, "missing.txt")},
		"a folder":       {"cloud", "lock", "-out", filepath.Join(r.dir, "d.enc"), "-to", public, r.dir},
		"a hidden file":  {"cloud", "lock", "-to", public, filepath.Join(r.dir, ".hidden")},
	} {
		if err := cloudcmd.RunWith(nowhere(t), args, strings.NewReader(""), &out); err == nil || errors.Is(err, cloudcmd.ErrUsage) || strings.Contains(err.Error(), "my-password-123") {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, args := range [][]string{{"cloud", "lock", trial}, {"cloud", "lock", "-to", public}, {"cloud", "lock", "-to", public, trial, "extra"}, {"cloud", "lock", "-to", "", trial}} {
		if err := cloudcmd.RunWith(nowhere(t), args, strings.NewReader(""), &out); !errors.Is(err, cloudcmd.ErrUsage) {
			t.Errorf("%v: %v, want the usage", args[2:], err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "*"+cloudcmd.PartSuffix)); len(left) != 0 {
		t.Errorf("working copies left behind: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "[md].enc")); len(left) != 0 {
		t.Errorf("a refused lock left files: %v", left)
	}
}

func TestUnlockRefusesAFileThatIsNotCalledWhatItWasLockedAs(t *testing.T) {
	const day = "cam1/2026-12-01/"
	for what, tc := range map[string]struct {
		sealed, saved string
		refused       bool
		note          string
	}{
		"the downloaded name":                   {day + "x.mp4", "x.mp4.enc", false, "Only the file name could be compared"},
		"the storage's own folders":             {day + "x.mp4", "bucket/" + day + "x.mp4.enc", false, ""},
		"another clip's label":                  {"cam2/2026-11-30/20261130T030000.000Z-58750ms.mp4", "x.mp4.enc", true, ""},
		"another camera's folder":               {day + "x.mp4", "cam2/2026-12-01/x.mp4.enc", true, ""},
		"another day's folder":                  {day + "x.mp4", "cam1/2026-11-30/x.mp4.enc", true, ""},
		"a browser's second copy":               {day + "x.mp4", "x.mp4 (1).enc", true, ""},
		"folders of the owner's own":            {day + "x.mp4", "saved/clips/x.mp4.enc", false, "Only the file name could be compared"},
		"a name with no folder, as in a trial":  {"x.mp4", "x.mp4.enc", false, ""},
		"a longer name ending in the same text": {day + "x.mp4", "yx.mp4.enc", true, ""},
	} {
		r := newUnlockRig(t)
		locked := r.lockedUnder(t, tc.sealed, tc.saved, r.key.Public())
		base := tc.sealed[strings.LastIndex(tc.sealed, "/")+1:]
		clip := filepath.Join(filepath.Dir(locked), base)
		var out bytes.Buffer
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", r.keyFile, locked}, strings.NewReader(""), &out)
		if !tc.refused {
			if err != nil {
				t.Errorf("%s: %v", what, err)
				continue
			}
			if got, _ := os.ReadFile(clip); !bytes.Equal(got, r.plain) {
				t.Errorf("%s: the clip is not in %s", what, clip)
			}
			if !strings.Contains(out.String(), `"`+tc.sealed+`"`) || tc.note != "" && !strings.Contains(out.String(), tc.note) || tc.note == "" && strings.Count(out.String(), "\n") != 2 {
				t.Errorf("%s: output = %q", what, out.String())
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: unlocked without a word (%q)", what, out.String())
			continue
		}
		if !strings.Contains(err.Error(), `"`+tc.sealed+`"`) || !strings.Contains(err.Error(), filepath.Base(tc.saved)) ||
			!strings.Contains(err.Error(), "-renamed") || !strings.Contains(err.Error(), "nothing was kept") {
			t.Errorf("%s: %v; want a refusal that shows both names and the way to go ahead", what, err)
		}
		if out.Len() != 0 {
			t.Errorf("%s: the refusal printed %q", what, out.String())
		}
		for _, path := range []string{clip, clip + cloudcmd.PartSuffix, strings.TrimSuffix(locked, ".enc")} {
			if _, statErr := os.Lstat(path); statErr == nil {
				t.Errorf("%s: %s was left behind", what, path)
			}
		}
		r.noSecret(t, what, err.Error())

		if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-renamed", "-key", r.keyFile, locked}, strings.NewReader(""), &out); err != nil {
			t.Errorf("%s, with -renamed: %v", what, err)
			continue
		}
		if got, _ := os.ReadFile(clip); !bytes.Equal(got, r.plain) {
			t.Errorf("%s, with -renamed: the clip is not under the name it was locked as, %s", what, clip)
		}
		if _, statErr := os.Lstat(strings.TrimSuffix(locked, ".enc")); statErr == nil && strings.TrimSuffix(locked, ".enc") != clip {
			t.Errorf("%s, with -renamed: the clip was written under the label of the file that was given", what)
		}
		if !strings.Contains(out.String(), "Unlocked "+locked+" into "+clip) || !strings.Contains(out.String(), `"`+tc.sealed+`"`) || !strings.Contains(out.String(), "you said you renamed or moved it yourself") {
			t.Errorf("%s, with -renamed: output = %q", what, out.String())
		}
	}
}

func TestTheNameInsideALockedFileIsNeverUsedAsAPath(t *testing.T) {
	for _, sealed := range []string{"../../escaped.mp4", "/tmp/escaped.mp4", "cam1/..", "cam1/.hidden.mp4", "cam1/-rf", "cam1/a\\b.mp4", "cam1/a\nb.mp4", "cam1/", "", "cam1/c:d.mp4"} {
		r := newUnlockRig(t)
		inner := filepath.Join(r.dir, "one", "two")
		locked := r.lockedUnder(t, sealed, "one/two/download.enc", r.key.Public())
		before := tree(t, r.dir)
		var out bytes.Buffer
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-renamed", "-key", r.keyFile, locked}, strings.NewReader(""), &out)
		base := sealed[strings.LastIndex(sealed, "/")+1:]
		if base == "escaped.mp4" {
			if err != nil {
				t.Errorf("%q: %v", sealed, err)
			}
			if got, _ := os.ReadFile(filepath.Join(inner, base)); !bytes.Equal(got, r.plain) {
				t.Errorf("%q: the clip is not beside the locked file under the last part of its name", sealed)
			}
			if after := tree(t, r.dir); len(after) != len(before)+1 {
				t.Errorf("%q: files appeared outside the folder of the locked file: %v", sealed, after)
			}
			if !strings.Contains(out.String(), strings.Trim(fmt.Sprintf("%q", sealed), `"`)) {
				t.Errorf("%q: the whole name is not shown: %q", sealed, out.String())
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "-out CLIP-FILE") {
			t.Errorf("%q: %v; want a refusal that asks where the clip should go", sealed, err)
		}
		if err != nil && strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: the refusal passes a line break from the name on to the screen", sealed)
		}
		if after := tree(t, r.dir); len(after) != len(before) {
			t.Errorf("%q: files were written: %v", sealed, after)
		}
		chosen := filepath.Join(r.dir, "chosen.mp4")
		if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-renamed", "-out", chosen, "-key", r.keyFile, locked}, strings.NewReader(""), &out); err != nil {
			t.Errorf("%q with -out: %v", sealed, err)
		}
		if got, _ := os.ReadFile(chosen); !bytes.Equal(got, r.plain) {
			t.Errorf("%q with -out: the clip is not where -out said", sealed)
		}
	}
}

// tree lists every file and folder under dir.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		all = append(all, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestTheUnlockingKeyGivenWhereItsFileBelongsIsNeverRepeated(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	body := strings.TrimPrefix(r.private, lockbox.PrivatePrefix)
	for what, given := range map[string]string{"the whole key": r.private, "the key with a space before it": " " + r.private, "the key without its start": body} {
		var out bytes.Buffer
		err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", given, locked}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("%s after -key was accepted", what)
		}
		if strings.Contains(err.Error(), body) || strings.Contains(out.String(), body) {
			t.Errorf("%s after -key comes back on the screen: %v", what, err)
		}
		if given != body && (!strings.Contains(err.Error(), "the unlocking key itself was given after -key") || !strings.Contains(err.Error(), "command history")) {
			t.Errorf("%s after -key: %v; want it to say what happened and what to do about it", what, err)
		}
		if left, _ := filepath.Glob(filepath.Join(r.dir, "a.mp4*")); len(left) != 1 {
			t.Errorf("%s after -key left files: %v", what, left)
		}
	}
	missing := filepath.Join(r.dir, "no-such-key-file.txt")
	err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", "-key", missing, locked}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "could not be opened") || strings.Contains(err.Error(), missing) {
		t.Errorf("a key file that is not there: %v; want a refusal that does not repeat what was given after -key", err)
	}
}

func TestTheUnlockingKeyIsNotReadFromAKeyboard(t *testing.T) {
	r := newUnlockRig(t)
	locked := r.locked(t, "a.mp4.enc", r.key.Public())
	keyboard, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer keyboard.Close()
	if info, err := keyboard.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		t.Skip("this system has no character device to stand in for a keyboard")
	}
	for _, args := range [][]string{{"cloud", "unlock", locked}, {"cloud", "keynumber"}} {
		var out bytes.Buffer
		err = cloudcmd.RunWith(nowhere(t), args, keyboard, &out)
		if err == nil || !strings.Contains(err.Error(), "-key KEY-FILE") || !strings.Contains(err.Error(), "pipe it in") || !strings.Contains(err.Error(), "stays on the screen") {
			t.Errorf("%v with a keyboard as standard input: %v; want a refusal that says to use a key file or a pipe", args[1], err)
		}
		if out.Len() != 0 {
			t.Errorf("%v with a keyboard as standard input asked for the key: %q", args[1], out.String())
		}
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "a.mp4*")); len(left) != 1 {
		t.Errorf("files were written: %v", left)
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	go func() {
		_, _ = write.WriteString(r.private + "\n")
		write.Close()
	}()
	var out bytes.Buffer
	if err := cloudcmd.RunWith(nowhere(t), []string{"cloud", "unlock", locked}, read, &out); err != nil {
		t.Fatalf("the key piped in: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.dir, "a.mp4")); !bytes.Equal(got, r.plain) {
		t.Error("the clip was not unlocked with the key from the pipe")
	}
	r.noSecret(t, "output", out.String())
}
