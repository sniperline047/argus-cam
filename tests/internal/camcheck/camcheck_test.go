package camcheck_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"argus/internal/camcheck"
	"argus/internal/onvif"
	"argus/internal/rtsp"
)

const (
	ip  = "192.0.2.20"
	mac = "02:00:5e:10:00:09"
)

// camera is a fake camera and network: what each question is answered with, and which questions were asked.
type camera struct {
	answers   bool
	neighbour string
	lookupErr error
	claims    string
	claimErr  error
	sharp     string
	sharpErr  error
	small     string
	smallErr  error

	mu    sync.Mutex
	asked []string
}

func working() *camera {
	return &camera{answers: true, neighbour: mac, claims: mac, sharp: rtsp.H265, small: rtsp.H264}
}

func (c *camera) note(what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, what)
}

func (c *camera) tester() camcheck.Tester {
	return camcheck.Tester{
		Probe: func(_ context.Context, at string) bool {
			c.note("probe " + at)
			return c.answers
		},
		Neighbour: func(at string) (string, error) {
			c.note("neighbour " + at)
			return c.neighbour, c.lookupErr
		},
		Identify: func(_ context.Context, at string) (string, error) {
			c.note("signin " + at)
			return c.claims, c.claimErr
		},
		Describe: func(_ context.Context, at string, sharp bool) (string, error) {
			c.note(fmt.Sprintf("video %s sharp=%v", at, sharp))
			if sharp {
				return c.sharp, c.sharpErr
			}
			return c.small, c.smallErr
		},
	}
}

// signedIn reports whether any question carrying the sign-in was asked.
func (c *camera) signedIn() bool {
	return slices.ContainsFunc(c.asked, func(s string) bool { return strings.HasPrefix(s, "signin") || strings.HasPrefix(s, "video") })
}

func shape(t *testing.T, res camcheck.Result) {
	t.Helper()
	if len(res.Checks) != 3 || res.Checks[0].Step != "reach" || res.Checks[1].Step != "signin" || res.Checks[2].Step != "video" {
		t.Fatalf("checks = %+v, want reach, signin, video in that order", res.Checks)
	}
	all := true
	failed := false
	for _, c := range res.Checks {
		if c.Detail == "" {
			t.Errorf("step %s has no sentence", c.Step)
		}
		if failed && c.OK {
			t.Errorf("step %s passed after an earlier step failed", c.Step)
		}
		failed = failed || !c.OK
		all = all && c.OK
	}
	if res.OK != all {
		t.Errorf("ok = %v with checks %+v", res.OK, res.Checks)
	}
	if res.Address != ip {
		t.Errorf("address = %q", res.Address)
	}
}

func TestAWorkingCameraPassesAllThreeSteps(t *testing.T) {
	c := working()
	res := c.tester().Run(context.Background(), ip, "")
	shape(t, res)
	if !res.OK || res.HardwareID != mac || res.Sharp != "H265" || res.Small != "H264" || res.Failure() != "" {
		t.Fatalf("result = %+v", res)
	}
	want := []string{"probe " + ip, "neighbour " + ip, "signin " + ip, "video " + ip + " sharp=true", "video " + ip + " sharp=false"}
	if !slices.Equal(c.asked, want) {
		t.Errorf("asked %q, want %q", c.asked, want)
	}
	data, _ := json.Marshal(res)
	wantJSON := `{"address":"192.0.2.20","ok":true,"checks":[{"step":"reach","ok":true,"detail":"The camera answers at this address."},` +
		`{"step":"signin","ok":true,"detail":"The camera accepted the sign-in."},{"step":"video","ok":true,"detail":"Both video streams are there."}],` +
		`"hardwareId":"02:00:5e:10:00:09","sharp":"H265","small":"H264"}`
	if string(data) != wantJSON {
		t.Errorf("as JSON:\n%s\nwant\n%s", data, wantJSON)
	}
}

func TestNothingAtTheAddress(t *testing.T) {
	c := working()
	c.answers = false
	res := c.tester().Run(context.Background(), ip, "")
	shape(t, res)
	if res.OK || res.Checks[0].OK || res.Failure() != camcheck.ReachFailed || res.HardwareID != "" {
		t.Fatalf("result = %+v", res)
	}
	if res.Checks[1].Detail != camcheck.SignInSkipped || res.Checks[2].Detail != camcheck.VideoSkipped {
		t.Errorf("later steps should say they were not tried: %+v", res.Checks)
	}
	if c.signedIn() || len(c.asked) != 1 {
		t.Errorf("after no answer, asked %q; the sign-in must not be sent", c.asked)
	}
}

func TestSignInFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"refused":        {fmt.Errorf("onvif device_service: HTTP 400: %q: %w", "Sender not Authorized", onvif.ErrSignIn), camcheck.SignInRefused},
		"no answer":      {errors.New("onvif device_service: timeout"), camcheck.SignInSilent},
		"called off":     {context.DeadlineExceeded, camcheck.SignInSilent},
		"no hardware id": {errors.New("onvif: camera returned no hardware address"), camcheck.SignInSilent},
	} {
		c := working()
		c.claims, c.claimErr = "", tc.err
		res := c.tester().Run(context.Background(), ip, "")
		shape(t, res)
		if res.OK || !res.Checks[0].OK || res.Checks[1].OK || res.Failure() != tc.want || res.HardwareID != "" {
			t.Errorf("%s: result = %+v, want the sign-in step to fail with %q", name, res, tc.want)
		}
		if res.Checks[2].Detail != camcheck.VideoSkipped {
			t.Errorf("%s: the video step should say it was not tried", name)
		}
		if slices.ContainsFunc(c.asked, func(s string) bool { return strings.HasPrefix(s, "video") }) {
			t.Errorf("%s: the video was asked for after the sign-in failed", name)
		}
	}
}

func TestTheHardwareIDIsReportedOnlyWhenTheNetworkAndTheCameraAgree(t *testing.T) {
	for name, edit := range map[string]func(*camera){
		"the camera claims another":         func(c *camera) { c.claims = "02:00:5e:10:00:aa" },
		"the network shows another":         func(c *camera) { c.neighbour = "02:00:5e:10:00:bb" },
		"the network could not be asked":    func(c *camera) { c.neighbour, c.lookupErr = "", errors.New("no entry") },
		"the lookup failed but gave a name": func(c *camera) { c.lookupErr = errors.New("no entry") },
	} {
		c := working()
		edit(c)
		res := c.tester().Run(context.Background(), ip, "")
		shape(t, res)
		if !res.OK || res.HardwareID != "" || res.Checks[1].Detail != camcheck.SignInUnsure {
			t.Errorf("%s: result = %+v; want it to pass with no hardware ID, and say Argus will not follow it", name, res)
		}
	}
}

func TestAKnownCameraMustBeTheSameCameraAtTheNewAddress(t *testing.T) {
	c := working()
	if res := c.tester().Run(context.Background(), ip, mac); !res.OK || res.HardwareID != mac {
		t.Fatalf("the same camera: result = %+v", res)
	}

	for name, edit := range map[string]func(*camera){
		"the network shows another device": func(c *camera) { c.neighbour = "02:00:5e:10:00:bb" },
		"the network could not be asked":   func(c *camera) { c.lookupErr = errors.New("no entry") },
	} {
		c := working()
		edit(c)
		res := c.tester().Run(context.Background(), ip, mac)
		shape(t, res)
		if res.OK || res.Failure() != camcheck.WrongCamera || res.HardwareID != "" {
			t.Errorf("%s: result = %+v, want it refused as not this camera", name, res)
		}
		if c.signedIn() {
			t.Errorf("%s: the sign-in was sent to a device the network does not show as this camera: %q", name, c.asked)
		}
	}

	liar := working()
	liar.claims = "02:00:5e:10:00:aa"
	res := liar.tester().Run(context.Background(), ip, mac)
	shape(t, res)
	if res.OK || res.Failure() != camcheck.WrongCamera {
		t.Errorf("a device that claims another hardware ID: result = %+v", res)
	}
	if slices.ContainsFunc(liar.asked, func(s string) bool { return strings.HasPrefix(s, "video") }) {
		t.Errorf("the video was asked of the wrong camera: %q", liar.asked)
	}
}

func TestVideoFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*camera)
		want string
	}{
		"sharp stream missing":  {func(c *camera) { c.sharp, c.sharpErr = "", rtsp.ErrNoStream }, camcheck.VideoNoSharp},
		"small stream missing":  {func(c *camera) { c.small, c.smallErr = "", rtsp.ErrNoStream }, camcheck.VideoNoSmall},
		"sign-in refused":       {func(c *camera) { c.sharpErr = rtsp.ErrSignIn }, camcheck.VideoRefused},
		"refused for the small": {func(c *camera) { c.smallErr = fmt.Errorf("asking: %w", rtsp.ErrSignIn) }, camcheck.VideoRefused},
		"password in the clear": {func(c *camera) { c.sharpErr = rtsp.ErrUnsafe }, camcheck.VideoUnsafe},
		"no answer":             {func(c *camera) { c.sharpErr = errors.New("rtsp: connecting to the camera: refused") }, camcheck.VideoSilent},
	} {
		c := working()
		tc.edit(c)
		res := c.tester().Run(context.Background(), ip, "")
		shape(t, res)
		if res.OK || !res.Checks[1].OK || res.Checks[2].OK || res.Failure() != tc.want {
			t.Errorf("%s: result = %+v, want the video step to fail with %q", name, res, tc.want)
		}
	}

	unknown := working()
	unknown.sharp, unknown.small = "", ""
	if res := unknown.tester().Run(context.Background(), ip, ""); !res.OK || res.Sharp != "" || res.Small != "" {
		t.Errorf("streams of an unknown format: result = %+v, want them accepted", res)
	}
}

func TestSentencesAreForTheOwner(t *testing.T) {
	for _, s := range []string{
		camcheck.ReachOK, camcheck.ReachFailed, camcheck.SignInOK, camcheck.SignInUnsure, camcheck.SignInRefused, camcheck.SignInSilent,
		camcheck.WrongCamera, camcheck.SignInSkipped, camcheck.VideoOK, camcheck.VideoRefused, camcheck.VideoUnsafe, camcheck.VideoNoSharp,
		camcheck.VideoNoSmall, camcheck.VideoSilent, camcheck.VideoSkipped,
	} {
		lower := strings.ToLower(s)
		for _, jargon := range []string{"onvif", "rtsp", "digest", "mac ", "http", "sdp", " arp", "udp", "tcp", "timeout"} {
			if strings.Contains(lower, jargon) {
				t.Errorf("%q uses the word %q", s, jargon)
			}
		}
		if !strings.HasSuffix(s, ".") {
			t.Errorf("%q is not a full sentence", s)
		}
	}
}
