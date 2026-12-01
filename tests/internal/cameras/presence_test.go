package cameras_test

import (
	"testing"

	"argus/internal/cameras"
	"argus/internal/config"
)

func TestPresence(t *testing.T) {
	cams := testCameras()
	both := map[string]string{"02:00:00:00:01:01": "192.168.1.203", "02:00:00:00:01:02": "192.168.1.204", "ip:192.168.1.50": "192.168.1.50"}
	patioOnly := map[string]string{"02:00:00:00:01:01": "192.168.1.203", "ip:192.168.1.50": "192.168.1.50"}

	var p cameras.Presence
	steps := []struct {
		what       string
		found      map[string]string
		lost, back int
	}{
		{"everything answers", both, 0, 0},
		{"one missed answer is forgiven", patioOnly, 0, 0},
		{"a second miss in a row is reported", patioOnly, 1, 0},
		{"staying quiet is not reported again", patioOnly, 0, 0},
		{"coming back is reported", both, 0, 1},
		{"a single miss after coming back is forgiven again", patioOnly, 0, 0},
		{"answering in time reports nothing", both, 0, 0},
	}
	for _, s := range steps {
		lost, back := p.Observe(cams, s.found)
		if len(lost) != s.lost || len(back) != s.back {
			t.Errorf("%s: lost %v, back %v; want %d lost, %d back", s.what, lost, back, s.lost, s.back)
		}
	}
	if got := cameras.Answering(cams, patioOnly); got != 2 {
		t.Errorf("answering = %d, want 2", got)
	}
}

func testCameras() []config.Camera {
	return []config.Camera{
		{ID: "cam1", Name: "Patio", IP: "192.168.1.203", MAC: "02:00:00:00:01:01"},
		{ID: "cam2", Name: "Cabin", IP: "192.168.1.204", MAC: "02:00:00:00:01:02"},
		{ID: "cam3", Name: "Fixed", IP: "192.168.1.50"},
	}
}

func addresses(cams []config.Camera) [3]string {
	return [3]string{cams[0].IP, cams[1].IP, cams[2].IP}
}

func TestMoved(t *testing.T) {
	tests := []struct {
		name    string
		found   map[string]string
		want    [3]string
		changed int
	}{
		{
			name:  "nothing changed",
			found: map[string]string{"02:00:00:00:01:01": "192.168.1.203", "02:00:00:00:01:02": "192.168.1.204"},
			want:  [3]string{"192.168.1.203", "192.168.1.204", "192.168.1.50"},
		},
		{
			name:    "one camera got a new address",
			found:   map[string]string{"02:00:00:00:01:01": "192.168.1.203", "02:00:00:00:01:02": "192.168.1.99"},
			want:    [3]string{"192.168.1.203", "192.168.1.99", "192.168.1.50"},
			changed: 1,
		},
		{
			name:    "two cameras swapped addresses",
			found:   map[string]string{"02:00:00:00:01:01": "192.168.1.204", "02:00:00:00:01:02": "192.168.1.203"},
			want:    [3]string{"192.168.1.204", "192.168.1.203", "192.168.1.50"},
			changed: 2,
		},
		{
			name:  "a camera that is switched off keeps its address",
			found: map[string]string{"02:00:00:00:01:01": "192.168.1.203"},
			want:  [3]string{"192.168.1.203", "192.168.1.204", "192.168.1.50"},
		},
		{
			name:    "a camera that is off loses an address another camera took",
			found:   map[string]string{"02:00:00:00:01:01": "192.168.1.204"},
			want:    [3]string{"192.168.1.204", "", "192.168.1.50"},
			changed: 2,
		},
		{
			name:  "unknown devices and cameras without a hardware address are left alone",
			found: map[string]string{"02:00:00:00:02:01": "192.168.1.50"},
			want:  [3]string{"192.168.1.203", "192.168.1.204", "192.168.1.50"},
		},
	}
	for _, tc := range tests {
		cams := testCameras()
		changed := cameras.Moved(cams, tc.found)
		if got := addresses(cams); got != tc.want {
			t.Errorf("%s: addresses = %v, want %v", tc.name, got, tc.want)
		}
		if len(changed) != tc.changed {
			t.Errorf("%s: %d cameras changed, want %d", tc.name, len(changed), tc.changed)
		}
	}

	cams := testCameras()
	cameras.Moved(cams, map[string]string{"02:00:00:00:01:01": "192.168.1.204"})
	back := cameras.Moved(cams, map[string]string{"02:00:00:00:01:01": "192.168.1.204", "02:00:00:00:01:02": "192.168.1.77"})
	if len(back) != 1 || cams[1].IP != "192.168.1.77" {
		t.Errorf("a camera that came back was not picked up: %v", addresses(cams))
	}
}

func TestPresenceNamesTheCamera(t *testing.T) {
	cams := testCameras()
	patioOnly := map[string]string{"02:00:00:00:01:01": "192.168.1.203", "ip:192.168.1.50": "192.168.1.50"}
	var p cameras.Presence
	p.Observe(cams, patioOnly)
	lost, _ := p.Observe(cams, patioOnly)
	if len(lost) != 1 || lost[0].ID != "cam2" || lost[0].Name != "Cabin" {
		t.Errorf("lost = %+v, want the Cabin camera (cam2)", lost)
	}
}
