package devicecmd_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"argus/internal/access"
	"argus/internal/devicecmd"
)

func setup(t *testing.T) (envPath string, store *access.Store) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	envPath = filepath.Join(dir, ".env")
	body := "CAMERA_USERNAME=u\nCAMERA_PASSWORD=p\nRTSP_PORT=554\nRTSP_PATH_HD=/hd\nRTSP_PATH_SD=/sd\nONVIF_PORT=80\n" +
		"CAMERA_1_IP=192.0.2.1\nAPP_STATE_DIR=" + state + "\n"
	if err := os.WriteFile(envPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := access.Open(filepath.Join(state, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	return envPath, store
}

func run(t *testing.T, envPath string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := devicecmd.Run(envPath, args, &out)
	return out.String(), err
}

func TestListEmptyAndFull(t *testing.T) {
	env, store := setup(t)
	out, err := run(t, env, "devices", "list")
	if err != nil || !strings.Contains(out, "No devices") {
		t.Errorf("empty list: %q, %v", out, err)
	}

	if _, _, err := store.Seen("node-tv", "Living room TV", "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, env, "devices", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "ID") {
		t.Fatalf("list = %q, want a heading and one row", out)
	}
	for _, want := range []string{"node-tv", "Living room TV", "pending", "owner@example.com"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("row %q is missing %q", lines[1], want)
		}
	}
}

func TestSetRoleAndForget(t *testing.T) {
	env, store := setup(t)
	if _, _, err := store.Seen("node-tv", "Living room TV", ""); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, env, "devices", "set-role", "node-tv", "viewer")
	if err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, "Living room TV") || !strings.Contains(out, "viewer") {
		t.Errorf("set-role: %q, %v; want one confirmation line", out, err)
	}
	again, err := access.Open(filepath.Join(filepath.Dir(env), "state", "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	if d := again.List(); len(d) != 1 || d[0].Role != access.Viewer {
		t.Errorf("on disk after set-role: %+v", d)
	}

	if _, err := run(t, env, "devices", "set-role", "node-tv", "owner"); err == nil {
		t.Error("an unknown role was accepted")
	}
	if _, err := run(t, env, "devices", "set-role", "nobody", "viewer"); err == nil {
		t.Error("an unknown device was accepted")
	}

	out, err = run(t, env, "devices", "forget", "node-tv")
	if err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, "forgotten") {
		t.Errorf("forget: %q, %v", out, err)
	}
	if _, err := run(t, env, "devices", "forget", "node-tv"); err == nil {
		t.Error("forgetting a device twice succeeded")
	}
}

func TestUsage(t *testing.T) {
	env, _ := setup(t)
	for _, args := range [][]string{
		{"devices"},
		{"devices", "list", "extra"},
		{"devices", "set-role", "node-tv"},
		{"devices", "forget"},
		{"devices", "rename", "x"},
		{"cameras", "list"},
	} {
		if _, err := run(t, env, args...); !errors.Is(err, devicecmd.ErrUsage) {
			t.Errorf("%v: got %v, want the usage message", args, err)
		}
	}
}

func TestRefusesOpenSettingsFile(t *testing.T) {
	env, _ := setup(t)
	if err := os.Chmod(env, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, env, "devices", "list"); err == nil {
		t.Error("a settings file other users can read was accepted")
	}
}

func statePath(env string) string { return filepath.Join(filepath.Dir(env), "state", "devices.json") }

func TestSetRoleToEveryRole(t *testing.T) {
	env, store := setup(t)
	if _, _, err := store.Seen("node-tv", "Living room TV", ""); err != nil {
		t.Fatal(err)
	}
	for _, role := range []access.Role{access.Admin, access.Viewer, access.Blocked, access.Pending} {
		out, err := run(t, env, "devices", "set-role", "node-tv", string(role))
		if err != nil {
			t.Fatalf("set-role %s: %v", role, err)
		}
		if want := "Living room TV (node-tv) is now " + string(role) + "\n"; out != want {
			t.Errorf("set-role %s printed %q, want %q", role, out, want)
		}
		again, err := access.Open(statePath(env))
		if err != nil {
			t.Fatal(err)
		}
		if d := again.List(); len(d) != 1 || d[0].Role != role {
			t.Errorf("on disk after set-role %s: %+v", role, d)
		}
	}
}

func TestRefusedRolesAndDevices(t *testing.T) {
	env, store := setup(t)
	if _, _, err := store.Seen("node-tv", "Living room TV", ""); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"owner", "Admin", "VIEWER", "", " viewer"} {
		out, err := run(t, env, "devices", "set-role", "node-tv", role)
		if err == nil {
			t.Errorf("role %q was accepted", role)
			continue
		}
		if !strings.Contains(err.Error(), "admin, viewer, pending or blocked") {
			t.Errorf("role %q: error %q does not list the roles", role, err)
		}
		if out != "" {
			t.Errorf("role %q: printed %q although nothing changed", role, out)
		}
	}
	again, err := access.Open(statePath(env))
	if err != nil {
		t.Fatal(err)
	}
	if d := again.List(); len(d) != 1 || d[0].Role != access.Pending {
		t.Errorf("refused roles changed the list: %+v", d)
	}

	for _, args := range [][]string{
		{"devices", "set-role", "nobody", "viewer"},
		{"devices", "forget", "nobody"},
	} {
		out, err := run(t, env, args...)
		if err == nil || !strings.Contains(err.Error(), "nobody") || !strings.Contains(err.Error(), "unknown device") {
			t.Errorf("%v: got %v, want an error naming the unknown device", args, err)
		}
		if out != "" {
			t.Errorf("%v: printed %q although nothing changed", args, out)
		}
	}
}

func TestForgetWording(t *testing.T) {
	env, store := setup(t)
	for _, d := range [][2]string{{"node-tv", "Living room TV"}, {"node-x", ""}} {
		if _, _, err := store.Seen(d[0], d[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run(t, env, "devices", "forget", "node-tv")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Living room TV (node-tv) was forgotten; if it opens the page again it will wait for approval\n"; out != want {
		t.Errorf("forget printed %q, want %q", out, want)
	}
	out, err = run(t, env, "devices", "set-role", "node-x", "viewer")
	if err != nil || out != "node-x is now viewer\n" {
		t.Errorf("set-role on a device with no name printed %q, %v; want the id alone", out, err)
	}
	out, err = run(t, env, "devices", "forget", "node-x")
	if err != nil || !strings.HasPrefix(out, "node-x was forgotten") {
		t.Errorf("forget on a device with no name printed %q, %v", out, err)
	}
	out, err = run(t, env, "devices", "list")
	if err != nil || out != "No devices have opened the page yet.\n" {
		t.Errorf("list after forgetting everyone: %q, %v", out, err)
	}
}

func TestListShowsEveryDeviceNewestFirst(t *testing.T) {
	env, store := setup(t)
	for _, id := range []string{"node-tv", "node-tablet", "node-phone"} {
		if _, _, err := store.Seen(id, id+" name", "owner@example.com"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := store.SetRole("node-tv", access.Admin); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, env, "devices", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("list = %q, want a heading and three rows", out)
	}
	if fields := strings.Fields(lines[0]); strings.Join(fields, " ") != "ID NAME ROLE CODE USER LAST USED" {
		t.Errorf("heading = %q", lines[0])
	}
	for i, id := range []string{"node-phone", "node-tablet", "node-tv"} {
		if !strings.HasPrefix(lines[i+1], id+" ") {
			t.Errorf("row %d = %q, want %s (newest contact first)", i+1, lines[i+1], id)
		}
	}
	if !strings.Contains(lines[3], "admin") {
		t.Errorf("row %q does not show the admin role", lines[3])
	}
	col := strings.Index(lines[0], "ROLE")
	for _, l := range lines[1:] {
		if len(l) <= col || l[col-1] != ' ' {
			t.Errorf("row %q is not lined up under the heading", l)
		}
	}
}

func TestWrongNumberOfArguments(t *testing.T) {
	env, _ := setup(t)
	for _, args := range [][]string{
		nil,
		{},
		{"list"},
		{"devices", ""},
		{"devices", "set-role"},
		{"devices", "set-role", "node-tv", "viewer", "extra"},
		{"devices", "forget", "node-tv", "extra"},
		{"devices", "LIST"},
		{"devices", "help"},
	} {
		out, err := run(t, env, args...)
		if !errors.Is(err, devicecmd.ErrUsage) {
			t.Errorf("%q: got %v, want the usage message", args, err)
		}
		if out != "" {
			t.Errorf("%q: printed %q", args, out)
		}
	}
	for _, form := range []string{"devices list", "devices set-role DEVICE-ID ROLE", "devices forget DEVICE-ID"} {
		if !strings.Contains(devicecmd.Usage, form) {
			t.Errorf("usage does not show %q", form)
		}
	}
	if _, err := run(t, filepath.Join(t.TempDir(), "missing.env"), "devices"); !errors.Is(err, devicecmd.ErrUsage) {
		t.Errorf("bad arguments with a missing settings file: got %v, want the usage message first", err)
	}
}

func TestSettingsFileProblems(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o660} {
		env, _ := setup(t)
		if err := os.Chmod(env, mode); err != nil {
			t.Fatal(err)
		}
		_, err := run(t, env, "devices", "list")
		if err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("settings file mode %o: got %v, want a refusal telling the owner to chmod 600", mode, err)
		}
	}
	if _, err := run(t, filepath.Join(t.TempDir(), "missing.env"), "devices", "list"); err == nil {
		t.Error("a missing settings file was accepted")
	}

	env, _ := setup(t)
	if err := os.WriteFile(statePath(env), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, env, "devices", "list"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("damaged device list: got %v, want it reported as damaged", err)
	}
	if data, _ := os.ReadFile(statePath(env)); string(data) != "{not json" {
		t.Error("the command changed a damaged device list")
	}
}

func TestNeedsNoCamerasOrNetwork(t *testing.T) {
	env, store := setup(t)
	if _, _, err := store.Seen("node-tv", "Living room TV", ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(env, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("HOME_GATEWAY_IP=192.0.2.254\nHOME_GATEWAY_MAC=02:00:00:00:00:01\nCAMERA_1_MAC=02:00:00:00:00:02\nCAMERA_2_IP=camera.invalid\nGO2RTC_BIN=/nonexistent/go2rtc\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	for _, args := range [][]string{
		{"devices", "list"},
		{"devices", "set-role", "node-tv", "viewer"},
		{"devices", "forget", "node-tv"},
	} {
		if _, err := run(t, env, args...); err != nil {
			t.Errorf("%v with cameras and router out of reach: %v", args, err)
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("three commands took %s; they should not wait on any camera or network", took)
	}

	entries, err := os.ReadDir(filepath.Dir(statePath(env)))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); name != "devices.json" && name != "devices.json.lock" && name != "devices.json.bak" {
			t.Errorf("the command left %s in the state folder", name)
		}
	}
}

func TestListShowsNeverAndReportsUnusableEntries(t *testing.T) {
	env, _ := setup(t)
	body := `[
  {"id": "node-tv", "name": "TV", "role": "viewer"},
  {"id": "", "name": "No id", "role": "viewer"},
  {"id": "node-x", "name": "Odd", "role": "owner"}
]`
	if err := os.WriteFile(statePath(env), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, env, "devices", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("list = %q, want a heading, two rows and two notes", out)
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[1]), "never") || strings.Contains(out, "0001-01-01") {
		t.Errorf("a device never seen: %q, want it shown as never", lines[1])
	}
	if !strings.Contains(lines[2], "node-x") || !strings.Contains(lines[2], "blocked") {
		t.Errorf("the device with an unknown role: %q, want it listed as blocked", lines[2])
	}
	if !strings.Contains(lines[3], "no device id") || !strings.Contains(lines[4], `node-x has the unknown role "owner"`) {
		t.Errorf("notes = %q, %q", lines[3], lines[4])
	}
}

func TestOwnStateFolderIsAccepted(t *testing.T) {
	env, _ := setup(t)
	if _, err := run(t, env, "devices", "list"); err != nil {
		t.Errorf("a state folder owned by the user running the command was refused: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(env), "state")); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, env, "devices", "list"); err != nil || !strings.Contains(out, "No devices") {
		t.Errorf("a missing state folder: %q, %v; want an empty list", out, err)
	}
}

func TestListShowsTheApprovalCode(t *testing.T) {
	env, store := setup(t)
	dev, _, err := store.Seen("node-tv", "TV", "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := run(t, env, "devices", "list")
	if err != nil {
		t.Fatal(err)
	}
	row := strings.Fields(strings.Split(out, "\n")[1])
	if len(row) < 4 || row[2] != "pending" || row[3] != dev.Code {
		t.Errorf("row = %v, want the pending device's code %s after its role", row, dev.Code)
	}
	if _, err := run(t, env, "devices", "set-role", "node-tv", "viewer"); err != nil {
		t.Fatal(err)
	}
	out, _ = run(t, env, "devices", "list")
	if row := strings.Fields(strings.Split(out, "\n")[1]); row[3] != "-" {
		t.Errorf("an approved device shows code %q, want -", row[3])
	}
}

func TestWidthIsTheSpaceTakenOnScreen(t *testing.T) {
	for text, want := range map[string]int{
		"":                         0,
		"Nana's phone":             12,
		"Mummy 📱":                  8,
		"📱📱":                       4,
		"電話":                       4,
		"Tab ❤️":                   6,
		"é":                       1,
		"फ़ो":                      2,
		"a‍b":                      1,
		"👨‍👩‍👧":                    2,
		"<b>Mummy</b> & \"Tab\" 📱": 23,
	} {
		if got := devicecmd.Width(text); got != want {
			t.Errorf("Width(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestListColumnsLineUpWhateverIsInTheNames(t *testing.T) {
	env, store := setup(t)
	for _, name := range []string{"Nana's phone", "Mummy 📱 tablet", "電話", "Tab ❤️", "फ़ोन", ""} {
		if _, _, err := store.Seen("node-"+name, name, "owner@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run(t, env, "devices", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 7 {
		t.Fatalf("list = %q, want a heading and six rows", out)
	}
	want := devicecmd.Width(lines[0][:strings.Index(lines[0], "ROLE")])
	for _, l := range lines[1:] {
		at := strings.Index(l, "pending")
		if at < 0 {
			t.Fatalf("row %q has no role", l)
		}
		if got := devicecmd.Width(l[:at]); got != want {
			t.Errorf("in row %q the role starts %d columns in, the heading's ROLE %d", l, got, want)
		}
		if l != strings.TrimRight(l, " ") {
			t.Errorf("row %q ends in spaces", l)
		}
	}
}
