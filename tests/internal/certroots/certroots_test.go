package certroots_test

import (
	"os"
	"path/filepath"
	"testing"

	"argus/internal/certroots"
)

func env(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

func TestBundleIsTermuxListWhenNothingIsSet(t *testing.T) {
	want := filepath.Join("/data/usr", "etc", "tls", "cert.pem")
	got := certroots.Bundle(env(map[string]string{"PREFIX": "/data/usr"}), func(p string) bool { return p == want })
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBundleLeavesAnOwnersChoiceAlone(t *testing.T) {
	got := certroots.Bundle(env(map[string]string{"PREFIX": "/data/usr", certroots.FileEnv: "/my/list.pem"}), func(string) bool { return true })
	if got != "" {
		t.Fatalf("got %q, want nothing", got)
	}
}

func TestBundleIsNothingOutsideTermuxOrWithoutTheFile(t *testing.T) {
	if got := certroots.Bundle(env(nil), func(string) bool { return true }); got != "" {
		t.Errorf("no PREFIX: got %q", got)
	}
	if got := certroots.Bundle(env(map[string]string{"PREFIX": "/data/usr"}), func(string) bool { return false }); got != "" {
		t.Errorf("file missing: got %q", got)
	}
}

func TestApplySetsTheVariableOnce(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PREFIX", dir)
	t.Setenv(certroots.FileEnv, "")
	if got := certroots.Apply(); got != "" {
		t.Fatalf("no file yet: got %q", got)
	}
	path := filepath.Join(dir, "etc", "tls", "cert.pem")
	writeFile(t, path)
	if got := certroots.Apply(); got != path {
		t.Fatalf("got %q, want %q", got, path)
	}
	if got := certroots.Apply(); got != "" {
		t.Fatalf("second call changed something: %q", got)
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}
