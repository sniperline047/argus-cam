package roster_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"argus/internal/config"
	"argus/internal/roster"
)

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, part) {
			n++
		}
	}
	return n
}

func three() []config.Camera {
	return []config.Camera{
		{ID: "cam1", Name: "Patio", IP: "192.0.2.1", MAC: "02:00:5e:10:00:01"},
		{ID: "cam2", Name: "Cabin", IP: "192.0.2.2"},
		{ID: "cam3", Name: "Landing", IP: "192.0.2.3", MAC: "02:00:5e:10:00:03"},
	}
}

func open(t *testing.T, path string, l *logs, mutate func(*roster.Options)) *roster.Store {
	t.Helper()
	opt := roster.Options{Path: path, Logf: l.logf}
	if mutate != nil {
		mutate(&opt)
	}
	s, err := roster.Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// filled opens a new list at path and adds the cameras of three to it.
func filled(t *testing.T, path string, l *logs) *roster.Store {
	t.Helper()
	s := open(t, path, l, nil)
	for _, c := range three() {
		if err := s.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func damaged(t *testing.T, path string) []string {
	t.Helper()
	copies, _ := filepath.Glob(path + ".damaged-*")
	return copies
}

func TestAFirstStartHasNoCameras(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	var l logs
	s := open(t, path, &l, nil)
	if len(s.Cameras()) != 0 || len(s.Warnings()) != 0 {
		t.Fatalf("cameras %v, warnings %v; want none of either", s.Cameras(), s.Warnings())
	}
	if l.count("no cameras yet") != 1 || len(l.lines) != 1 {
		t.Errorf("log %q, want only a line saying there are no cameras yet", l.lines)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the list file: %v, mode %v; want it written, mode 600", err, info.Mode().Perm())
	}
	if got := s.NextID(); got != "cam1" {
		t.Errorf("the first camera would be %s, want cam1", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".cameras-*")); len(left) != 0 {
		t.Errorf("half-written files left behind: %v", left)
	}

	var quiet logs
	again := open(t, path, &quiet, nil)
	if len(again.Cameras()) != 0 || len(again.Warnings()) != 0 || len(quiet.lines) != 0 {
		t.Errorf("the next start: cameras %v, warnings %v, log %q; want an empty list and nothing to say", again.Cameras(), again.Warnings(), quiet.lines)
	}
}

// earlierList is a camera list as the version that still kept a Tuya ID and a router link for each camera wrote it.
const earlierList = `{
  "next": 5,
  "cameras": [
    {
      "id": "cam1",
      "name": "Front door",
      "address": "192.0.2.11",
      "hardwareId": "02:00:00:00:00:11",
      "tuyaId": "made-up-tuya-1",
      "router": "router1"
    },
    {
      "id": "cam3",
      "name": "Garage",
      "address": "192.0.2.13",
      "tuyaId": "made-up-tuya-3",
      "router": "router1"
    }
  ]
}
`

func TestAListWrittenByAnEarlierVersionStillLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	if err := os.WriteFile(path, []byte(earlierList), 0o600); err != nil {
		t.Fatal(err)
	}
	var l logs
	s := open(t, path, &l, nil)
	want := []config.Camera{
		{ID: "cam1", Name: "Front door", IP: "192.0.2.11", MAC: "02:00:00:00:00:11"},
		{ID: "cam3", Name: "Garage", IP: "192.0.2.13"},
	}
	if got := s.Cameras(); !slices.Equal(got, want) {
		t.Fatalf("cameras = %+v, want every id, name, address and hardware ID as the file has them: %+v", got, want)
	}
	if got := s.NextID(); got != "cam5" {
		t.Errorf("the next camera would be %s, want cam5 as the file says", got)
	}
	if len(s.Warnings()) != 0 || len(damaged(t, path)) != 0 || len(l.lines) != 0 {
		t.Errorf("a list from an earlier version was treated as damaged or remarked on: warnings %v, kept aside %v, log %q", s.Warnings(), damaged(t, path), l.lines)
	}
	if data, _ := os.ReadFile(path); string(data) != earlierList {
		t.Error("opening the list rewrote the file")
	}

	if err := s.SetAddress("cam3", "192.0.2.33"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "tuyaId") || strings.Contains(string(data), "router") {
		t.Errorf("after the next save the keys that are no longer used are still in the file: %v, %s", err, data)
	}
	want[1].IP = "192.0.2.33"
	again := open(t, path, &l, nil)
	if !slices.Equal(again.Cameras(), want) || again.NextID() != "cam5" || len(again.Warnings()) != 0 {
		t.Errorf("after a save and a restart: cameras %+v, next %s, warnings %v", again.Cameras(), again.NextID(), again.Warnings())
	}
}

func TestAddChangeRemoveAreSavedAndIDsAreNeverReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	var l logs
	s := filled(t, path, &l)
	garage := config.Camera{ID: s.NextID(), Name: "Garage", IP: "192.0.2.9", MAC: "02:00:5e:10:00:09"}
	if err := s.Add(garage); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAddress("cam2", "192.0.2.22"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("cam4"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("cam3"); err != nil {
		t.Fatal(err)
	}
	if got := s.NextID(); got != "cam5" {
		t.Fatalf("after removing cam4 the next camera would be %s, want cam5", got)
	}
	shed := config.Camera{ID: "cam5", Name: "Shed", IP: "192.0.2.10"}
	if err := s.Add(shed); err != nil {
		t.Fatal(err)
	}

	again := open(t, path, &l, nil)
	want := []config.Camera{three()[0], {ID: "cam2", Name: "Cabin", IP: "192.0.2.22"}, shed}
	if got := again.Cameras(); !slices.Equal(got, want) {
		t.Fatalf("after a restart cameras = %+v, want %+v", got, want)
	}
	if got := again.NextID(); got != "cam6" {
		t.Errorf("after a restart the next camera would be %s, want cam6: an id must never come back", got)
	}

	for name, err := range map[string]error{
		"removing an unknown camera": again.Remove("cam3"),
		"moving an unknown camera":   again.SetAddress("cam4", "192.0.2.50"),
		"removing nonsense":          again.Remove("../cam1"),
	} {
		if !errors.Is(err, roster.ErrUnknown) {
			t.Errorf("%s: got %v, want unknown camera", name, err)
		}
	}
	for _, id := range []string{"cam1", "cam5", "cam7", "", "cam06", "garage"} {
		if err := again.Add(config.Camera{ID: id, Name: "Wrong", IP: "192.0.2.60"}); err == nil {
			t.Errorf("a camera was added under the id %q, though the next id is cam6", id)
		}
	}
	if got := again.Cameras(); !slices.Equal(got, want) {
		t.Errorf("refused changes still changed the list: %+v", got)
	}
}

func TestAnIDWithRecordingsLeftOnDiskIsSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	var l logs
	taken := map[string]bool{"cam4": true, "cam5": true}
	filled(t, path, &l)
	s := open(t, path, &l, func(o *roster.Options) { o.Taken = func(id string) bool { return taken[id] } })
	if got := s.NextID(); got != "cam6" {
		t.Fatalf("the next camera would be %s, want cam6", got)
	}
	if err := s.Add(config.Camera{ID: "cam4", Name: "Old", IP: "192.0.2.9"}); err == nil {
		t.Error("a new camera was given an id that still has recordings")
	}
	if err := s.Add(config.Camera{ID: "cam6", Name: "New", IP: "192.0.2.9"}); err != nil {
		t.Fatal(err)
	}
	if got := s.NextID(); got != "cam7" {
		t.Errorf("then the next camera would be %s, want cam7", got)
	}
}

func TestTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	var l logs
	s := open(t, path, &l, nil)
	for i := 1; i <= roster.MaxCameras; i++ {
		if err := s.Add(config.Camera{ID: s.NextID(), Name: fmt.Sprintf("Camera %d", i), IP: fmt.Sprintf("192.0.2.%d", i)}); err != nil {
			t.Fatalf("camera %d: %v", i, err)
		}
	}
	err := s.Add(config.Camera{ID: s.NextID(), Name: "One too many", IP: "192.0.2.99"})
	if !errors.Is(err, roster.ErrFull) || err.Error() != "there are already 16 cameras" {
		t.Fatalf("camera 17: got %v, want %q", err, "there are already 16 cameras")
	}
	if n := len(s.Cameras()); n != roster.MaxCameras {
		t.Errorf("%d cameras, want %d", n, roster.MaxCameras)
	}
	if err := s.Remove("cam3"); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(config.Camera{ID: "cam17", Name: "Fits again", IP: "192.0.2.99"}); err != nil {
		t.Errorf("after removing one: %v", err)
	}
}

func TestADamagedListIsKeptAsideAndNeverEmptiedSilently(t *testing.T) {
	good := `{"next": 9, "cameras": [{"id": "cam7", "name": "Garage", "address": "192.0.2.7"}]}`
	for name, body := range map[string]string{
		"cut short":               good[:40],
		"not JSON":                "cameras: none",
		"empty":                   "",
		"an array":                `[{"id":"cam1"}]`,
		"two lists":               good + good,
		"a bad id":                `{"next": 2, "cameras": [{"id": "garage", "name": "Garage", "address": "192.0.2.7"}]}`,
		"an id with a path":       `{"next": 2, "cameras": [{"id": "../cam1", "name": "Garage", "address": "192.0.2.7"}]}`,
		"an id with a zero":       `{"next": 2, "cameras": [{"id": "cam01", "name": "Garage", "address": "192.0.2.7"}]}`,
		"an id listed twice":      `{"next": 3, "cameras": [{"id": "cam1", "name": "A", "address": "192.0.2.7"}, {"id": "cam1", "name": "B", "address": "192.0.2.8"}]}`,
		"no name":                 `{"next": 2, "cameras": [{"id": "cam1", "name": " ", "address": "192.0.2.7"}]}`,
		"no address":              `{"next": 2, "cameras": [{"id": "cam1", "name": "Garage", "address": ""}]}`,
		"an address with a gap":   `{"next": 2, "cameras": [{"id": "cam1", "name": "Garage", "address": "192.0.2.7 evil"}]}`,
		"a bad hardware address":  `{"next": 2, "cameras": [{"id": "cam1", "name": "Garage", "address": "192.0.2.7", "hardwareId": "patio"}]}`,
		"cameras of another kind": `{"next": 2, "cameras": "none"}`,
	} {
		path := filepath.Join(t.TempDir(), "cameras.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		var l logs
		s := open(t, path, &l, nil)
		if copies := damaged(t, path); len(copies) != 1 {
			t.Errorf("%s: kept-aside copies %v, want one", name, copies)
		} else if kept, _ := os.ReadFile(copies[0]); string(kept) != body {
			t.Errorf("%s: the kept-aside copy is not the damaged file", name)
		}
		warnings := s.Warnings()
		if len(warnings) != 1 || !strings.Contains(warnings[0], "could not be read") || !strings.Contains(warnings[0], "cameras.json.damaged-") {
			t.Fatalf("%s: warnings %q, want one that names the kept-aside file", name, warnings)
		}
		if l.count(warnings[0]) != 1 {
			t.Errorf("%s: the warning is not in the log", name)
		}
		if len(s.Cameras()) != 0 || !strings.Contains(warnings[0], "There are no cameras now") {
			t.Errorf("%s: cameras %+v, warning %q; want none and said so", name, s.Cameras(), warnings[0])
		}
		var saved struct {
			Cameras []json.RawMessage `json:"cameras"`
		}
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Cameras) != 0 {
			t.Errorf("%s: the list in use was not written back: %v, %s", name, err, data)
		}
		var next logs
		if again := open(t, path, &next, nil); len(again.Warnings()) != 0 || len(again.Cameras()) != 0 {
			t.Errorf("%s: the next start warns again or differs: %v", name, again.Warnings())
		}
	}
}

func TestOddButReadableLists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.json")
	body := `{"next": 1, "future": true, "cameras": [
		{"id": "cam2", "name": "  Garage  ", "address": "192.0.2.7", "hardwareId": "02-00-5E-10-00-07", "extra": 1},
		{"id": "cam12", "name": "Shed", "address": "192.0.2.8"}]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var l logs
	s := open(t, path, &l, nil)
	want := []config.Camera{
		{ID: "cam2", Name: "Garage", IP: "192.0.2.7", MAC: "02:00:5e:10:00:07"},
		{ID: "cam12", Name: "Shed", IP: "192.0.2.8"},
	}
	if got := s.Cameras(); !slices.Equal(got, want) {
		t.Fatalf("cameras = %+v, want %+v", got, want)
	}
	if len(s.Warnings()) != 0 || len(damaged(t, path)) != 0 {
		t.Errorf("a readable list was treated as damaged: %v", s.Warnings())
	}
	if got := s.NextID(); got != "cam13" {
		t.Errorf("the next camera would be %s, want cam13 whatever the file's own count says", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 || l.count("now private") != 1 {
		t.Errorf("a list other users could read: mode %v, log %q; want it made private and said", info.Mode().Perm(), l.lines)
	}
}

func TestAFailedSaveLeavesTheListAsItWas(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cameras.json")
	var l logs
	s := filled(t, path, &l)
	before, _ := os.ReadFile(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	for name, err := range map[string]error{
		"add":    s.Add(config.Camera{ID: "cam4", Name: "Garage", IP: "192.0.2.9"}),
		"move":   s.SetAddress("cam1", "192.0.2.77"),
		"remove": s.Remove("cam2"),
	} {
		if err == nil {
			t.Errorf("%s: saving into a folder that cannot be written was reported as done", name)
		}
	}
	if !slices.Equal(s.Cameras(), three()) || s.NextID() != "cam4" {
		t.Errorf("after failed saves the list in use is %+v, next %s; want it unchanged", s.Cameras(), s.NextID())
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("after failed saves the file changed")
	}
}

func TestNumber(t *testing.T) {
	for id, want := range map[string]int{"cam1": 1, "cam16": 16, "cam120": 120} {
		if n, ok := roster.Number(id); !ok || n != want {
			t.Errorf("%s: got %d, %v", id, n, ok)
		}
	}
	for _, id := range []string{"", "cam", "cam0", "cam01", "cam-1", "cam1 ", "Cam1", "cam1/..", "camera1", "cam1e3", "cam99999999999999999999"} {
		if n, ok := roster.Number(id); ok {
			t.Errorf("%q was read as camera %d", id, n)
		}
	}
}
