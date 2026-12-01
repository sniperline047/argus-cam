package access_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/access"
)

func openStore(t *testing.T) (*access.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "devices.json")
	store, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return store, path
}

func seen(t *testing.T, store *access.Store, id string) access.Device {
	t.Helper()
	dev, _, err := store.Seen(id, id+" name", "owner@example.com")
	if err != nil {
		t.Fatalf("device %s: %v", id, err)
	}
	return dev
}

func reopen(t *testing.T, path string) *access.Store {
	t.Helper()
	store, err := access.Open(path)
	if err != nil {
		t.Fatalf("reopening the device list: %v", err)
	}
	return store
}

func find(store *access.Store, id string) (access.Device, bool) {
	for _, d := range store.List() {
		if d.ID == id {
			return d, true
		}
	}
	return access.Device{}, false
}

func TestRoleOrder(t *testing.T) {
	order := []access.Role{access.Blocked, access.Pending, access.Viewer, access.Admin}
	for i, have := range order {
		for j, minimum := range order {
			if got, want := have.Allows(minimum), i >= j; got != want {
				t.Errorf("%s allows %s = %v, want %v", have, minimum, got, want)
			}
		}
	}
	for _, r := range []access.Role{"", "owner", "Admin", "VIEWER"} {
		if r.Allows(access.Viewer) {
			t.Errorf("unknown role %q was allowed to watch", r)
		}
	}
}

func TestValidRoles(t *testing.T) {
	for role, want := range map[access.Role]bool{
		access.Blocked: true,
		access.Pending: true,
		access.Viewer:  true,
		access.Admin:   true,
		"":             false,
		"owner":        false,
		"Admin":        false,
		" viewer":      false,
	} {
		if got := role.Valid(); got != want {
			t.Errorf("role %q valid = %v, want %v", role, got, want)
		}
	}
}

func TestFirstSightMakesAPendingDevice(t *testing.T) {
	store, _ := openStore(t)
	dev, isNew, err := store.Seen("phone", "Grandma's phone", "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !isNew || dev.Role != access.Pending {
		t.Fatalf("first contact: new=%v role=%q, want a new pending device", isNew, dev.Role)
	}
	if dev.Name != "Grandma's phone" || dev.User != "owner@example.com" {
		t.Errorf("first contact stored name %q and user %q", dev.Name, dev.User)
	}
	if dev.FirstSeen.IsZero() || dev.LastSeen.IsZero() {
		t.Error("first contact did not record when the device was seen")
	}

	again, isNew, err := store.Seen("phone", "Grandma's new phone", "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if isNew || again.Role != access.Pending {
		t.Errorf("second contact: new=%v role=%q, want a known pending device", isNew, again.Role)
	}
	if again.Name != "Grandma's new phone" || again.User != "other@example.com" {
		t.Errorf("second contact kept name %q and user %q, want the new ones", again.Name, again.User)
	}
	if !again.FirstSeen.Equal(dev.FirstSeen) {
		t.Error("second contact changed when the device was first seen")
	}
}

func TestListShowsNewestContactFirst(t *testing.T) {
	store, _ := openStore(t)
	for _, id := range []string{"tv", "tablet", "phone"} {
		seen(t, store, id)
		time.Sleep(5 * time.Millisecond)
	}
	var got []string
	for _, d := range store.List() {
		got = append(got, d.ID)
	}
	if strings.Join(got, ",") != "phone,tablet,tv" {
		t.Errorf("list order = %v, want phone, tablet, tv", got)
	}
}

func TestListIsACopy(t *testing.T) {
	store, _ := openStore(t)
	seen(t, store, "tv")
	list := store.List()
	list[0].Role = access.Admin
	if d, _ := find(store, "tv"); d.Role != access.Pending {
		t.Errorf("changing a listed device changed the stored role to %q", d.Role)
	}
}

func TestDeviceListIsCapped(t *testing.T) {
	store, _ := openStore(t)
	for i := range 200 {
		seen(t, store, fmt.Sprintf("device-%03d", i))
	}
	if _, _, err := store.Seen("one-too-many", "extra", "owner@example.com"); err == nil {
		t.Fatal("a device beyond the 200 limit was added")
	}
	if n := len(store.List()); n != 200 {
		t.Errorf("list holds %d devices, want 200", n)
	}
	if _, isNew, err := store.Seen("device-007", "device-007 name", "owner@example.com"); err != nil || isNew {
		t.Errorf("a known device on a full list: new=%v err=%v, want it still recognised", isNew, err)
	}
	if err := store.Remove("device-000"); err != nil {
		t.Fatal(err)
	}
	if _, isNew, err := store.Seen("one-too-many", "extra", "owner@example.com"); err != nil || !isNew {
		t.Errorf("after removing one device: new=%v err=%v, want the waiting device added", isNew, err)
	}
}

func TestSetRole(t *testing.T) {
	store, _ := openStore(t)
	seen(t, store, "tv")
	for _, role := range []access.Role{access.Viewer, access.Admin, access.Blocked, access.Pending} {
		if err := store.SetRole("tv", role); err != nil {
			t.Fatalf("set role %s: %v", role, err)
		}
		if d, _ := find(store, "tv"); d.Role != role {
			t.Errorf("after setting %s the role is %q", role, d.Role)
		}
	}

	if err := store.SetRole("nobody", access.Viewer); err == nil {
		t.Error("setting the role of an unknown device was accepted")
	}
	if _, ok := find(store, "nobody"); ok {
		t.Error("setting the role of an unknown device added it to the list")
	}
	for _, role := range []access.Role{"", "owner", "Admin"} {
		if err := store.SetRole("tv", role); err == nil {
			t.Errorf("role %q was accepted", role)
		}
	}
	if d, _ := find(store, "tv"); d.Role != access.Pending {
		t.Errorf("a refused role change left the role as %q, want pending", d.Role)
	}
}

func TestRemove(t *testing.T) {
	store, _ := openStore(t)
	seen(t, store, "tv")
	if err := store.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove("nobody"); err == nil {
		t.Error("removing an unknown device was accepted")
	}
	if err := store.Remove("tv"); err != nil {
		t.Fatal(err)
	}
	if _, ok := find(store, "tv"); ok {
		t.Fatal("removed device is still listed")
	}
	if err := store.Remove("tv"); err == nil {
		t.Error("removing the same device twice was accepted")
	}
	dev, isNew, err := store.Seen("tv", "tv name", "owner@example.com")
	if err != nil || !isNew || dev.Role != access.Pending {
		t.Errorf("removed device came back: new=%v role=%q err=%v, want a new pending device", isNew, dev.Role, err)
	}
}

func TestDeviceListSurvivesReopening(t *testing.T) {
	store, path := openStore(t)
	seen(t, store, "tv")
	seen(t, store, "phone")
	seen(t, store, "gone")
	if err := store.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRole("phone", access.Admin); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove("gone"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Seen("phone", "Owner's phone", "owner@example.com"); err != nil {
		t.Fatal(err)
	}

	again := reopen(t, path)
	if n := len(again.List()); n != 2 {
		t.Errorf("after reopening the list holds %d devices, want 2", n)
	}
	if d, ok := find(again, "tv"); !ok || d.Role != access.Viewer {
		t.Errorf("tv after reopening: listed=%v role=%q, want viewer", ok, d.Role)
	}
	if d, ok := find(again, "phone"); !ok || d.Role != access.Admin || d.Name != "Owner's phone" {
		t.Errorf("phone after reopening: listed=%v role=%q name=%q, want admin named Owner's phone", ok, d.Role, d.Name)
	}
	if _, ok := find(again, "gone"); ok {
		t.Error("a removed device came back after reopening")
	}
}

func TestMissingFileStartsEmpty(t *testing.T) {
	store, path := openStore(t)
	if n := len(store.List()); n != 0 {
		t.Errorf("a new device list holds %d devices", n)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("opening a new device list wrote a file before anything changed (stat: %v)", err)
	}
}

func TestDeviceFileIsPrivate(t *testing.T) {
	store, path := openStore(t)
	seen(t, store, "tv")
	checkMode := func(what string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s: device file mode = %o, want 600", what, mode)
		}
	}
	checkMode("after first contact")

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	again := reopen(t, path)
	if err := again.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	checkMode("after saving over a file other users could read")
}

func TestSavingLeavesNoTemporaryFiles(t *testing.T) {
	store, path := openStore(t)
	for i := range 20 {
		seen(t, store, fmt.Sprintf("device-%d", i))
	}
	if err := store.SetRole("device-3", access.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove("device-4"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".devices-") || strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
}

func TestSaveFailureIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-folder", "devices.json")
	store, err := access.Open(path)
	if err != nil {
		t.Fatalf("opening a device list in a missing folder: %v", err)
	}
	if _, _, err := store.Seen("tv", "tv name", "owner@example.com"); err == nil {
		t.Error("a device list that could not be saved reported success")
	}
}

func TestDamagedFileIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"not json":    "this is not a device list",
		"cut short":   `[{"id":"tv","role":"viewer"`,
		"wrong shape": `{"id":"tv","role":"viewer"}`,
	} {
		path := filepath.Join(t.TempDir(), "devices.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := access.Open(path); err == nil {
			t.Errorf("%s: a damaged device list was accepted", name)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != body {
			t.Errorf("%s: opening a damaged device list changed the file", name)
		}
	}
}

func TestUnreadableEntriesAreKeptAndTreatedAsBlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	body := `[
		{"id": "", "role": "admin"},
		{"id": 1, "role": "viewer"},
		{"id": "stranger", "role": "owner"},
		{"id": "nameless", "role": ""},
		{"id": "tv", "name": "Living room TV", "role": "viewer"}
	]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	store := reopen(t, path)
	roles := map[string]access.Role{}
	for _, d := range store.List() {
		roles[d.ID] = d.Role
	}
	if len(roles) != 3 || roles["tv"] != access.Viewer || roles["stranger"] != access.Blocked || roles["nameless"] != access.Blocked {
		t.Fatalf("roles = %v, want the tv as a viewer and the two unknown roles treated as blocked", roles)
	}
	dev, isNew, err := store.Seen("stranger", "stranger", "owner@example.com")
	if err != nil || isNew || dev.Role != access.Blocked {
		t.Errorf("device with an unknown role came back as new=%v role=%q err=%v, want known and blocked", isNew, dev.Role, err)
	}
	if err := store.SetRole("tv", access.Admin); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`"owner"`, `"id": 1`, `"role": "admin"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("after a save the file lost %s:\n%s", want, data)
		}
	}
	if len(store.Skipped()) != 4 {
		t.Errorf("skipped = %v, want four notes", store.Skipped())
	}
}

func TestConcurrentUse(t *testing.T) {
	store, path := openStore(t)
	const workers, each = 8, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers*each*3)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				id := fmt.Sprintf("w%d-d%d", w, i)
				if _, _, err := store.Seen(id, id, "owner@example.com"); err != nil {
					errs <- err
					continue
				}
				if err := store.SetRole(id, access.Viewer); err != nil {
					errs <- err
				}
				_ = store.List()
				if i%5 == 0 {
					if err := store.Remove(id); err != nil {
						errs <- err
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent use: %v", err)
	}

	want := workers * (each - each/5)
	if n := len(store.List()); n != want {
		t.Errorf("list holds %d devices, want %d", n, want)
	}
	again := reopen(t, path)
	list := again.List()
	if len(list) != want {
		t.Errorf("after reopening the list holds %d devices, want %d", len(list), want)
	}
	for _, d := range list {
		if d.Role != access.Viewer {
			t.Errorf("device %s came back as %q, want viewer", d.ID, d.Role)
		}
	}
}

func TestApprovalCodeOnlyWhilePending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	store, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	dev, _, err := store.Seen("tv", "TV", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(dev.Code) != 4 || strings.Trim(dev.Code, "0123456789") != "" {
		t.Fatalf("new device code = %q, want 4 digits", dev.Code)
	}
	again, _, _ := store.Seen("tv", "TV", "")
	if again.Code != dev.Code {
		t.Errorf("the code changed on a second contact: %q then %q", dev.Code, again.Code)
	}
	reopened, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if d, _, _ := reopened.Seen("tv", "TV", ""); d.Code != dev.Code {
		t.Errorf("the code did not survive reopening: %q, want %q", d.Code, dev.Code)
	}

	for _, role := range []access.Role{access.Viewer, access.Admin, access.Blocked} {
		if err := store.SetRole("tv", role); err != nil {
			t.Fatal(err)
		}
		if d, _, _ := store.Seen("tv", "TV", ""); d.Code != "" {
			t.Errorf("as %s the device still has code %q", role, d.Code)
		}
	}
	if err := store.SetRole("tv", access.Pending); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := store.Seen("tv", "TV", ""); len(d.Code) != 4 {
		t.Errorf("back to pending: code %q, want a new 4-digit code", d.Code)
	}
}

func TestOldPendingDeviceGetsACode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	now := time.Now().UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`[{"id":"tv","name":"TV","user":"","role":"pending","firstSeen":%q,"lastSeen":%q}]`, now, now)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if d, _, err := store.Seen("tv", "TV", ""); err != nil || len(d.Code) != 4 {
		t.Errorf("a pending device saved before codes existed: code %q, %v; want one made on its next contact", d.Code, err)
	}
}

func TestCodesAreCleanedAndGivenAtOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	body := `[
		{"id": "old", "role": "pending"},
		{"id": "html", "role": "pending", "code": "<b>hi</b>"},
		{"id": "tv", "role": "viewer", "code": "1234"},
		{"id": "phone", "role": "pending", "code": "0042"}
	]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	store := reopen(t, path)
	codes := map[string]string{}
	for _, d := range store.List() {
		codes[d.ID] = d.Code
	}
	if codes["tv"] != "" {
		t.Errorf("a viewer kept the code %q", codes["tv"])
	}
	if codes["phone"] != "0042" {
		t.Errorf("a valid pending code was changed to %q", codes["phone"])
	}
	for _, id := range []string{"old", "html"} {
		if len(codes[id]) != 4 || strings.Trim(codes[id], "0123456789") != "" {
			t.Errorf("%s has code %q, want a fresh 4-digit code given at open", id, codes[id])
		}
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "<b>") || !strings.Contains(string(data), codes["old"]) {
		t.Errorf("the cleaned codes were not saved:\n%s", data)
	}
}

func TestBackToPendingAlwaysGetsAFreshCode(t *testing.T) {
	store, _ := openStore(t)
	first := seen(t, store, "tv").Code
	if err := store.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if err := store.SetRole("tv", access.Pending); err != nil {
			t.Fatal(err)
		}
		if again := seen(t, store, "tv").Code; len(again) == 4 && again != first {
			return
		}
		if err := store.SetRole("tv", access.Viewer); err != nil {
			t.Fatal(err)
		}
	}
	t.Error("going back to pending kept reusing the old code")
}

func promote(t *testing.T, store *access.Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		seen(t, store, id)
		if err := store.SetRole(id, access.Admin); err != nil {
			t.Fatalf("making %s an admin: %v", id, err)
		}
	}
}

func TestBecomingAnAdminIsTimedAndTheTimeGoesWithTheRole(t *testing.T) {
	store, path := openStore(t)
	seen(t, store, "tv")
	if d, _ := find(store, "tv"); !d.AdminSince.IsZero() {
		t.Errorf("a waiting device has an admin time: %v", d.AdminSince)
	}
	before := time.Now().Add(-time.Second)
	promote(t, store, "first", "second")
	first, _ := find(store, "first")
	second, _ := find(store, "second")
	if first.AdminSince.Before(before) || !first.AdminSince.Before(second.AdminSince) {
		t.Fatalf("admin times: first %v, second %v, want now and in the order they were made admins", first.AdminSince, second.AdminSince)
	}
	if err := store.SetRole("first", access.Admin); err != nil {
		t.Fatal(err)
	}
	if again, _ := find(store, "first"); !again.AdminSince.Equal(first.AdminSince) {
		t.Errorf("setting admin on an admin moved its time from %v to %v", first.AdminSince, again.AdminSince)
	}
	kept, _ := find(reopen(t, path), "first")
	if !kept.AdminSince.Equal(first.AdminSince) {
		t.Errorf("after reopening the admin time is %v, want %v", kept.AdminSince, first.AdminSince)
	}
	for _, role := range []access.Role{access.Viewer, access.Blocked, access.Pending} {
		promote(t, store, "tv")
		if err := store.SetRole("tv", role); err != nil {
			t.Fatal(err)
		}
		if d, _ := find(store, "tv"); !d.AdminSince.IsZero() {
			t.Errorf("a device set to %s kept its admin time %v", role, d.AdminSince)
		}
	}
	promote(t, store, "first")
	promote(t, store, "tv")
	tv, _ := find(store, "tv")
	if !second.AdminSince.Before(tv.AdminSince) {
		t.Errorf("a device made an admin again is not the newest: %v, second is %v", tv.AdminSince, second.AdminSince)
	}
}

func TestANewAdminIsNewerThanEveryOtherEvenWhenTheClockWasSetBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339Nano)
	list := `[{"id":"old","name":"Old","user":"u","role":"admin","firstSeen":"2026-01-01T00:00:00Z","lastSeen":"2026-01-01T00:00:00Z","adminSince":"` + future + `"},
	{"id":"new","name":"New","user":"u","role":"viewer","firstSeen":"2026-01-01T00:00:00Z","lastSeen":"2026-01-01T00:00:00Z","adminSince":"2020-01-01T00:00:00Z"}]`
	if err := os.WriteFile(path, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	store := reopen(t, path)
	if d, _ := find(store, "new"); !d.AdminSince.IsZero() {
		t.Errorf("a viewer's admin time was believed: %v", d.AdminSince)
	}
	if err := store.SetRole("new", access.Admin); err != nil {
		t.Fatal(err)
	}
	older, _ := find(store, "old")
	newer, _ := find(store, "new")
	if !older.AdminSince.Before(newer.AdminSince) || !access.Outranks(older, newer) || access.Outranks(newer, older) {
		t.Errorf("old %v, new %v: the new admin must be the newer one", older.AdminSince, newer.AdminSince)
	}
}

func TestOutranks(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	untimed := access.Device{Role: access.Admin}
	early := access.Device{Role: access.Admin, AdminSince: at}
	late := access.Device{Role: access.Admin, AdminSince: at.Add(time.Nanosecond)}
	for _, tc := range []struct {
		name string
		a, b access.Device
		want bool
	}{
		{"an earlier admin over a later one", early, late, true},
		{"a later admin over an earlier one", late, early, false},
		{"two admins made at the same moment", early, early, false},
		{"an admin from before times were kept over a timed one", untimed, early, true},
		{"a timed admin over one from before times were kept", early, untimed, false},
		{"two admins from before times were kept", untimed, untimed, false},
	} {
		if got := access.Outranks(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAnAdminMayOnlyLowerBlockOrForgetNewerAdmins(t *testing.T) {
	store, _ := openStore(t)
	promote(t, store, "owner", "aunt", "cousin")
	seen(t, store, "tv")
	if err := store.SetRole("tv", access.Viewer); err != nil {
		t.Fatal(err)
	}
	roleOf := func(id string) access.Role { d, _ := find(store, id); return d.Role }

	for _, role := range []access.Role{access.Viewer, access.Blocked, access.Pending} {
		if err := store.SetRoleAs("aunt", "owner", role); err != access.ErrSenior {
			t.Errorf("a newer admin setting the first admin to %s: %v, want ErrSenior", role, err)
		}
		if err := store.SetRoleAs("cousin", "aunt", role); err != access.ErrSenior {
			t.Errorf("the newest admin setting the middle one to %s: %v, want ErrSenior", role, err)
		}
	}
	if err := store.RemoveAs("cousin", "owner"); err != access.ErrSenior {
		t.Errorf("the newest admin forgetting the first: %v, want ErrSenior", err)
	}
	if roleOf("owner") != access.Admin || roleOf("aunt") != access.Admin {
		t.Fatalf("a refused change went through: owner %s, aunt %s", roleOf("owner"), roleOf("aunt"))
	}
	if err := store.SetRoleAs("cousin", "owner", access.Admin); err != nil {
		t.Errorf("setting admin on an admin lowers nothing and is not refused: %v", err)
	}

	if err := store.SetRoleAs("tv", "cousin", access.Viewer); err != access.ErrNotAdmin {
		t.Errorf("a viewer changing a device: %v, want ErrNotAdmin", err)
	}
	if err := store.RemoveAs("nobody", "tv"); err != access.ErrNotAdmin {
		t.Errorf("an unknown device forgetting a device: %v, want ErrNotAdmin", err)
	}
	if err := store.SetRoleAs("owner", "nobody", access.Viewer); err == nil || err == access.ErrSenior || err == access.ErrNotAdmin {
		t.Errorf("changing an unknown device: %v, want an unknown-device error", err)
	}

	if err := store.SetRoleAs("cousin", "tv", access.Blocked); err != nil {
		t.Errorf("any admin may block a viewer: %v", err)
	}
	if err := store.SetRoleAs("cousin", "tv", access.Admin); err != nil {
		t.Errorf("any admin may make an admin: %v", err)
	}
	if err := store.SetRoleAs("aunt", "tv", access.Viewer); err != nil {
		t.Errorf("an admin lowering one made an admin after it: %v", err)
	}
	if err := store.SetRoleAs("owner", "cousin", access.Viewer); err != nil {
		t.Errorf("the first admin lowering the newest: %v", err)
	}
	if err := store.SetRoleAs("cousin", "tv", access.Viewer); err != access.ErrNotAdmin {
		t.Errorf("a device that was lowered still changing others: %v, want ErrNotAdmin", err)
	}
	if err := store.RemoveAs("owner", "aunt"); err != nil {
		t.Errorf("the first admin forgetting a newer one: %v", err)
	}
	if _, ok := find(store, "aunt"); ok {
		t.Error("the forgotten admin is still listed")
	}

	if err := store.SetRole("owner", access.Viewer); err != nil {
		t.Errorf("the hub itself lowering the first admin: %v", err)
	}
	promote(t, store, "cousin")
	if err := store.Remove("cousin"); err != nil {
		t.Errorf("the hub itself forgetting an admin: %v", err)
	}
}

func TestAdminsInAnOldListHaveNoTimeAndCannotBeTouchedByDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	old := `[
	{"id":"owner","name":"Owner's Pixel","user":"o@example.com","role":"admin","firstSeen":"2026-01-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"},
	{"id":"papa","name":"Papa's iPhone","user":"p@example.com","role":"admin","firstSeen":"2026-02-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"},
	{"id":"tv","name":"Living room TV","user":"p@example.com","role":"viewer","firstSeen":"2026-03-01T00:00:00Z","lastSeen":"2026-11-30T00:00:00Z"}]`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	store := reopen(t, path)
	for _, id := range []string{"owner", "papa"} {
		if d, ok := find(store, id); !ok || d.Role != access.Admin || !d.AdminSince.IsZero() {
			t.Fatalf("%s from an old list: %+v, want an admin with no admin time", id, d)
		}
	}
	if err := store.SetRoleAs("owner", "papa", access.Viewer); err != access.ErrSenior {
		t.Errorf("one old admin lowering another: %v, want ErrSenior", err)
	}
	if err := store.RemoveAs("papa", "owner"); err != access.ErrSenior {
		t.Errorf("one old admin forgetting another: %v, want ErrSenior", err)
	}
	if err := store.SetRoleAs("papa", "tv", access.Admin); err != nil {
		t.Fatal(err)
	}
	for _, role := range []access.Role{access.Viewer, access.Blocked} {
		if err := store.SetRoleAs("tv", "owner", role); err != access.ErrSenior {
			t.Errorf("a new admin setting an old one to %s: %v, want ErrSenior", role, err)
		}
	}
	if err := store.RemoveAs("tv", "papa"); err != access.ErrSenior {
		t.Errorf("a new admin forgetting an old one: %v, want ErrSenior", err)
	}
	if err := store.SetRoleAs("owner", "tv", access.Viewer); err != nil {
		t.Errorf("an old admin lowering a new one: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "adminSince") {
		t.Errorf("the saved list gives an admin time to a device that has none:\n%s", data)
	}
	kept := reopen(t, path)
	if d, _ := find(kept, "papa"); d.Role != access.Admin || !d.AdminSince.IsZero() {
		t.Errorf("after saving and reopening, an old admin is %+v", d)
	}
}
