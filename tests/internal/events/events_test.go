package events_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/events"
)

func open(t *testing.T, path string, max int64) *events.Store {
	t.Helper()
	s, err := events.Open(path, max, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *events.Store, e events.Event) events.Event {
	t.Helper()
	out, err := s.Add(e)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func ids(list []events.Event) []uint64 {
	var out []uint64
	for _, e := range list {
		out = append(out, e.ID)
	}
	return out
}

func TestAddQueryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	day1 := time.Date(2026, 11, 29, 23, 30, 0, 0, time.UTC)
	day2 := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	add(t, s, events.Event{Time: day1, Kind: events.Offline, Camera: "cam1", Detail: "Patio stopped answering"})
	add(t, s, events.Event{Time: day2, Kind: events.Online, Camera: "cam1"})
	add(t, s, events.Event{Time: day2, Kind: events.DiskLow})
	last := add(t, s, events.Event{Time: day2.Add(time.Hour), Kind: events.Motion, Camera: "cam2"})
	if last.ID != 4 {
		t.Errorf("fourth event = %+v, want id 4", last)
	}
	if _, err := s.Add(events.Event{Kind: "explosion"}); err == nil {
		t.Error("an unknown kind was recorded")
	}

	check := func(s *events.Store, q events.Query, want ...uint64) {
		t.Helper()
		got, err := s.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(ids(got)) != fmt.Sprint(want) {
			t.Errorf("query %+v = %v, want %v", q, ids(got), want)
		}
	}
	for _, store := range []*events.Store{s, open(t, path, 1<<20)} {
		check(store, events.Query{}, 4, 3, 2, 1)
		check(store, events.Query{Camera: "cam1"}, 2, 1)
		check(store, events.Query{Kind: events.DiskLow}, 3)
		check(store, events.Query{Day: "2026-11-29"}, 1)
		check(store, events.Query{Day: "2026-11-30", Camera: "cam1"}, 2)
		check(store, events.Query{Limit: 2}, 4, 3)
		check(store, events.Query{Limit: 2, Before: 3}, 2, 1)
	}
	if _, err := s.Query(events.Query{Day: "30/11/2026"}); err == nil {
		t.Error("a badly written day was accepted")
	}
	if _, err := s.Query(events.Query{Kind: "nope"}); err == nil {
		t.Error("an unknown kind was accepted in a query")
	}

	again := open(t, path, 1<<20)
	if e := add(t, again, events.Event{Kind: events.Motion}); e.ID != 5 {
		t.Errorf("after reopening the next id is %d, want 5", e.ID)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("event file mode = %o, want 600", perm)
	}
}

func TestTimeIsFilledIn(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.jsonl"), 1<<20)
	before := time.Now()
	e := add(t, s, events.Event{Kind: events.Motion})
	if e.Time.Before(before.Add(-time.Second)) || e.Time.After(time.Now().Add(time.Second)) || e.Time.Location() != time.UTC {
		t.Errorf("time = %v, want now, in UTC", e.Time)
	}
}

func TestDayUsesTheLocalTimeZone(t *testing.T) {
	zone := time.FixedZone("UTC+5", 5*3600)
	s, err := events.Open(filepath.Join(t.TempDir(), "events.jsonl"), 1<<20, zone)
	if err != nil {
		t.Fatal(err)
	}
	add(t, s, events.Event{Time: time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC), Kind: events.Motion})
	got, _ := s.Query(events.Query{Day: "2026-11-30"})
	if len(got) != 1 {
		t.Errorf("21:00 UTC is the 30th at UTC+5, but the 30th returned %d events", len(got))
	}
	got, _ = s.Query(events.Query{Day: "2026-11-29"})
	if len(got) != 0 {
		t.Errorf("the 29th returned %d events, want none", len(got))
	}
}

func TestCapDropsTheOldestHalf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 2000)
	for i := 0; i < 60; i++ {
		add(t, s, events.Event{Kind: events.Motion, Camera: "cam1", Detail: "some movement seen near the door"})
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 2000 {
			t.Fatalf("after %d events the file is %d bytes, past the 2000-byte cap", i+1, info.Size())
		}
	}
	got, _ := s.Query(events.Query{Limit: events.MaxLimit})
	if len(got) == 0 || got[0].ID != 60 {
		t.Fatalf("newest event = %v, want 60 kept", ids(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].ID != got[i-1].ID-1 {
			t.Fatalf("kept events are not one unbroken run of the newest: %v", ids(got))
		}
	}
	if len(got) >= 60 {
		t.Error("nothing was dropped")
	}
	again := open(t, path, 2000)
	got2, _ := again.Query(events.Query{Limit: events.MaxLimit})
	if fmt.Sprint(ids(got2)) != fmt.Sprint(ids(got)) {
		t.Error("the file and the memory copy disagree after dropping")
	}

	tiny := open(t, filepath.Join(t.TempDir(), "tiny.jsonl"), 10)
	add(t, tiny, events.Event{Kind: events.Motion})
	add(t, tiny, events.Event{Kind: events.Motion})
	if got, _ := tiny.Query(events.Query{}); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("an event larger than the cap: kept %v, want only the newest", ids(got))
	}
}

func TestDamagedLinesAreSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := `{"id":1,"time":"2026-11-30T08:00:00Z","kind":"offline","camera":"cam1"}
not json
{"id":2,"time":"2026-11-30T08:01:00Z","kind":"unheard-of"}
{"id":3,"time":"2026-11-30T08:02:00Z","kind":"online","camera":"cam1"}
{"id":4,"time":"2026-11-30T08:0`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 1<<20)
	got, _ := s.Query(events.Query{})
	if fmt.Sprint(ids(got)) != "[3 1]" {
		t.Errorf("loaded %v, want the two readable events", ids(got))
	}
	if e := add(t, s, events.Event{Kind: events.Motion}); e.ID != 5 {
		t.Errorf("next id = %d, want 5 (past the id 4 in the half-written line)", e.ID)
	}
	info, _ := os.Stat(path)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o after opening, want 600", perm)
	}
	if _, err := events.Open(path, 0, nil); err == nil {
		t.Error("a zero size cap was accepted")
	}
}

func TestConcurrentAdds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				if _, err := s.Add(events.Event{Kind: events.Motion}); err != nil {
					t.Error(err)
				}
				_, _ = s.Query(events.Query{Limit: 5})
			}
		}()
	}
	wg.Wait()
	got, _ := open(t, path, 1<<20).Query(events.Query{Limit: events.MaxLimit})
	seen := map[uint64]bool{}
	for _, e := range got {
		seen[e.ID] = true
	}
	if len(got) != 200 || len(seen) != 200 {
		t.Errorf("after 200 concurrent adds the file has %d events, %d distinct ids", len(got), len(seen))
	}
}

func query(t *testing.T, s *events.Store, q events.Query) []uint64 {
	t.Helper()
	got, err := s.Query(q)
	if err != nil {
		t.Fatalf("query %+v: %v", q, err)
	}
	return ids(got)
}

func noTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".events-") {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
}

func TestIDsKeepGrowingAcrossDropsAndRestarts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	var last uint64
	for round := range 4 {
		s := open(t, path, 1500)
		for range 30 {
			e := add(t, s, events.Event{Kind: events.Motion, Camera: "cam1", Detail: "movement by the gate"})
			if e.ID <= last {
				t.Fatalf("round %d: id %d after %d, want ever increasing ids", round, e.ID, last)
			}
			last = e.ID
		}
	}
	if last != 120 {
		t.Errorf("last id = %d, want 120 with no gaps or reuse", last)
	}
	got := query(t, open(t, path, 1500), events.Query{Limit: events.MaxLimit})
	if len(got) == 0 || got[0] != 120 {
		t.Errorf("after restarts the newest kept event is %v, want 120", got)
	}
	noTempFiles(t, dir)
}

func TestDroppingKeepsTheFilePrivateAndLeavesNoTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 600)
	for range 40 {
		add(t, s, events.Event{Kind: events.Offline, Camera: "cam2"})
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("event file mode = %o, want 600", perm)
		}
		if info.Size() > 600 {
			t.Fatalf("event file is %d bytes, past the cap", info.Size())
		}
	}
	noTempFiles(t, dir)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Error("the event file does not end with a whole line")
	}
	var lines int
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		var e events.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Errorf("a line in the file is not readable: %q", line)
		}
		lines++
	}
	if got := query(t, s, events.Query{Limit: events.MaxLimit}); len(got) != lines {
		t.Errorf("memory holds %d events, the file %d lines", len(got), lines)
	}
}

func TestHalfWrittenLastLineIsMendedOnOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := `{"id":7,"time":"2026-11-30T08:00:00Z","kind":"offline","camera":"cam1"}
{"id":8,"time":"2026-11-30T08:0`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 1<<20)
	e := add(t, s, events.Event{Kind: events.Online, Camera: "cam1"})
	if e.ID != 9 {
		t.Errorf("next id = %d, want 9 (past the id in the half-written line, so ids never repeat)", e.ID)
	}
	if got := query(t, open(t, path, 1<<20), events.Query{}); fmt.Sprint(got) != "[9 7]" {
		t.Errorf("after reopening: %v, want the new event on a line of its own after the old one", got)
	}
}

func TestDamagedLinesInTheMiddle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := `{"id":1,"time":"2026-11-30T08:00:00Z","kind":"motion"}
{"id":0,"time":"2026-11-30T08:00:30Z","kind":"motion"}
{"id":-4,"kind":"motion"}

{"id":2,"time":"2026-11-30T08:01:00Z","kind":"motion"}garbage
{"time":"2026-11-30T08:01:30Z","kind":"motion"}
{"id":3,"time":"2026-11-30T08:02:00Z","kind":"offline","camera":"cam1"}
` + "\x00\x00\x00\n" + `{"id":4,"time":"2026-11-30T08:03:00Z","kind":"online","camera":"cam1"}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 1<<20)
	if got := query(t, s, events.Query{}); fmt.Sprint(got) != "[4 3 1]" {
		t.Errorf("loaded %v, want only the three readable events", got)
	}
}

func TestVeryLongEventSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 64<<20)
	add(t, s, events.Event{Kind: events.Motion, Detail: strings.Repeat("x", 1<<20+10)})
	add(t, s, events.Event{Kind: events.Online, Camera: "cam1"})
	if got := query(t, open(t, path, 64<<20), events.Query{}); fmt.Sprint(got) != "[2 1]" {
		t.Errorf("after reopening: %v, want both events", got)
	}
}

func TestDaysAroundMidnightAndDaylightSaving(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database on this machine")
	}
	s, err := events.Open(filepath.Join(t.TempDir(), "events.jsonl"), 1<<20, ny)
	if err != nil {
		t.Fatal(err)
	}
	at := func(y int, m time.Month, d, h, min, sec int) time.Time { return time.Date(y, m, d, h, min, sec, 0, ny) }
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 3, 7, 23, 59, 59)})
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 3, 8, 0, 0, 0)})
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 3, 8, 3, 30, 0)})
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 3, 8, 23, 59, 59)})
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 3, 9, 0, 0, 0)})
	add(t, s, events.Event{Kind: events.Motion, Time: time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)})
	add(t, s, events.Event{Kind: events.Motion, Time: time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)})
	add(t, s, events.Event{Kind: events.Motion, Time: at(2026, 11, 1, 23, 59, 59)})
	add(t, s, events.Event{Kind: events.Motion, Time: time.Date(2026, 11, 2, 4, 59, 59, 0, time.UTC)})

	for day, want := range map[string]string{
		"2026-03-07": "[1]",
		"2026-03-08": "[4 3 2]",
		"2026-03-09": "[5]",
		"2026-11-01": "[9 8 7 6]",
		"2026-11-02": "[]",
	} {
		if got := query(t, s, events.Query{Day: day}); fmt.Sprint(got) != want {
			t.Errorf("day %s in New York = %v, want %v", day, got, want)
		}
	}
	for _, bad := range []string{"2026-02-30", "2026-13-01", "2026-3-8", " 2026-03-08", "2026-03-08T00:00:00Z", "today"} {
		if _, err := s.Query(events.Query{Day: bad}); err == nil {
			t.Errorf("day %q was accepted", bad)
		}
	}
}

func TestBeforeCursorAtTheEdges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	for range 5 {
		add(t, s, events.Event{Kind: events.Motion})
	}
	for before, want := range map[uint64]string{
		1:       "[]",
		2:       "[1]",
		5:       "[4 3 2 1]",
		6:       "[5 4 3 2 1]",
		1 << 40: "[5 4 3 2 1]",
	} {
		if got := query(t, s, events.Query{Before: before}); fmt.Sprint(got) != want {
			t.Errorf("before %d = %v, want %v", before, got, want)
		}
	}

	small := open(t, filepath.Join(t.TempDir(), "small.jsonl"), 700)
	for range 20 {
		add(t, small, events.Event{Kind: events.Motion})
	}
	kept := query(t, small, events.Query{Limit: events.MaxLimit})
	oldest := kept[len(kept)-1]
	if oldest <= 1 {
		t.Fatalf("nothing was dropped (oldest kept %d), so the test proved nothing", oldest)
	}
	if got := query(t, small, events.Query{Before: oldest - 1}); len(got) != 0 {
		t.Errorf("before an id that was dropped = %v, want nothing", got)
	}
	if got := query(t, small, events.Query{Before: oldest}); len(got) != 0 {
		t.Errorf("before the oldest kept id = %v, want nothing", got)
	}
}

func TestLimits(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.jsonl"), 1<<30)
	for range events.MaxLimit + 50 {
		add(t, s, events.Event{Kind: events.Motion})
	}
	for limit, want := range map[int]int{
		0:                   events.DefaultLimit,
		-1:                  events.DefaultLimit,
		-1 << 40:            events.DefaultLimit,
		1:                   1,
		events.MaxLimit:     events.MaxLimit,
		events.MaxLimit + 1: events.MaxLimit,
		int(^uint(0) >> 1):  events.MaxLimit,
		events.DefaultLimit: events.DefaultLimit,
	} {
		if got := query(t, s, events.Query{Limit: limit}); len(got) != want {
			t.Errorf("limit %d returned %d events, want %d", limit, len(got), want)
		}
	}
	if got := query(t, s, events.Query{Limit: 3}); fmt.Sprint(got) != fmt.Sprint([]uint64{1050, 1049, 1048}) {
		t.Errorf("limit 3 = %v, want the three newest", got)
	}
}

func TestEmptyStoreAnswersWithAnEmptyList(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.jsonl"), 1<<20)
	got, err := s.Query(events.Query{Camera: "cam1"})
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty store: %v, %v; want an empty list, not nothing", got, err)
	}
	for _, bad := range []events.Kind{"", "MOTION", "router-down", "router_down", "router_up"} {
		if _, err := s.Add(events.Event{Kind: bad}); err == nil {
			t.Errorf("kind %q was recorded", bad)
		}
	}
	if got := query(t, s, events.Query{}); len(got) != 0 {
		t.Errorf("refused events were stored: %v", got)
	}
}

func TestStoredTimesAreUTCAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	when := time.Date(2026, 11, 30, 21, 15, 3, 0, time.FixedZone("UTC+5:30", 19800))
	e := add(t, s, events.Event{Kind: events.Motion, Time: when, Camera: "cam3", Detail: "Back yard"})
	if !e.Time.Equal(when) || e.Time.Location() != time.UTC {
		t.Errorf("stored time %v, want %v in UTC", e.Time, when)
	}
	got, err := open(t, path, 1<<20).Query(events.Query{})
	if err != nil || len(got) != 1 {
		t.Fatalf("reopened: %v, %v", got, err)
	}
	if r := got[0]; !r.Time.Equal(when) || r.Camera != "cam3" || r.Detail != "Back yard" || r.Kind != events.Motion {
		t.Errorf("reopened event = %+v, want every field kept", r)
	}
}

func TestConcurrentAddsAndQueriesWhileDropping(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	s := open(t, path, 3000)
	var wg sync.WaitGroup
	var mu sync.Mutex
	added := map[uint64]bool{}
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				e, err := s.Add(events.Event{Kind: events.Offline, Camera: "cam1"})
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				if added[e.ID] {
					t.Errorf("id %d handed out twice", e.ID)
				}
				added[e.ID] = true
				mu.Unlock()
				got, err := s.Query(events.Query{Limit: 20})
				if err != nil {
					t.Error(err)
					return
				}
				for i := 1; i < len(got); i++ {
					if got[i].ID >= got[i-1].ID {
						t.Errorf("query is not newest first: %v", ids(got))
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if len(added) != 320 {
		t.Errorf("%d distinct ids handed out, want 320", len(added))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 3000 {
		t.Errorf("file is %d bytes, past the cap", info.Size())
	}
	mem := query(t, s, events.Query{Limit: events.MaxLimit})
	disk := query(t, open(t, path, 3000), events.Query{Limit: events.MaxLimit})
	if fmt.Sprint(mem) != fmt.Sprint(disk) || len(mem) == 0 || mem[0] != 320 {
		t.Errorf("memory %v and file %v disagree, or the newest event 320 is missing", mem, disk)
	}
	noTempFiles(t, dir)
}

func TestOpenRefusesWhatItCannotUse(t *testing.T) {
	if _, err := events.Open(filepath.Join(t.TempDir(), "events.jsonl"), -5, nil); err == nil {
		t.Error("a negative size cap was accepted")
	}
	if _, err := events.Open(filepath.Join(t.TempDir(), "missing", "events.jsonl"), 1<<20, nil); err == nil {
		t.Error("an event list in a missing folder was accepted")
	}
	dir := t.TempDir()
	if _, err := events.Open(dir, 1<<20, nil); err == nil {
		t.Error("a folder was accepted as the event file")
	}
}

func eventLine(id int) string {
	return fmt.Sprintf(`{"id":%d,"time":"2026-11-30T08:%02d:00Z","kind":"motion","camera":"cam1"}`+"\n", id, id%60)
}

func TestOverLongJunkLineLosesNothingAndIsKeptAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	var body strings.Builder
	for i := 1; i <= 5; i++ {
		body.WriteString(eventLine(i))
	}
	body.WriteString(strings.Repeat("\x00", 2<<20) + "\n")
	for i := 6; i <= 10; i++ {
		body.WriteString(eventLine(i))
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged []string
	s, err := events.OpenLogged(path, 64<<20, time.UTC, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	if got := query(t, s, events.Query{Limit: events.MaxLimit}); fmt.Sprint(got) != "[10 9 8 7 6 5 4 3 2 1]" {
		t.Errorf("events after a 2 MB junk line: %v, want all ten", got)
	}
	matches, _ := filepath.Glob(path + ".damaged-*")
	if len(matches) != 1 {
		t.Fatalf("damaged copies = %v, want one", matches)
	}
	if info, _ := os.Stat(matches[0]); info.Size() != int64(body.Len()) {
		t.Errorf("the damaged copy is %d bytes, want the untouched original of %d", info.Size(), body.Len())
	}
	if len(s.Warnings()) != 1 || len(logged) != 1 || !strings.Contains(logged[0], "unreadable line") {
		t.Errorf("warnings %v, log %v", s.Warnings(), logged)
	}
	if e := add(t, s, events.Event{Kind: events.Motion}); e.ID != 11 {
		t.Errorf("next id = %d, want 11", e.ID)
	}
	if got := query(t, open(t, path, 64<<20), events.Query{Limit: events.MaxLimit}); len(got) != 11 {
		t.Errorf("after reopening the clean file: %d events, want 11", len(got))
	}
}

func TestIdsNeverGoBackwards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := eventLine(3) + `{"id":40,"time":"broken"` + "\n" + eventLine(5)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 1<<20)
	if e := add(t, s, events.Event{Kind: events.Motion}); e.ID != 41 {
		t.Errorf("next id = %d, want 41, past the id in the damaged line", e.ID)
	}
	out := query(t, s, events.Query{})
	if fmt.Sprint(out) != "[41 5 3]" {
		t.Errorf("order = %v, want newest id first", out)
	}
}

func TestOpenAppliesTheCapAndFixesTheMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var body strings.Builder
	for i := 1; i <= 200; i++ {
		body.WriteString(eventLine(i))
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	var logged []string
	s, err := events.OpenLogged(path, 4000, time.UTC, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Size() > 4000 {
		t.Errorf("after opening with a 4000-byte cap the file is %d bytes", info.Size())
	}
	if info.Mode().Perm() != 0o600 || len(logged) != 1 || !strings.Contains(logged[0], "now private") {
		t.Errorf("mode %o, log %v; want 600 and one line", info.Mode().Perm(), logged)
	}
	if got := query(t, s, events.Query{Limit: 1}); len(got) != 1 || got[0] != 200 {
		t.Errorf("newest kept = %v, want 200", got)
	}
}

func TestOpeningACleanFileDoesNotRewriteIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(eventLine(1)+eventLine(2)), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	open(t, path, 1<<20)
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Error("opening a clean file rewrote it")
	}
}

func TestTimesAreWholeSeconds(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.jsonl"), 1<<20)
	e := add(t, s, events.Event{Kind: events.Motion, Time: time.Date(2026, 11, 30, 8, 0, 0, 999_000_000, time.UTC)})
	if e.Time.Nanosecond() != 0 {
		t.Errorf("time = %v, want whole seconds", e.Time)
	}
}

func TestEndIsAppendedAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	start := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	e := add(t, s, events.Event{Time: start, Kind: events.Motion, Camera: "cam1"})
	add(t, s, events.Event{Time: start.Add(time.Second), Kind: events.Offline, Camera: "cam2"})
	before, _ := os.ReadFile(path)
	if err := s.SetEnd(e.ID, start.Add(42*time.Second+300*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), string(before)) {
		t.Error("recording an end rewrote earlier lines instead of appending")
	}
	for _, store := range []*events.Store{s, open(t, path, 1<<20)} {
		got, _ := store.Query(events.Query{Kind: events.Motion})
		if len(got) != 1 || got[0].End == nil || !got[0].End.Equal(start.Add(42*time.Second)) || !got[0].Time.Equal(start) {
			t.Errorf("motion event = %+v, want its end in whole seconds", got)
		}
		if all, _ := store.Query(events.Query{}); len(all) != 2 {
			t.Errorf("%d events, want 2 (the end is not a new event)", len(all))
		}
	}
	if err := s.SetEnd(999, start); err == nil {
		t.Error("an end for an unknown event was accepted")
	}
	old := `{"id":1,"time":"2026-11-30T08:00:00Z","kind":"motion","camera":"cam1"}` + "\n"
	p2 := filepath.Join(t.TempDir(), "old.jsonl")
	_ = os.WriteFile(p2, []byte(old), 0o600)
	if got, _ := open(t, p2, 1<<20).Query(events.Query{}); len(got) != 1 || got[0].End != nil {
		t.Errorf("an old line without an end: %+v", got)
	}
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestEndTimeIsOneEventPerID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	start := time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)
	motionEv := add(t, s, events.Event{Kind: events.Motion, Camera: "cam1", Time: start})
	other := add(t, s, events.Event{Kind: events.Offline, Camera: "cam2", Time: start.Add(time.Minute)})
	if err := s.SetEnd(motionEv.ID, start.Add(90*time.Second+400*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n := len(lines(t, path)); n != 3 {
		t.Errorf("the file has %d lines, want the end appended as a third", n)
	}
	for _, store := range []*events.Store{s, open(t, path, 1<<20)} {
		got := query(t, store, events.Query{})
		if fmt.Sprint(got) != fmt.Sprint([]uint64{other.ID, motionEv.ID}) {
			t.Fatalf("events = %v, want each id once", got)
		}
		list, _ := store.Query(events.Query{Kind: events.Motion})
		if len(list) != 1 || list[0].End == nil || !list[0].End.Equal(start.Add(90*time.Second)) || !list[0].Time.Equal(start) {
			t.Errorf("motion event = %+v, want its start kept and its end to the second", list[0])
		}
		if list[0].Camera != "cam1" || list[0].Kind != events.Motion {
			t.Errorf("the end line lost the event's details: %+v", list[0])
		}
	}
	if err := s.SetEnd(motionEv.ID, start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if list, _ := open(t, path, 1<<20).Query(events.Query{Kind: events.Motion}); !list[0].End.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("a second end: %+v, want the last one written", list[0])
	}
	if err := s.SetEnd(999, start); err == nil {
		t.Error("an end for an event that does not exist was accepted")
	}
	if n := len(lines(t, path)); n != 4 {
		t.Errorf("a refused end changed the file: %d lines", n)
	}
}

func TestOldFilesWithoutEndsStillRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := `{"id":1,"time":"2026-11-30T04:00:00Z","kind":"motion","camera":"cam1"}
{"id":2,"time":"2026-11-30T04:05:00Z","kind":"offline","camera":"cam2","detail":"Cabin stopped answering"}
{"id":1,"time":"2026-11-30T04:00:00Z","kind":"motion","camera":"cam1","end":"2026-11-30T04:01:10Z"}
{"id":3,"time":"2026-11-30T04:06:00Z","kind":"motion","camera":"cam2"}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := events.OpenLogged(path, 1<<20, time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := s.Warnings(); len(w) != 0 {
		t.Errorf("a good file with an end line gave warnings: %v", w)
	}
	got, _ := s.Query(events.Query{})
	if len(got) != 3 {
		t.Fatalf("events = %+v, want three", got)
	}
	byID := map[uint64]events.Event{}
	for _, e := range got {
		byID[e.ID] = e
	}
	if byID[1].End == nil || byID[1].End.Format(time.RFC3339) != "2026-11-30T04:01:10Z" {
		t.Errorf("event 1 = %+v, want the end from its later line", byID[1])
	}
	if byID[2].End != nil || byID[2].Detail != "Cabin stopped answering" {
		t.Errorf("an instant event = %+v, want no end and its detail kept", byID[2])
	}
	if byID[3].End != nil {
		t.Errorf("event 3 left without an end after a crash = %+v, want it still open (no end), not a zero time", byID[3])
	}
	data, _ := json.Marshal(byID[3])
	if strings.Contains(string(data), "end") || strings.Contains(string(data), "0001-01-01") {
		t.Errorf("an open event is written as %s, want no end field", data)
	}
	if e := add(t, s, events.Event{Kind: events.Motion}); e.ID != 4 {
		t.Errorf("next id = %d, want 4", e.ID)
	}
}

func TestCapRewriteKeepsTheLatestLinePerID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	s := open(t, path, 4000)
	start := time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)
	var last uint64
	for i := range 40 {
		e := add(t, s, events.Event{Kind: events.Motion, Camera: "cam1", Time: start.Add(time.Duration(i) * time.Minute)})
		if err := s.SetEnd(e.ID, e.Time.Add(30*time.Second)); err != nil {
			t.Fatal(err)
		}
		last = e.ID
	}
	open1 := add(t, s, events.Event{Kind: events.Motion, Camera: "cam1", Time: start.Add(time.Hour)})
	seen := map[string]bool{}
	for _, l := range lines(t, path) {
		var e events.Event
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("unreadable line %q", l)
		}
		if e.ID < last-5 {
			key := fmt.Sprint(e.ID)
			if seen[key] {
				t.Errorf("after a rewrite id %d has two lines", e.ID)
			}
			seen[key] = true
		}
	}
	again := open(t, path, 4000)
	got, _ := again.Query(events.Query{Limit: events.MaxLimit})
	if len(got) == 0 || got[0].ID != open1.ID || got[0].End != nil {
		t.Fatalf("newest = %+v, want the open event %d with no end", got, open1.ID)
	}
	for _, e := range got[1:] {
		if e.End == nil || !e.End.Equal(e.Time.Add(30*time.Second)) {
			t.Errorf("event %d lost its end in the rewrite: %+v", e.ID, e)
		}
	}
	noTempFiles(t, dir)
}

func TestEndsDoNotGrowTheFilePastItsCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 3000)
	e := add(t, s, events.Event{Kind: events.Motion, Camera: "cam1"})
	for i := range 200 {
		if err := s.SetEnd(e.ID, e.Time.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if info, _ := os.Stat(path); info.Size() > 3000 {
		t.Errorf("the event file is %d bytes, past its 3000-byte cap", info.Size())
	}
}

func TestEndsUnderConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := open(t, path, 1<<20)
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 30 {
				e, err := s.Add(events.Event{Kind: events.Motion, Camera: fmt.Sprintf("cam%d", w)})
				if err != nil {
					t.Error(err)
					return
				}
				if i%2 == 0 {
					if err := s.SetEnd(e.ID, e.Time.Add(time.Minute)); err != nil {
						t.Error(err)
					}
				}
				_, _ = s.Query(events.Query{Limit: 10})
			}
		}()
	}
	wg.Wait()
	got, _ := open(t, path, 1<<20).Query(events.Query{Limit: events.MaxLimit})
	if len(got) != 180 {
		t.Errorf("%d events after reopening, want 180", len(got))
	}
	ended := 0
	for _, e := range got {
		if e.End != nil {
			ended++
		}
	}
	if ended != 90 {
		t.Errorf("%d events have an end, want 90", ended)
	}
}

func TestOpenMotionEventsAreClosedAtStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	open, _ := s.Add(events.Event{Kind: events.Motion, Camera: "cam1", Time: at})
	ended, _ := s.Add(events.Event{Kind: events.Motion, Camera: "cam1", Time: at.Add(time.Minute)})
	_ = s.SetEnd(ended.ID, at.Add(2*time.Minute))
	_, _ = s.Add(events.Event{Kind: events.Offline, Camera: "cam1", Time: at.Add(3 * time.Minute)})
	again, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.CloseUnended(); err != nil {
		t.Fatal(err)
	}
	list, _ := again.Query(events.Query{})
	for _, e := range list {
		switch e.ID {
		case open.ID:
			if e.End == nil || !e.End.Equal(e.Time) || !e.EndUnknown {
				t.Errorf("an open motion event after a restart: end %v, endUnknown %v; want end = start and endUnknown", e.End, e.EndUnknown)
			}
		case ended.ID:
			if e.EndUnknown || e.End == nil || !e.End.Equal(at.Add(2*time.Minute)) {
				t.Errorf("an ended motion event was changed: %+v", e)
			}
		default:
			if e.End != nil || e.EndUnknown {
				t.Errorf("an instant event was given an end: %+v", e)
			}
		}
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"endUnknown":true`) {
		t.Error("the closing was not saved")
	}
	third, _ := events.Open(path, 1<<20, time.UTC)
	_ = third.CloseUnended()
	list, _ = third.Query(events.Query{})
	if len(list) != 3 {
		t.Errorf("%d events after a second restart, want 3", len(list))
	}
}

func TestUnresolvedSaysWhichCamerasWereStillOffline(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.jsonl"), 1<<20)
	at := func(m int) time.Time { return time.Date(2026, 11, 30, 4, m, 0, 0, time.UTC) }
	add(t, s, events.Event{Time: at(1), Kind: events.Offline, Camera: "cam1"})
	add(t, s, events.Event{Time: at(2), Kind: events.Online, Camera: "cam1"})
	add(t, s, events.Event{Time: at(3), Kind: events.Offline, Camera: "cam2"})
	add(t, s, events.Event{Time: at(4), Kind: events.Offline})
	add(t, s, events.Event{Time: at(5), Kind: events.Motion, Camera: "cam2"})
	add(t, s, events.Event{Time: at(6), Kind: events.Online, Camera: "cam4"})
	add(t, s, events.Event{Time: at(7), Kind: events.Offline, Camera: "cam4"})
	add(t, s, events.Event{Time: at(8), Kind: events.Offline, Camera: "cam4"})
	offline := s.Unresolved()
	want := map[string]time.Time{"cam2": at(3), "cam4": at(8)}
	if len(offline) != len(want) {
		t.Errorf("offline = %v, want %v", offline, want)
	}
	for id, since := range want {
		if !offline[id].Equal(since) {
			t.Errorf("%s offline since %v, want %v", id, offline[id], since)
		}
	}
}

// earlierEvents is an event list as the version that still grouped cameras by router wrote it.
const earlierEvents = `{"id":1,"time":"2026-11-01T10:00:00Z","kind":"offline","camera":"cam1","router":"router1","detail":"Front door is offline"}
{"id":2,"time":"2026-11-01T10:01:00Z","kind":"online","camera":"cam1","router":"router1","detail":"Front door is back online"}
{"id":3,"time":"2026-11-01T10:02:00Z","kind":"router_down","router":"router1","detail":"Upstairs Wi-Fi is not answering, so its cameras are offline"}
{"id":4,"time":"2026-11-01T10:03:00Z","kind":"router_up","router":"router1","detail":"Upstairs Wi-Fi is answering again"}
{"id":5,"time":"2026-11-01T10:04:00Z","kind":"motion","camera":"cam3"}
`

func TestEventsWrittenByAnEarlierVersionStillLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(earlierEvents), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, path, 1<<20)
	if len(s.Warnings()) != 0 {
		t.Errorf("an event list from an earlier version was treated as damaged: %v", s.Warnings())
	}
	if copies, _ := filepath.Glob(path + ".damaged-*"); len(copies) != 0 {
		t.Errorf("the event list was kept aside: %v", copies)
	}
	if data, _ := os.ReadFile(path); string(data) != earlierEvents {
		t.Error("opening the event list rewrote the file")
	}
	kinds := func(s *events.Store) string {
		t.Helper()
		list, err := s.Query(events.Query{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range list {
			out = append(out, fmt.Sprintf("%d:%s", e.ID, e.Kind))
		}
		return strings.Join(out, " ")
	}
	const all = "5:motion 4:router_up 3:router_down 2:online 1:offline"
	if got := kinds(s); got != all {
		t.Errorf("events = %s, want every line of the earlier file: %s", got, all)
	}
	list, _ := s.Query(events.Query{Limit: 3, Before: 5})
	if len(list) != 3 || list[1].Detail != "Upstairs Wi-Fi is not answering, so its cameras are offline" || !list[1].Time.Equal(time.Date(2026, 11, 1, 10, 2, 0, 0, time.UTC)) {
		t.Errorf("the earlier events lost their time or their words: %+v", list)
	}
	for _, gone := range []events.Kind{"router_down", "router_up"} {
		if gone.Valid() {
			t.Errorf("%s still counts as a kind", gone)
		}
		if _, err := s.Query(events.Query{Kind: gone}); err == nil {
			t.Errorf("a query for the kind %s, which no longer exists, was accepted", gone)
		}
		if _, err := s.Add(events.Event{Kind: gone}); err == nil {
			t.Errorf("a new %s event was recorded", gone)
		}
	}
	if offline := s.Unresolved(); len(offline) != 0 {
		t.Errorf("cameras still offline = %v, want none: the front door came back", offline)
	}

	if err := s.CloseUnended(); err != nil {
		t.Fatal(err)
	}
	add(t, s, events.Event{Kind: events.Offline, Camera: "cam3"})
	again := open(t, path, 1<<20)
	if got := kinds(again); got != "6:offline "+all || len(again.Warnings()) != 0 {
		t.Errorf("after the file was rewritten and reopened: %s, warnings %v; want the earlier events kept", got, again.Warnings())
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), `"router"`) {
		t.Errorf("after a rewrite the router key is still in the file: %s", data)
	}
}

func TestCameraListChangesAreEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s, err := events.Open(path, 1<<20, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for kind, name := range map[events.Kind]string{events.CameraAdded: "camera_added", events.CameraChanged: "camera_changed", events.CameraRemoved: "camera_removed"} {
		if string(kind) != name || !kind.Valid() || !slices.Contains(events.Kinds, kind) {
			t.Errorf("%q is not a known kind named %s", kind, name)
		}
		if _, err := s.Add(events.Event{Kind: kind, Camera: "cam4", Detail: "Garage"}); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	for _, bad := range []events.Kind{"", "camera", "camera_added ", "Camera_Added"} {
		if bad.Valid() {
			t.Errorf("%q counts as a kind", bad)
		}
	}
	again, err := events.Open(path, 1<<20, time.UTC)
	if err != nil || len(again.Warnings()) != 0 {
		t.Fatalf("reopening: %v, warnings %v", err, again.Warnings())
	}
	list, err := again.Query(events.Query{Camera: "cam4", Kind: events.CameraRemoved})
	if err != nil || len(list) != 1 || list[0].Detail != "Garage" {
		t.Errorf("after a restart: %+v, %v", list, err)
	}
	if all, _ := again.Query(events.Query{Camera: "cam4"}); len(all) != 3 {
		t.Errorf("a removed camera's history: %d events, want all 3 kept", len(all))
	}
}
