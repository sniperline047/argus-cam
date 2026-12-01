package listen_test

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"argus/internal/listen"
)

func TestLoopbackHosts(t *testing.T) {
	got, err := listen.LoopbackHosts("127.0.0.1:8085")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"127.0.0.1:8085", "localhost:8085"}; !slices.Equal(got, want) {
		t.Errorf("hosts = %v, want %v", got, want)
	}
	for _, l := range []string{"0.0.0.0:8080", "192.168.1.5:8080", ":8080", "localhost:8080", "127.0.0.1"} {
		if _, err := listen.LoopbackHosts(l); err == nil {
			t.Errorf("APP_LISTEN=%s was accepted, want only a loopback address with a port", l)
		}
	}
}

func TestParse(t *testing.T) {
	names := []string{"127.0.0.1:8080", "localhost:8080"}

	tcp, err := listen.Parse("127.0.0.1:8085", names, false)
	if err != nil || tcp.Kind != listen.TCP || tcp.Address != "127.0.0.1:8085" || !slices.Equal(tcp.Hosts, []string{"127.0.0.1:8085", "localhost:8085"}) {
		t.Errorf("loopback address: got %+v, %v", tcp, err)
	}
	if _, err := listen.Parse("0.0.0.0:8080", names, true); err == nil {
		t.Error("an address open to the whole network was accepted")
	}

	unix, err := listen.Parse("unix:/run/argus/page.sock", names, false)
	if err != nil || unix.Kind != listen.Unix || unix.Address != "/run/argus/page.sock" || !slices.Equal(unix.Hosts, names) {
		t.Errorf("unix socket: got %+v, %v", unix, err)
	}
	if _, err := listen.Parse("unix:page.sock", names, false); err == nil {
		t.Error("a relative socket path was accepted")
	}
	if _, err := listen.Parse("unix:/run/argus/page.sock", nil, false); err == nil {
		t.Error("a unix socket with no accepted names was accepted")
	}

	off, err := listen.Parse("off", names, true)
	if err != nil || off.Kind != listen.Off {
		t.Errorf("off with remote access: got %+v, %v", off, err)
	}
	if _, err := listen.Parse("off", names, false); err == nil || !strings.Contains(err.Error(), "nothing could reach the app") {
		t.Errorf("off with no remote access: got %v, want a refusal saying nothing could reach the app", err)
	}
	if ln, err := listen.Open(off); ln != nil || err != nil {
		t.Errorf("opening off: got %v, %v; want nothing", ln, err)
	}
}

func privateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUnixSocketServesAndCleansUp(t *testing.T) {
	path := filepath.Join(privateDir(t), "page.sock")
	ln, err := listen.Open(listen.Local{Kind: listen.Unix, Address: path})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("socket mode = %o, want 600", perm)
	}

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.Host)) })}
	go func() { _ = srv.Serve(ln) }()
	client := &http.Client{Transport: &http.Transport{Dial: func(string, string) (net.Conn, error) { return net.Dial("unix", path) }}}
	resp, err := client.Get("http://127.0.0.1:8080/")
	if err != nil {
		t.Fatalf("request over the socket: %v", err)
	}
	resp.Body.Close()

	if _, err := listen.UnixSocket(path); err == nil || !strings.Contains(err.Error(), "already answering") {
		t.Errorf("second copy on a live socket: got %v, want a refusal", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the live socket was removed by the refused second copy: %v", err)
	}

	_ = srv.Close()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("socket still there after closing: %v", err)
	}
}

func TestUnixSocketReplacesStaleSocket(t *testing.T) {
	path := filepath.Join(privateDir(t), "page.sock")
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	_ = old.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("setting up a stale socket: %v", err)
	}

	ln, err := listen.UnixSocket(path)
	if err != nil {
		t.Fatalf("a stale socket was not replaced: %v", err)
	}
	_ = ln.Close()
}

func TestUnixSocketRefusals(t *testing.T) {
	dir := privateDir(t)
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listen.UnixSocket(file); err == nil {
		t.Error("an ordinary file at the socket path was accepted")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep me" {
		t.Errorf("the ordinary file was changed: %q, %v", data, err)
	}

	open := filepath.Join(dir, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := listen.UnixSocket(filepath.Join(open, "page.sock")); err == nil {
		t.Error("a socket in a folder open to every user was accepted")
	}
	if _, err := listen.UnixSocket(filepath.Join(dir, "missing", "page.sock")); err == nil {
		t.Error("a socket in a folder that does not exist was accepted")
	}
}

func TestParseEveryListenForm(t *testing.T) {
	names := []string{"cams.home:80"}
	for _, tc := range []struct {
		listen string
		kind   listen.Kind
		addr   string
		hosts  []string
	}{
		{"127.0.0.1:8080", listen.TCP, "127.0.0.1:8080", []string{"127.0.0.1:8080", "localhost:8080"}},
		{"127.0.0.2:9000", listen.TCP, "127.0.0.2:9000", []string{"127.0.0.2:9000", "localhost:9000"}},
		{"[::1]:8080", listen.TCP, "[::1]:8080", []string{"[::1]:8080", "localhost:8080"}},
		{"unix:/run/argus/../argus/page.sock", listen.Unix, "/run/argus/page.sock", names},
		{"off", listen.Off, "", nil},
	} {
		got, err := listen.Parse(tc.listen, names, true)
		if err != nil {
			t.Errorf("APP_LISTEN=%q was refused: %v", tc.listen, err)
			continue
		}
		if got.Kind != tc.kind || got.Address != tc.addr || !slices.Equal(got.Hosts, tc.hosts) {
			t.Errorf("APP_LISTEN=%q: got %+v, want %s %q %v", tc.listen, got, tc.kind, tc.addr, tc.hosts)
		}
	}

	for _, bad := range []string{
		"", "0.0.0.0:8080", "[::]:8080", "192.168.1.5:8080", "198.51.100.1:8080", "[::ffff:192.168.1.5]:8080",
		"localhost:8080", "argus.local:8080", "127.0.0.1", "127.0.0.1:8080:1", "::1:8080",
		"unix:", "unix:page.sock", "unix:./page.sock", "unix:~/page.sock",
		"OFF", "Off", " off", "off ", " 127.0.0.1:8080", "tcp:127.0.0.1:8080",
	} {
		if got, err := listen.Parse(bad, names, true); err == nil {
			t.Errorf("APP_LISTEN=%q was accepted as %+v", bad, got)
		}
	}
}

func TestParseRefusesBadPorts(t *testing.T) {
	for _, bad := range []string{"127.0.0.1:", "127.0.0.1:0", "127.0.0.1:99999", "127.0.0.1:-1", "127.0.0.1:http", "127.0.0.1:8080 "} {
		if got, err := listen.Parse(bad, nil, true); err == nil {
			t.Errorf("APP_LISTEN=%q was accepted as %+v", bad, got)
		}
	}
}

func TestOffNeedsRemoteAccess(t *testing.T) {
	for _, names := range [][]string{nil, {"cams.home:80"}} {
		if got, err := listen.Parse("off", names, true); err != nil || got.Kind != listen.Off || got.Address != "" || len(got.Hosts) != 0 {
			t.Errorf("off with remote access and names %v: got %+v, %v", names, got, err)
		}
		if _, err := listen.Parse("off", names, false); err == nil {
			t.Errorf("off without remote access and names %v was accepted", names)
		}
	}
	if _, err := listen.Parse("127.0.0.1:8080", nil, false); err != nil {
		t.Errorf("a loopback address without remote access was refused: %v", err)
	}
	if _, err := listen.Parse("unix:/run/argus/page.sock", []string{"cams.home:80"}, false); err != nil {
		t.Errorf("a unix socket without remote access was refused: %v", err)
	}
}

func TestOpenTCPOnLoopback(t *testing.T) {
	ln, err := listen.Open(listen.Local{Kind: listen.TCP, Address: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		t.Errorf("listening on %s, want loopback only", ip)
	}

	busy := ln.Addr().String()
	if again, err := listen.Open(listen.Local{Kind: listen.TCP, Address: busy}); err == nil {
		again.Close()
		t.Errorf("a second listener on the busy address %s was opened", busy)
	}
}

func TestUnixSocketFolderPermissions(t *testing.T) {
	for mode, ok := range map[os.FileMode]bool{
		0o700: true, 0o750: false, 0o770: false, 0o710: false,
		0o701: false, 0o702: false, 0o704: false, 0o755: false, 0o777: false,
	} {
		dir := filepath.Join(privateDir(t), "sockets")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		ln, err := listen.UnixSocket(filepath.Join(dir, "page.sock"))
		if ok && err != nil {
			t.Errorf("folder mode %o was refused: %v", mode, err)
		}
		if !ok && err == nil {
			t.Errorf("folder mode %o is open to other users but was accepted", mode)
		}
		if ln != nil {
			ln.Close()
		}
		_ = os.Chmod(dir, 0o700)
	}
}

func TestUnixSocketIsPrivateWhateverTheUmask(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	path := filepath.Join(privateDir(t), "page.sock")
	ln, err := listen.UnixSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Errorf("%s is not a socket", path)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("socket mode = %o, want 600", perm)
	}
}

func TestUnixSocketCloseRemovesIt(t *testing.T) {
	path := filepath.Join(privateDir(t), "page.sock")
	ln, err := listen.Open(listen.Local{Kind: listen.Unix, Address: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("socket still there after Close: %v", err)
	}
	again, err := listen.UnixSocket(path)
	if err != nil {
		t.Fatalf("listening again after Close: %v", err)
	}
	again.Close()
}

func TestUnixSocketLeavesOtherFilesAlone(t *testing.T) {
	dir := privateDir(t)
	sub := filepath.Join(dir, "a-folder")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := listen.UnixSocket(sub); err == nil {
		t.Error("a folder at the socket path was accepted")
	}
	if info, err := os.Stat(sub); err != nil || !info.IsDir() {
		t.Errorf("the folder at the socket path was changed: %v", err)
	}
}

func TestUnixSocketPathThatIsASymlink(t *testing.T) {
	dir := privateDir(t)
	target := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "stale.sock")
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	_ = old.Close()

	for name, to := range map[string]string{
		"to a file":         target,
		"to a stale socket": stale,
		"dangling":          filepath.Join(dir, "nothing-here"),
	} {
		link := filepath.Join(dir, "link.sock")
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		if ln, err := listen.UnixSocket(link); err == nil {
			ln.Close()
			t.Errorf("symlink %s: a symlink at the socket path was accepted", name)
		} else if !strings.Contains(err.Error(), "not a socket") {
			t.Errorf("symlink %s: error %q, want it refused as not a socket", name, err)
		}
		if got, err := os.Readlink(link); err != nil || got != to {
			t.Errorf("symlink %s was changed: %q, %v", name, got, err)
		}
		_ = os.Remove(link)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep me" {
		t.Errorf("the symlink's target was changed: %q, %v", data, err)
	}
	if _, err := os.Lstat(stale); err != nil {
		t.Errorf("the stale socket behind the symlink was removed: %v", err)
	}
}

func TestUnixSocketRestoresTheUmask(t *testing.T) {
	before := syscall.Umask(0o022)
	defer syscall.Umask(before)
	ln, err := listen.UnixSocket(filepath.Join(privateDir(t), "page.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if now := syscall.Umask(0o022); now != 0o022 {
		t.Errorf("umask after opening the socket = %o, want it put back to 022", now)
	}
}

func TestGroupFolderIsRefusedWithAPlainMessage(t *testing.T) {
	dir := filepath.Join(privateDir(t), "shared")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	_, err := listen.UnixSocket(filepath.Join(dir, "page.sock"))
	if err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Errorf("a 770 folder: got %v, want a refusal telling the owner to chmod 700", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "page.sock")); !os.IsNotExist(err) {
		t.Error("a socket was created in the refused folder")
	}
}
