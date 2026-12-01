package web_test

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"argus/web"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func devFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "index.html"), "dev page")
	write(t, filepath.Join(dir, "src", "app.js"), "dev script")
	write(t, filepath.Join(dir, "styles", "base.css"), "dev style")
	write(t, filepath.Join(dir, "manifest.json"), "dev manifest")
	write(t, filepath.Join(dir, "icons", "icon.svg"), "dev icon")
	write(t, filepath.Join(dir, "icons.txt"), "not an icon")
	write(t, filepath.Join(dir, "manifest.json.bak"), "old manifest")
	write(t, filepath.Join(dir, "web.env"), "SECRET=1")
	write(t, filepath.Join(dir, "embed.go"), "package web")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	write(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(dir, "src", "link.js")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func read(t *testing.T, fsys fs.FS, name string) (string, error) {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	return string(b), err
}

func TestEmptyDirServesBuiltInPage(t *testing.T) {
	fsys := web.Files("", true)
	if _, err := read(t, fsys, "index.html"); err != nil {
		t.Fatalf("built-in index.html: %v", err)
	}
	if _, err := read(t, fsys, "embed.go"); err == nil {
		t.Fatal("the built-in copy served embed.go")
	}
}

func TestDevFolderRefusedWhenNotAllowed(t *testing.T) {
	dir := devFolder(t)
	got, err := read(t, web.Files(dir, false), "index.html")
	if err != nil || got == "dev page" {
		t.Fatalf("with allowDev false the dev folder was used: %q %v", got, err)
	}
}

func TestMissingDevFolderFallsBack(t *testing.T) {
	got, err := read(t, web.Files(filepath.Join(t.TempDir(), "nope"), true), "index.html")
	if err != nil || got == "" {
		t.Fatalf("missing folder: %q %v", got, err)
	}
}

func TestDevFolderAllowlist(t *testing.T) {
	fsys := web.Files(devFolder(t), true)
	for name, want := range map[string]string{"index.html": "dev page", "src/app.js": "dev script", "styles/base.css": "dev style",
		"manifest.json": "dev manifest", "icons/icon.svg": "dev icon"} {
		got, err := read(t, fsys, name)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"web.env", "embed.go", "src/link.js", "../web.env", "/etc/hosts", "src/../web.env", "srcx/app.js",
		"icons.txt", "manifest.json.bak", "iconsx/icon.svg", "icons/../web.env"} {
		if _, err := read(t, fsys, name); err == nil {
			t.Errorf("%s was served", name)
		}
	}
}

func TestDevFolderListingsHideOtherFiles(t *testing.T) {
	fsys := web.Files(devFolder(t), true)
	names := func(dir string) []string {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			t.Fatalf("listing %s: %v", dir, err)
		}
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	if got := names("."); !slices.Equal(got, []string{"icons", "index.html", "manifest.json", "src", "styles"}) {
		t.Errorf("top listing: %v", got)
	}
	if got := names("src"); !slices.Equal(got, []string{"app.js"}) {
		t.Errorf("src listing: %v", got)
	}
}

func TestSymlinkedFolderIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "index.html"), "dev page")
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "secret.js"), "secret")
	if err := os.Symlink(elsewhere, filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	if _, err := read(t, web.Files(dir, true), "src/secret.js"); err == nil {
		t.Fatal("a file behind a symlinked folder was served")
	}
}

func TestDevFolderOverHTTP(t *testing.T) {
	srv := httptest.NewServer(http.FileServerFS(web.Files(devFolder(t), true)))
	defer srv.Close()
	get := func(path string) (int, string) {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get("/"); code != 200 || body != "dev page" {
		t.Errorf("/: %d %q", code, body)
	}
	for _, p := range []string{"/web.env", "/embed.go", "/src/link.js", "/..%2fweb.env"} {
		if code, body := get(p); code == 200 || strings.Contains(body, "SECRET") || strings.Contains(body, "outside") {
			t.Errorf("%s: %d %q", p, code, body)
		}
	}
	if _, body := get("/src/"); strings.Contains(body, "link.js") {
		t.Errorf("the src listing shows the symlink: %q", body)
	}
}

func TestLinkInsideTheFolderIsRefusedToo(t *testing.T) {
	dir := devFolder(t)
	if err := os.Symlink(filepath.Join(dir, "src", "app.js"), filepath.Join(dir, "src", "alias.js")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "web.env"), filepath.Join(dir, "styles", "secret.css")); err != nil {
		t.Fatal(err)
	}
	fsys := web.Files(dir, true)
	for _, name := range []string{"src/alias.js", "styles/secret.css"} {
		if got, err := read(t, fsys, name); err == nil {
			t.Errorf("%s was served through a link: %q", name, got)
		}
	}
	if got, err := read(t, fsys, "src/app.js"); err != nil || got != "dev script" {
		t.Errorf("the real file: %q %v", got, err)
	}
}

func TestNamedPipeDoesNotHang(t *testing.T) {
	dir := devFolder(t)
	if err := syscall.Mkfifo(filepath.Join(dir, "src", "pipe.js"), 0o600); err != nil {
		t.Skip("cannot make a named pipe here:", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := read(t, web.Files(dir, true), "src/pipe.js")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a named pipe was served")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("opening a named pipe hung")
	}
}

func TestLinkInTheIconsFolderIsRefused(t *testing.T) {
	dir := devFolder(t)
	if err := os.Symlink(filepath.Join(dir, "web.env"), filepath.Join(dir, "icons", "secret.svg")); err != nil {
		t.Fatal(err)
	}
	if got, err := read(t, web.Files(dir, true), "icons/secret.svg"); err == nil {
		t.Errorf("icons/secret.svg was served through a link: %q", got)
	}
}

func TestBuiltInIconsAndManifest(t *testing.T) {
	for _, name := range []string{"icons/icon.svg", "icons/mark.svg", "icons/icon-32.png", "icons/icon-180.png", "icons/icon-192.png", "icons/icon-512.png"} {
		b, err := fs.ReadFile(web.FS, name)
		if err != nil || len(b) == 0 {
			t.Errorf("%s is not built in: %v", name, err)
			continue
		}
		if strings.HasSuffix(name, ".svg") && !strings.Contains(string(b), `shape-rendering="crispEdges"`) {
			t.Errorf("%s is not drawn with crisp edges", name)
		}
		if strings.HasSuffix(name, ".png") && !strings.HasPrefix(string(b), "\x89PNG\r\n\x1a\n") {
			t.Errorf("%s is not a PNG", name)
		}
	}
	b, err := fs.ReadFile(web.FS, "manifest.json")
	if err != nil {
		t.Fatalf("manifest.json is not built in: %v", err)
	}
	var m struct {
		Name      string `json:"name"`
		ShortName string `json:"short_name"`
		Display   string `json:"display"`
		StartURL  string `json:"start_url"`
		Icons     []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("manifest.json is not valid JSON: %v", err)
	}
	if m.Name != "Argus" || m.ShortName != "Argus" || m.Display != "standalone" || m.StartURL != "/" {
		t.Errorf("manifest = %+v", m)
	}
	sizes := map[string]string{}
	for _, ic := range m.Icons {
		sizes[ic.Sizes] = ic.Src
		if _, err := fs.Stat(web.FS, strings.TrimPrefix(ic.Src, "/")); err != nil {
			t.Errorf("manifest icon %s is not built in", ic.Src)
		}
	}
	if sizes["192x192"] != "/icons/icon-192.png" || sizes["512x512"] != "/icons/icon-512.png" {
		t.Errorf("manifest icons = %v, want 192 and 512", sizes)
	}
	page, _ := fs.ReadFile(web.FS, "index.html")
	for _, want := range []string{`href="/icons/icon.svg"`, `href="/icons/icon-32.png"`, `rel="apple-touch-icon" href="/icons/icon-180.png"`, `rel="manifest" href="/manifest.json"`, `content="style-src 'self'"`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
}
