package aside_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/aside"
)

func TestMoveKeepsOnlyTheNewestThree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	var names []string
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(path, []byte{byte('a' + i)}, 0o600); err != nil {
			t.Fatal(err)
		}
		to, err := aside.Move(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(filepath.Base(to), "settings.json.damaged-") {
			t.Errorf("kept as %s", to)
		}
		names = append(names, to)
		time.Sleep(2 * time.Millisecond)
	}
	left, _ := filepath.Glob(path + ".damaged-*")
	if len(left) != aside.Keep {
		t.Fatalf("%d copies left, want %d", len(left), aside.Keep)
	}
	for _, n := range names[2:] {
		if _, err := os.Stat(n); err != nil {
			t.Errorf("a newer copy %s was removed", filepath.Base(n))
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the damaged file is still in place")
	}
	if _, err := aside.Move(filepath.Join(dir, "missing")); err == nil {
		t.Error("moving a missing file succeeded")
	}
}
