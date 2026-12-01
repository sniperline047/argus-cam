package access_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"argus/internal/access"
)

func sharedStores(t *testing.T) (path string, app, cmd *access.Store) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "devices.json")
	var err error
	if app, err = access.Open(path); err != nil {
		t.Fatal(err)
	}
	if cmd, err = access.Open(path); err != nil {
		t.Fatal(err)
	}
	return path, app, cmd
}

func roleOf(s *access.Store, id string) access.Role {
	for _, d := range s.List() {
		if d.ID == id {
			return d.Role
		}
	}
	return ""
}

func TestChangeFromAnotherProcessIsPickedUp(t *testing.T) {
	_, app, cmd := sharedStores(t)
	if _, _, err := app.Seen("tv", "Living room TV", "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.SetRole("tv", access.Viewer); err != nil {
		t.Fatalf("the second store did not see the device the first one saved: %v", err)
	}
	before := app.Generation()

	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	if got := roleOf(app, "tv"); got != access.Viewer {
		t.Fatalf("after an outside change the app still sees role %q, want viewer", got)
	}
	if app.Generation() == before {
		t.Error("the outside change was not counted")
	}
	dev, isNew, err := app.Seen("tv", "Living room TV", "owner@example.com")
	if err != nil || isNew || dev.Role != access.Viewer {
		t.Errorf("seen after outside change: role=%q new=%v err=%v", dev.Role, isNew, err)
	}
}

func TestChangesReReadTheFileFirst(t *testing.T) {
	path, app, cmd := sharedStores(t)
	for _, id := range []string{"phone", "tv"} {
		if _, _, err := app.Seen(id, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.SetRole("phone", access.Blocked); err != nil {
		t.Fatal(err)
	}
	if err := app.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if got := roleOf(app, "phone"); got != access.Blocked {
		t.Errorf("the app's own change undid the outside block: phone is %q", got)
	}

	again, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if roleOf(again, "phone") != access.Blocked || roleOf(again, "tv") != access.Viewer {
		t.Errorf("on disk: phone=%q tv=%q, want blocked and viewer", roleOf(again, "phone"), roleOf(again, "tv"))
	}

	if err := cmd.Remove("tv"); err != nil {
		t.Fatal(err)
	}
	if err := app.SetRole("tv", access.Admin); err == nil {
		t.Error("the app promoted a device that was forgotten from outside")
	}
}

func TestManyWritersLoseNothing(t *testing.T) {
	path, _, _ := sharedStores(t)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := access.Open(path)
			if err != nil {
				t.Error(err)
				return
			}
			for i := range 10 {
				if _, _, err := s.Seen(fmt.Sprintf("dev-%d-%d", w, i), "x", ""); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	final, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(final.List()); n != 40 {
		t.Errorf("%d devices on disk, want 40: a change overwrote another", n)
	}
	for _, p := range []string{path, path + ".lock"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", filepath.Base(p), perm)
		}
	}
}

func TestDamagedOutsideChangeKeepsLastGoodList(t *testing.T) {
	path, app, _ := sharedStores(t)
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	if got := roleOf(app, "tv"); got != access.Viewer {
		t.Errorf("after a damaged outside write the app sees %q, want the last good role viewer", got)
	}
	if err := app.SetRole("tv", access.Admin); err == nil {
		t.Error("a change was saved over a damaged file")
	}
}

func TestRefreshPicksUpAnOutsideChangeWithoutRequests(t *testing.T) {
	_, app, cmd := sharedStores(t)
	if _, _, err := cmd.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	before := app.Generation()
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	app.Refresh()
	if got := app.Generation(); got != before+1 {
		t.Errorf("generation went from %d to %d after one outside change, want one more", before, got)
	}
	if got := roleOf(app, "tv"); got != access.Pending {
		t.Errorf("after Refresh the device added outside is %q, want pending", got)
	}
}

func TestRefreshRightAfterAnOutsideChange(t *testing.T) {
	_, app, cmd := sharedStores(t)
	if _, _, err := cmd.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	app.Refresh()
	if got := roleOf(app, "tv"); got != access.Pending {
		t.Errorf("Refresh straight after an outside change: tv is %q, want pending", got)
	}
}

func TestGenerationCountsOnlyOutsideChanges(t *testing.T) {
	_, app, cmd := sharedStores(t)
	start := app.Generation()
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := app.Remove("tv"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	app.Refresh()
	_ = app.List()
	if got := app.Generation(); got != start {
		t.Errorf("generation moved from %d to %d with only the app's own changes", start, got)
	}

	if _, _, err := cmd.Seen("phone", "Phone", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	app.Refresh()
	after := app.Generation()
	if after != start+1 {
		t.Errorf("generation = %d after one outside change, want %d", after, start+1)
	}
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	app.Refresh()
	_ = app.List()
	if got := app.Generation(); got != after {
		t.Errorf("generation moved from %d to %d with nothing changed", after, got)
	}
}

func TestOutsideChangeIsSeenByTheNextChange(t *testing.T) {
	_, app, cmd := sharedStores(t)
	if _, _, err := cmd.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	before := app.Generation()
	if err := app.SetRole("tv", access.Viewer); err != nil {
		t.Errorf("a change straight after an outside addition did not see the new device: %v", err)
	}
	if app.Generation() != before+1 {
		t.Errorf("the outside change picked up by a change was not counted: %d -> %d", before, app.Generation())
	}
}

func TestDamagedFileRepairedFromOutside(t *testing.T) {
	path, app, cmd := sharedStores(t)
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Seen("phone", "Phone", ""); err == nil {
		t.Error("a new device was saved over a damaged file")
	}
	if err := cmd.Remove("tv"); err == nil {
		t.Error("another store removed a device from a damaged file")
	}
	if data, _ := os.ReadFile(path); string(data) != "{not json" {
		t.Errorf("the damaged file was overwritten with %q; it should be left for the owner to look at", data)
	}
	before := app.Generation()

	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(access.RefreshEvery + 100*time.Millisecond)
	if err := app.SetRole("tv", access.Viewer); err != nil {
		t.Fatalf("after the file was repaired a change still failed: %v", err)
	}
	if roleOf(app, "tv") != access.Viewer {
		t.Error("the repaired list was not used")
	}
	if app.Generation() == before {
		t.Error("the repair was not counted as an outside change")
	}
}

func TestChangeWaitsForTheLock(t *testing.T) {
	path, app, _ := sharedStores(t)
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- app.SetRole("tv", access.Admin) }()
	select {
	case err := <-done:
		t.Fatalf("a change finished while another process held the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the waiting change failed once the lock was free: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the change never finished after the lock was released")
	}
	if roleOf(app, "tv") != access.Admin {
		t.Error("the waiting change was not applied")
	}
}

func TestLockFileIsPrivate(t *testing.T) {
	path, app, _ := sharedStores(t)
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + ".lock")
	if err != nil {
		t.Fatalf("no lock file after a change: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("lock file mode = %o, want 600", perm)
	}
	if info.Size() != 0 {
		t.Errorf("the lock file holds %d bytes, want it empty", info.Size())
	}
}

func TestRefusedSaveLeavesTheListAsItWas(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	app, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := app.SetRole("tv", access.Admin); err == nil {
		t.Fatal("a change in a folder that cannot be written reported success")
	}
	if got := roleOf(app, "tv"); got != access.Pending {
		t.Errorf("a change that could not be saved still shows as %q, want pending", got)
	}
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

func (l *logLines) count(part string) int {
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

func TestBackupCopyIsUsedWhenTheFileIsDamagedAtStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	first, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	if err := first.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("no backup copy after a change: %v", err)
	}
	for _, damage := range []string{"", "{not json"} {
		if err := os.WriteFile(path, []byte(damage), 0o600); err != nil {
			t.Fatal(err)
		}
		log := &logLines{}
		s, err := access.OpenLogged(path, log.logf)
		if err != nil {
			t.Fatalf("damaged file %q with a good backup: %v", damage, err)
		}
		if log.count("backup copy saved before the last change is in use") != 1 {
			t.Errorf("damaged file %q: the backup was used without saying so: %v", damage, log.lines)
		}
		if roleOf(s, "tv") != access.Pending {
			t.Errorf("damaged file %q: tv is %q, want pending as in the backup", damage, roleOf(s, "tv"))
		}
	}
	s, err := access.OpenLogged(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRole("tv", access.Admin); err != nil {
		t.Fatalf("a change after starting from the backup failed: %v", err)
	}
	again, err := access.Open(path)
	if err != nil {
		t.Fatalf("the rewritten file cannot be read: %v", err)
	}
	if roleOf(again, "tv") != access.Admin {
		t.Error("the change after recovery was not saved")
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", []byte("also broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Open(path); err == nil || !strings.Contains(err.Error(), "backup") {
		t.Errorf("both copies damaged: got %v, want a refusal that mentions the backup", err)
	}
}

func TestDamageIsReportedOnceAndRecoveryToo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	log := &logLines{}
	app, err := access.OpenLogged(path, log.logf)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		app.Refresh()
		_ = app.List()
	}
	if err := app.SetRole("tv", access.Viewer); err == nil {
		t.Error("a change was saved over a file damaged while running")
	}
	if n := log.count("damaged; keeping the last good copy"); n != 1 {
		t.Errorf("damage reported %d times, want once: %v", n, log.lines)
	}
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	app.Refresh()
	if n := log.count("readable again"); n != 1 {
		t.Errorf("recovery reported %d times, want once: %v", n, log.lines)
	}
}

func TestReplacedFileWithSameTimeAndSizeIsNoticed(t *testing.T) {
	path, app, cmd := sharedStores(t)
	if _, _, err := cmd.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	app.Refresh()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	replaced := strings.Replace(string(data), `"name": "TV"`, `"name": "XY"`, 1)
	if len(replaced) != len(data) || replaced == string(data) {
		t.Fatal("test setup: the replacement must keep the size and change the content")
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	app.Refresh()
	if d := app.List(); len(d) != 1 || d[0].Name != "XY" {
		t.Errorf("a file swapped in with the same time and size was not re-read: %+v", d)
	}
}

func TestOpenTidiesTheFolder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(path, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, ".devices-123")
	fresh := filepath.Join(dir, ".devices-456")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	log := &logLines{}
	if _, err := access.OpenLogged(path, log.logf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("an old leftover temporary file was not removed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a fresh temporary file, possibly another process's save in progress, was removed")
	}
	info, _ := os.Stat(path)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("device list mode = %o after opening, want 600", perm)
	}
	if log.count("it is now private") != 1 {
		t.Errorf("making the list private was not logged: %v", log.lines)
	}
}

func TestStuckLockFailsPlainlyAndDoesNotBlockReads(t *testing.T) {
	path, app, _ := sharedStores(t)
	if _, _, err := app.Seen("tv", "TV", ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- app.SetRole("tv", access.Admin) }()
	time.Sleep(100 * time.Millisecond)
	readStart := time.Now()
	_ = app.List()
	app.Refresh()
	_ = app.Generation()
	if took := time.Since(readStart); took > 200*time.Millisecond {
		t.Errorf("reading the list took %s while a change waited for the lock", took)
	}
	select {
	case err := <-done:
		took := time.Since(start)
		if err == nil || !strings.Contains(err.Error(), "busy") {
			t.Errorf("a change behind a stuck lock: %v, want a plain busy message", err)
		}
		if took < access.LockWait || took > access.LockWait+time.Second {
			t.Errorf("gave up after %s, want about %s", took, access.LockWait)
		}
	case <-time.After(access.LockWait + 3*time.Second):
		t.Fatal("a change behind a stuck lock never gave up")
	}
	if roleOf(app, "tv") != access.Pending {
		t.Error("the refused change shows in the list")
	}
}
