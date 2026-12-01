package settings_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/settings"
)

var cams = []string{"cam1", "cam2"}

func open(t *testing.T, path string) *settings.Store {
	t.Helper()
	s, err := settings.Open(path, cams, []string{"log", "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDefaultsWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	got := open(t, path).Get()
	want := settings.Defaults(cams, "log")
	if got.AlertSender != "log" || got.Recording != want.Recording || got.Problems != want.Problems || got.QuietHours != want.QuietHours {
		t.Errorf("defaults = %+v", got)
	}
	if got.Cameras["cam1"].MotionAlerts || !got.Cameras["cam2"].Recording || len(got.Cameras) != 2 {
		t.Errorf("camera defaults = %+v, want motion alerts off and recording on", got.Cameras)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("opening wrote a file before anything changed")
	}
}

func TestApplySavesAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := open(t, path)
	got, err := s.Apply([]byte(`{"cameras":{"cam2":{"motionAlerts":false,"recording":true}},"quietHours":{"enabled":true,"from":"23:00","to":"06:30"},"recording":{"mode":"motion","capGB":30},"alertSender":"webhook"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Cameras["cam2"].MotionAlerts || got.Cameras["cam1"].MotionAlerts || !got.Cameras["cam1"].Recording {
		t.Errorf("cameras = %+v, want motion alerts off (cam1 by default, cam2 as set)", got.Cameras)
	}
	if !got.Problems.CameraOffline {
		t.Error("a field left out of the change was reset")
	}
	again := open(t, path).Get()
	if again.Recording.Mode != "motion" || again.Recording.CapGB != 30 || again.AlertSender != "webhook" || !again.QuietHours.Enabled {
		t.Errorf("after reopening = %+v", again)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("folder holds %d files, want only the settings file", len(entries))
	}
}

func TestBadChangesAreRefusedAndChangeNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := open(t, path)
	before := s.Get()
	for name, body := range map[string]string{
		"unknown field":         `{"colour":"blue"}`,
		"unknown camera field":  `{"cameras":{"cam1":{"motionAlerts":true,"zoom":2}}}`,
		"unknown camera":        `{"cameras":{"cam9":{"motionAlerts":true}}}`,
		"bad quiet start":       `{"quietHours":{"enabled":true,"from":"25:00","to":"07:00"}}`,
		"bad quiet end":         `{"quietHours":{"to":"7pm"}}`,
		"bad mode":              `{"recording":{"mode":"sometimes","capGB":14}}`,
		"keep too short":        `{"recording":{"mode":"off","capGB":0}}`,
		"keep too long":         `{"recording":{"mode":"off","capGB":100001}}`,
		"sender not set up":     `{"alertSender":"ntfy"}`,
		"not json":              `{"recording":`,
		"two values":            `{} {}`,
		"cameras emptied":       `{"cameras":null}`,
		"wrong type for switch": `{"problems":{"cameraOffline":"yes"}}`,
	} {
		_, err := s.Apply([]byte(body))
		if !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
	after := s.Get()
	if after.Recording != before.Recording || after.QuietHours != before.QuietHours || after.AlertSender != before.AlertSender || len(after.Cameras) != 2 {
		t.Errorf("refused changes changed the settings: %+v", after)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a refused change was written")
	}
}

func TestFileProblems(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"cameras":{"cam1":{"motionAlerts":false,"recording":false},"cam7":{"motionAlerts":true,"recording":true}},"problems":{"cameraOffline":true,"routerDown":false},"quietHours":{"enabled":false,"from":"22:00","to":"07:00"},"recording":{"mode":"off","capGB":14},"alertSender":"ntfy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := open(t, path).Get()
	if got.Cameras["cam1"].Recording || !got.Cameras["cam2"].Recording || got.Cameras["cam2"].MotionAlerts {
		t.Errorf("cameras = %+v, want cam1 as saved and cam2 with defaults", got.Cameras)
	}
	if _, ok := got.Cameras["cam7"]; ok {
		t.Error("a camera no longer in the settings file was kept")
	}
	if got.AlertSender != "log" {
		t.Errorf("a sender that is no longer set up was kept: %q", got.AlertSender)
	}
	if !got.Problems.CameraOffline {
		t.Error("a saved switch was lost")
	}

	for name, body := range map[string]string{
		"damaged":       `{not json`,
		"unknown field": `{"colour":"blue"}`,
	} {
		for _, old := range globDamaged(t, path) {
			_ = os.Remove(old)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := settings.Open(path, cams, []string{"log"})
		if err != nil || len(globDamaged(t, path)) != 1 || len(s.Warnings()) != 1 {
			t.Errorf("%s file: err %v, want start-up on defaults with the file kept aside and one warning", name, err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"recording":{"mode":"sometimes","capGB":14}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := settings.Open(path, cams, []string{"log"}); err != nil || s.Get().Recording.Mode != "off" || len(s.Warnings()) != 1 {
		t.Errorf("bad mode in the file: %v, want recording off and one warning", err)
	}
	if _, err := settings.Open(path, cams, nil); err == nil {
		t.Error("opening with no alert sender was accepted")
	}
}

func TestGetIsACopy(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "settings.json"))
	got := s.Get()
	got.Cameras["cam1"] = settings.Camera{}
	if !s.Get().Cameras["cam1"].Recording {
		t.Error("changing what Get returned changed the store")
	}
}

func TestQuietHours(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 30, h, m, 0, 0, time.UTC) }
	night := settings.QuietHours{Enabled: true, From: "22:00", To: "07:00"}
	day := settings.QuietHours{Enabled: true, From: "09:00", To: "17:30"}
	for _, tc := range []struct {
		q    settings.QuietHours
		t    time.Time
		want bool
	}{
		{night, at(23, 0), true},
		{night, at(3, 0), true},
		{night, at(7, 0), false},
		{night, at(21, 59), false},
		{night, at(22, 0), true},
		{day, at(12, 0), true},
		{day, at(17, 30), false},
		{day, at(8, 59), false},
		{settings.QuietHours{From: "22:00", To: "07:00"}, at(23, 0), false},
		{settings.QuietHours{Enabled: true, From: "08:00", To: "08:00"}, at(8, 0), false},
	} {
		if got := tc.q.InQuietHours(tc.t); got != tc.want {
			t.Errorf("%+v at %s = %v, want %v", tc.q, tc.t.Format("15:04"), got, tc.want)
		}
	}
}

func applyOK(t *testing.T, s *settings.Store, body string) settings.Settings {
	t.Helper()
	got, err := s.Apply([]byte(body))
	if err != nil {
		t.Fatalf("change %s was refused: %v", body, err)
	}
	return got
}

func TestQuietHourFormats(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "settings.json"))
	for _, ok := range []string{"00:00", "23:59", "07:00", "12:30"} {
		if _, err := s.Apply([]byte(`{"quietHours":{"enabled":true,"from":"` + ok + `","to":"06:00"}}`)); err != nil {
			t.Errorf("quiet hours from %q was refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"7:00", "24:00", "23:60", "-1:00", "07:5", "0700", "07.00", " 07:00", "07:00 ", "07:00:00", "7pm", "", "noon", "١٢:٠٠"} {
		for _, field := range []string{"from", "to"} {
			body := `{"quietHours":{"` + field + `":"` + bad + `"}}`
			if _, err := s.Apply([]byte(body)); !errors.Is(err, settings.ErrInvalid) {
				t.Errorf("quiet hours %s %q: got %v, want a refusal", field, bad, err)
			}
		}
	}
	got := applyOK(t, s, `{"quietHours":{"enabled":false,"from":"21:00","to":"21:00"}}`)
	if got.QuietHours.InQuietHours(time.Date(2026, 11, 30, 21, 0, 0, 0, time.UTC)) {
		t.Error("switched-off quiet hours held back an alert")
	}
}

func TestQuietHoursEdges(t *testing.T) {
	at := func(h, m, sec int) time.Time { return time.Date(2026, 11, 30, h, m, sec, 0, time.UTC) }
	for _, tc := range []struct {
		from, to string
		t        time.Time
		want     bool
	}{
		{"22:00", "07:00", at(6, 59, 59), true},
		{"22:00", "07:00", at(21, 59, 59), false},
		{"22:00", "07:00", at(0, 0, 0), true},
		{"22:00", "07:00", at(23, 59, 59), true},
		{"00:00", "07:00", at(0, 0, 0), true},
		{"00:00", "07:00", at(23, 59, 0), false},
		{"18:00", "00:00", at(23, 59, 59), true},
		{"18:00", "00:00", at(0, 0, 0), false},
		{"00:00", "00:00", at(12, 0, 0), false},
		{"23:59", "00:00", at(23, 59, 30), true},
		{"23:59", "00:00", at(0, 0, 30), false},
		{"7:00", "9:00", at(8, 0, 0), true},
		{"bad", "07:00", at(3, 0, 0), false},
	} {
		q := settings.QuietHours{Enabled: true, From: tc.from, To: tc.to}
		if got := q.InQuietHours(tc.t); got != tc.want {
			t.Errorf("%s to %s at %s = %v, want %v", tc.from, tc.to, tc.t.Format("15:04:05"), got, tc.want)
		}
	}
	plus10 := time.FixedZone("UTC+10", 10*3600)
	q := settings.QuietHours{Enabled: true, From: "22:00", To: "07:00"}
	if !q.InQuietHours(time.Date(2026, 11, 30, 13, 0, 0, 0, time.UTC).In(plus10)) {
		t.Error("23:00 at UTC+10 was not read in its own zone")
	}
}

func TestCapGBAndModes(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "settings.json"))
	for _, gb := range []int{settings.MinCapGB, 2, 99999, settings.MaxCapGB} {
		got := applyOK(t, s, `{"recording":{"capGB":`+strconv.Itoa(gb)+`}}`)
		if got.Recording.CapGB != gb {
			t.Errorf("capGB %d stored as %d", gb, got.Recording.CapGB)
		}
	}
	for _, bad := range []string{"0", "-1", "100001", "14.5", `"14"`, "null", "1e2", "99999999999999999999"} {
		body := `{"recording":{"capGB":` + bad + `}}`
		if _, err := s.Apply([]byte(body)); bad == "null" {
			if err != nil {
				t.Errorf("capGB null (leave as is) was refused: %v", err)
			}
		} else if !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("capGB %s: got %v, want a refusal", bad, err)
		}
	}
	for _, mode := range []string{settings.RecordAlways, settings.RecordOnMotion, settings.RecordOff} {
		if got := applyOK(t, s, `{"recording":{"mode":"`+mode+`"}}`); got.Recording.Mode != mode {
			t.Errorf("mode %s stored as %q", mode, got.Recording.Mode)
		}
	}
	for _, bad := range []string{"", "Always", "MOTION", "on", "continuous", " off"} {
		if _, err := s.Apply([]byte(`{"recording":{"mode":"` + bad + `"}}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("mode %q: got %v, want a refusal", bad, err)
		}
	}
}

func TestSendersAndCameras(t *testing.T) {
	s, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), cams, []string{"ntfy", "log"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get().AlertSender; got != "ntfy" {
		t.Errorf("default sender = %q, want the first one set up", got)
	}
	if got := s.Senders(); strings.Join(got, ",") != "ntfy,log" {
		t.Errorf("senders = %v", got)
	}
	list := s.Senders()
	list[0] = "changed"
	if s.Senders()[0] != "ntfy" {
		t.Error("changing the sender list returned by Senders changed the store")
	}
	if got := applyOK(t, s, `{"alertSender":"log"}`); got.AlertSender != "log" {
		t.Errorf("sender = %q, want log", got.AlertSender)
	}
	for _, bad := range []string{"", "webhook", "NTFY", "log "} {
		if _, err := s.Apply([]byte(`{"alertSender":"` + bad + `"}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("sender %q: got %v, want a refusal", bad, err)
		}
	}
	for name, body := range map[string]string{
		"camera with no switches":   `{"cameras":{"":{}}}`,
		"camera from another house": `{"cameras":{"cam3":{"motionAlerts":false,"recording":false}}}`,
		"camera list as an array":   `{"cameras":["cam1"]}`,
		"unknown problem":           `{"problems":{"diskFull":true}}`,
		"unknown quiet field":       `{"quietHours":{"days":"weekends"}}`,
		"unknown recording field":   `{"recording":{"quality":"high"}}`,
		"top level array":           `[]`,
		"nothing at all":            ``,
	} {
		if _, err := s.Apply([]byte(body)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
}

func TestChangesMergeFieldByField(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "settings.json"))
	applyOK(t, s, `{"quietHours":{"enabled":true,"from":"23:00","to":"06:00"},"recording":{"mode":"always","capGB":30},"problems":{"cameraOffline":false,"routerDown":false}}`)

	got := applyOK(t, s, `{"quietHours":{"enabled":false}}`)
	if got.QuietHours != (settings.QuietHours{Enabled: false, From: "23:00", To: "06:00"}) {
		t.Errorf("switching quiet hours off changed the times: %+v", got.QuietHours)
	}
	got = applyOK(t, s, `{"recording":{"capGB":7}}`)
	if got.Recording != (settings.Recording{Mode: "always", CapGB: 7}) {
		t.Errorf("changing only capGB gave %+v", got.Recording)
	}
	got = applyOK(t, s, `{"problems":{"routerDown":true}}`)
	if got.Problems != (settings.Problems{CameraOffline: false}) {
		t.Errorf("the retired routerDown switch changed %+v", got.Problems)
	}
	got = applyOK(t, s, `{"cameras":{"cam1":{"motionAlerts":false}}}`)
	if got.Cameras["cam1"] != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Errorf("cam1 = %+v, want only motionAlerts changed (a switch left out keeps its value)", got.Cameras["cam1"])
	}
	if got.Cameras["cam2"] != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Errorf("cam2 = %+v, want it untouched", got.Cameras["cam2"])
	}
	got = applyOK(t, s, `{}`)
	if got.Recording.CapGB != 7 || got.QuietHours.From != "23:00" || got.Problems.CameraOffline {
		t.Errorf("an empty change altered the settings: %+v", got)
	}
	got = applyOK(t, s, `null`)
	if got.Recording.CapGB != 7 {
		t.Errorf("a null change altered the settings: %+v", got)
	}
	returned := applyOK(t, s, `{}`)
	returned.Cameras["cam2"] = settings.Camera{}
	if s.Get().Cameras["cam2"] != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Error("changing what Apply returned changed the store")
	}
}

func TestRefusedChangeLeavesFileAndMemoryAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	s := open(t, path)
	applyOK(t, s, `{"recording":{"mode":"motion","capGB":21}}`)
	fileBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	memBefore := s.Get()
	for _, body := range []string{
		`{"recording":{"mode":"always","capGB":0}}`,
		`{"recording":{"mode":"always"},"colour":"red"}`,
		`{"quietHours":{"enabled":true,"from":"22:00","to":"25:00"},"alertSender":"webhook"}`,
		`{"cameras":{"cam1":{"motionAlerts":false},"cam9":{}}}`,
	} {
		if _, err := s.Apply([]byte(body)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("%s: got %v, want a refusal", body, err)
		}
	}
	if fileAfter, _ := os.ReadFile(path); string(fileAfter) != string(fileBefore) {
		t.Error("a refused change altered the file")
	}
	if !reflect.DeepEqual(s.Get(), memBefore) {
		t.Errorf("a refused change altered memory: %+v, was %+v", s.Get(), memBefore)
	}
	if !reflect.DeepEqual(open(t, path).Get(), memBefore) {
		t.Error("after reopening the settings differ from before the refused changes")
	}
}

func TestFailedSaveLeavesMemoryAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := open(t, filepath.Join(dir, "settings.json"))
	before := s.Get()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := s.Apply([]byte(`{"recording":{"mode":"always"}}`))
	if err == nil {
		t.Fatal("a change that could not be saved reported success")
	}
	if errors.Is(err, settings.ErrInvalid) {
		t.Errorf("a save failure was reported as a refused change: %v", err)
	}
	if !reflect.DeepEqual(s.Get(), before) {
		t.Errorf("a change that could not be saved still shows: %+v", s.Get().Recording)
	}
}

func TestSavedFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	s := open(t, path)
	applyOK(t, s, `{"recording":{"capGB":3}}`)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("settings file mode = %o after a change, want 600", perm)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".settings-") {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
	var onDisk map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatalf("saved file is not readable: %v", err)
	}
	for _, key := range []string{"cameras", "problems", "quietHours", "recording", "alertSender"} {
		if _, ok := onDisk[key]; !ok {
			t.Errorf("saved file is missing %s", key)
		}
	}
}

func TestDamagedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for name, body := range map[string]string{
		"empty":                ``,
		"cut short":            `{"recording":{"mode":"off"`,
		"two values":           `{} {}`,
		"unknown camera field": `{"cameras":{"cam1":{"zoom":true}}}`,
		"array":                `[]`,
	} {
		for _, old := range globDamaged(t, path) {
			_ = os.Remove(old)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := settings.Open(path, cams, []string{"log"})
		if err != nil {
			t.Errorf("%s file: start-up refused: %v, want defaults", name, err)
			continue
		}
		if got := s.Get(); got.Recording.Mode != "off" || got.Cameras["cam1"].MotionAlerts || !got.Cameras["cam1"].Recording || !got.Problems.CameraOffline {
			t.Errorf("%s file: settings %+v, want the defaults", name, got)
		}
		aside := globDamaged(t, path)
		if len(aside) != 1 {
			t.Errorf("%s file: %d copies kept aside, want one", name, len(aside))
			continue
		}
		if data, _ := os.ReadFile(aside[0]); string(data) != body {
			t.Errorf("%s file: the copy kept aside was changed", name)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s file: the damaged file is still in place", name)
		}
		if len(s.Warnings()) != 1 {
			t.Errorf("%s file: warnings %v, want one", name, s.Warnings())
		}
	}
	for name, body := range map[string]string{
		"space out of range": `{"recording":{"capGB":400000}}`,
		"bad quiet time":     `{"quietHours":{"from":"9am"}}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := settings.Open(path, cams, []string{"log"})
		if err != nil {
			t.Errorf("%s file: start-up refused: %v", name, err)
			continue
		}
		got := s.Get()
		if got.Recording.CapGB != 20 || got.QuietHours.From != "22:00" {
			t.Errorf("%s file: %+v, want the bad value back at its default", name, got)
		}
		if len(s.Warnings()) != 1 {
			t.Errorf("%s file: warnings %v, want one naming the bad value", name, s.Warnings())
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Errorf("%s file: opening changed it", name)
		}
	}
	for _, partial := range []string{`{}`, `null`, `{"problems":{"routerDown":false}}`} {
		if err := os.WriteFile(path, []byte(partial), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := settings.Open(path, cams, []string{"log"})
		if err != nil {
			t.Errorf("partial file %s was refused: %v", partial, err)
			continue
		}
		if got := s.Get(); got.Recording.CapGB != 20 || len(got.Cameras) != 2 || !got.Problems.CameraOffline {
			t.Errorf("partial file %s: missing fields did not get defaults: %+v", partial, got)
		}
	}
}

func TestCamerasChangeBetweenRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	first, err := settings.Open(path, []string{"cam1", "cam2", "cam3"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	applyOK(t, first, `{"cameras":{"cam1":{"motionAlerts":false,"recording":true},"cam3":{"motionAlerts":false,"recording":false}}}`)

	second, err := settings.Open(path, []string{"cam1", "cam4"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	got := second.Get()
	if len(got.Cameras) != 2 {
		t.Errorf("cameras = %+v, want only cam1 and cam4", got.Cameras)
	}
	if got.Cameras["cam1"] != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Errorf("cam1 lost its saved switches: %+v", got.Cameras["cam1"])
	}
	if got.Cameras["cam4"] != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Errorf("new camera cam4 = %+v, want the default switches", got.Cameras["cam4"])
	}
	if _, err := second.Apply([]byte(`{"cameras":{"cam3":{"motionAlerts":true,"recording":true}}}`)); !errors.Is(err, settings.ErrInvalid) {
		t.Errorf("a camera removed from the settings file could still be changed: %v", err)
	}
	applyOK(t, second, `{"cameras":{"cam4":{"motionAlerts":false,"recording":false}}}`)

	third, err := settings.Open(path, []string{"cam1", "cam3", "cam4"}, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	if got := third.Get().Cameras["cam3"]; got != (settings.Camera{MotionAlerts: false, Recording: true}) {
		t.Errorf("a camera that came back = %+v, want fresh defaults, not what it had before", got)
	}

	none, err := settings.Open(path, nil, []string{"log"})
	if err != nil {
		t.Fatalf("opening with no cameras: %v", err)
	}
	if got := none.Get().Cameras; len(got) != 0 {
		t.Errorf("with no cameras configured the settings list %v", got)
	}
}

func TestOpenDoesNotKeepTheCallersLists(t *testing.T) {
	ids := []string{"cam1", "cam2"}
	senders := []string{"log", "webhook"}
	s, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), ids, senders)
	if err != nil {
		t.Fatal(err)
	}
	ids[1] = "cam9"
	senders[1] = "evil"
	if _, err := s.Apply([]byte(`{"cameras":{"cam9":{}}}`)); err == nil {
		t.Error("changing the caller's camera list changed what the store accepts")
	}
	if _, err := s.Apply([]byte(`{"alertSender":"evil"}`)); err == nil {
		t.Error("changing the caller's sender list changed what the store accepts")
	}
}

func TestConcurrentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := open(t, path)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gb := 1 + i
			if _, err := s.Apply([]byte(`{"recording":{"capGB":` + strconv.Itoa(gb) + `}}`)); err != nil {
				t.Error(err)
			}
			_ = s.Get()
		}()
	}
	wg.Wait()
	mem := s.Get().Recording.CapGB
	if disk := open(t, path).Get().Recording.CapGB; disk != mem {
		t.Errorf("after concurrent changes memory says %d GB, the file %d", mem, disk)
	}
}

func globDamaged(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".damaged-*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStrictChangesInPlainWords(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "settings.json"))
	for body, want := range map[string]string{
		`{"quietHours":{"enabled":true,"from":"08:00","to":"08:00"}}`: "cannot start and end at the same time",
		`{"problems":null}`:                  "problems cannot be empty",
		`{"cameras":{"cam1":null}}`:          "cameras.cam1 cannot be empty",
		`{"colour":"blue"}`:                  `there is no setting called colour`,
		`{"cameras":{"cam1":{"zoom":true}}}`: "there is no setting called cameras.cam1.zoom",
		`{"recording":{"capGB":"ten"}}`:      "recording.capGB has the wrong kind of value",
		`{"recording":`:                      "not complete JSON",
		`{"recording":}`:                     "not valid JSON",
		``:                                   "the change is empty",
		`[]`:                                 "wrong kind of value",
		`{"cameras":{"cam9":{"motionAlerts":true}}}`: `there is no camera "cam9"`,
	} {
		_, err := s.Apply([]byte(body))
		if err == nil {
			t.Errorf("%s was accepted", body)
			continue
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "settings not accepted: ") || !strings.Contains(msg, want) {
			t.Errorf("%s: %q, want the prefix and %q", body, msg, want)
		}
		for _, jargon := range []string{"json:", "EOF", "Go struct", "unmarshal", "settings.Camera"} {
			if strings.Contains(msg, jargon) {
				t.Errorf("%s: %q holds %q", body, msg, jargon)
			}
		}
	}
}

func TestOpenFixesModeAndExplainsSenderFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"alertSender":"webhook"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	var logged []string
	s, err := settings.OpenWith(settings.Options{Path: path, Cameras: cams, Senders: []string{"log"}, Default: "log",
		Logf: func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }})
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}
	if s.Get().AlertSender != "log" {
		t.Errorf("sender = %q, want log", s.Get().AlertSender)
	}
	w := s.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], `"webhook"`) || !strings.Contains(w[0], `"log"`) {
		t.Errorf("warnings = %v, want one saying webhook is not set up and log is used", w)
	}
	if len(logged) != 2 {
		t.Errorf("log = %v, want the mode line and the sender line", logged)
	}
	if _, err := settings.OpenWith(settings.Options{Path: path, Cameras: cams, Senders: []string{"log"}, Default: "ntfy"}); err == nil {
		t.Error("a default sender that is not set up was accepted")
	}
}

func TestRetiredSettingsAreIgnoredAndDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"problems":{"cameraOffline":false,"routerDown":true},"recording":{"mode":"always","keepDays":30}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, path)
	if got := s.Get(); got.Problems.CameraOffline || got.Recording.Mode != "always" || got.Recording.CapGB != settings.DefaultCapGB {
		t.Errorf("a file with retired settings: %+v, want its other values kept and the default space", got)
	}
	if w := s.Warnings(); len(w) != 0 {
		t.Errorf("retired settings gave warnings: %v", w)
	}
	if got := applyOK(t, s, `{"recording":{"KeepDays":7,"capGB":5},"problems":{"routerdown":false}}`); got.Recording.CapGB != 5 {
		t.Errorf("a change with retired settings gave %+v", got.Recording)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(data)), "keepdays") || strings.Contains(strings.ToLower(string(data)), "routerdown") {
		t.Errorf("the saved file still holds retired settings:\n%s", data)
	}
}

func TestCapGBDefaultAndRoom(t *testing.T) {
	room, known := 30, true
	s, err := settings.OpenWith(settings.Options{
		Path: filepath.Join(t.TempDir(), "settings.json"), Cameras: []string{"cam1", "cam2"}, Senders: []string{"log"}, Default: "log",
		CapGB: 12, Room: func() (int, bool) { return room, known },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get().Recording.CapGB; got != 12 {
		t.Errorf("default space = %d, want 12 from the settings file", got)
	}
	applyOK(t, s, `{"recording":{"capGB":30}}`)
	_, err = s.Apply([]byte(`{"recording":{"capGB":31}}`))
	if !errors.Is(err, settings.ErrInvalid) || !strings.Contains(err.Error(), "at most 30 GB") {
		t.Errorf("more than the drive holds: %v, want a refusal naming 30 GB", err)
	}
	room = 10
	if got := applyOK(t, s, `{"recording":{"capGB":20}}`); got.Recording.CapGB != 20 {
		t.Errorf("lowering the space was refused although it is still over the room: %+v", got.Recording)
	}
	if got := applyOK(t, s, `{"recording":{"mode":"always"}}`); got.Recording.CapGB != 20 {
		t.Errorf("an unrelated change was refused or changed the space: %+v", got.Recording)
	}
	room, known = 0, false
	if got := applyOK(t, s, `{"recording":{"capGB":500}}`); got.Recording.CapGB != 500 {
		t.Errorf("with the free space unknown the space was refused: %+v", got.Recording)
	}
}

func TestSetCamerasAddsDefaultsAndDropsTheRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := open(t, path)
	if _, err := s.Apply([]byte(`{"cameras":{"cam1":{"name":"Front","order":2,"motionAlerts":true,"sensitivity":"high"},"cam2":{"recording":false}},"recording":{"mode":"always"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply([]byte(`{"cameras":{"cam3":{"motionAlerts":true}}}`)); err == nil {
		t.Fatal("a camera that is not in the list could be changed")
	}

	if err := s.SetCameras([]string{"cam1", "cam3"}); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if len(got.Cameras) != 2 {
		t.Fatalf("cameras = %+v, want cam1 and cam3", got.Cameras)
	}
	if want := (settings.Camera{MotionAlerts: true, Recording: true, Name: "Front", Order: 2, Sensitivity: "high"}); got.Cameras["cam1"] != want {
		t.Errorf("a camera that stayed changed: %+v", got.Cameras["cam1"])
	}
	if want := (settings.Camera{Recording: true}); got.Cameras["cam3"] != want {
		t.Errorf("a new camera got %+v, want the defaults: recording on, motion alerts off", got.Cameras["cam3"])
	}
	if got.Recording.Mode != settings.RecordAlways {
		t.Errorf("the rest of the settings changed: %+v", got.Recording)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "cam2") || !strings.Contains(string(data), "cam3") {
		t.Errorf("the saved settings: %v\n%s", err, data)
	}

	if _, err := s.Apply([]byte(`{"cameras":{"cam3":{"name":"Shed","motionAlerts":true}}}`)); err != nil {
		t.Errorf("the new camera cannot be changed: %v", err)
	}
	if _, err := s.Apply([]byte(`{"cameras":{"cam2":{"recording":true}}}`)); !errors.Is(err, settings.ErrInvalid) {
		t.Errorf("the removed camera can still be changed: %v", err)
	}

	again, err := settings.Open(path, []string{"cam1", "cam3"}, []string{"log", "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Get(), s.Get()) || len(again.Warnings()) != 0 {
		t.Errorf("after a restart: %+v, warnings %v", again.Get(), again.Warnings())
	}

	if err := s.SetCameras(nil); err != nil || len(s.Get().Cameras) != 0 {
		t.Errorf("no cameras: %v, %+v", err, s.Get().Cameras)
	}
	if _, err := s.Apply([]byte(`{"quietHours":{"enabled":true}}`)); err != nil {
		t.Errorf("with no cameras the other settings cannot be changed: %v", err)
	}
	if err := s.SetCameras([]string{"cam4"}); err != nil || !s.Get().Cameras["cam4"].Recording {
		t.Errorf("the first camera: %v, %+v", err, s.Get().Cameras)
	}
}

func TestSetCamerasIsInUseEvenWhenSavingFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := open(t, filepath.Join(dir, "settings.json"))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := s.SetCameras([]string{"cam1", "cam5"}); err == nil {
		t.Error("saving into a folder that cannot be written was reported as done")
	}
	if got := s.Get().Cameras; len(got) != 2 || !got["cam5"].Recording {
		t.Errorf("the new list is not in use: %+v", got)
	}
}

func TestCleanName(t *testing.T) {
	for raw, want := range map[string]string{
		"Garage":               "Garage",
		"  Front door  ":       "Front door",
		"A":                    "A",
		"Exactly twenty chars": "Exactly twenty chars",
		"Küche über d. Garage": "Küche über d. Garage",
		"门口":                   "门口",
	} {
		if got, err := settings.CleanName(raw); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "\t", "This name is too long!", strings.Repeat("x", 21), "Gar\nage", "Gar\x00age", "tab\there", "bell\a"} {
		if got, err := settings.CleanName(bad); err == nil {
			t.Errorf("%q was accepted as %q", bad, got)
		}
	}
}
