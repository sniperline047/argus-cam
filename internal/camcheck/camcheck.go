// Package camcheck tests a camera at an address before it is saved: whether it answers, whether it accepts the
// sign-in, and whether both of its video streams are there. Nothing on the camera is changed.
package camcheck

import (
	"context"
	"errors"
	"time"

	"argus/internal/onvif"
	"argus/internal/rtsp"
)

// The steps of a test, in the order they run.
const (
	StepReach  = "reach"
	StepSignIn = "signin"
	StepVideo  = "video"
)

// Check is the outcome of one step, with a sentence for the owner.
type Check struct {
	Step   string `json:"step"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Result is the outcome of a whole test. Checks always holds the three steps in order; a step after a failed one is
// listed as not passed, with a detail saying it was not tried. OK is true only when all three passed. HardwareID is
// the camera's factory-set network ID, or empty when it could not be learned for certain; Sharp and Small are the
// video formats of the two streams (H264, H265, or empty when unknown).
type Result struct {
	Address    string  `json:"address"`
	OK         bool    `json:"ok"`
	Checks     []Check `json:"checks"`
	HardwareID string  `json:"hardwareId"`
	Sharp      string  `json:"sharp"`
	Small      string  `json:"small"`
}

// Failure returns the detail of the first step that did not pass, or an empty string when all passed.
func (r Result) Failure() string {
	for _, c := range r.Checks {
		if !c.OK {
			return c.Detail
		}
	}
	return ""
}

// Tester runs the test. All four functions are required.
//
// Probe reports whether a camera answers the camera search at ip; no sign-in is sent. Neighbour returns the
// hardware address this machine's own neighbour table holds for ip; no sign-in is sent. Identify asks the camera
// for its hardware address, with the sign-in. Describe asks the camera for its sharp or small video stream, with
// the sign-in, and returns the video format.
type Tester struct {
	Probe     func(ctx context.Context, ip string) bool
	Neighbour func(ip string) (string, error)
	Identify  func(ctx context.Context, ip string) (string, error)
	Describe  func(ctx context.Context, ip string, sharp bool) (string, error)
}

// Waits for the steps that ask the camera something.
const (
	IdentifyWait = 6 * time.Second
	DescribeWait = 8 * time.Second
)

// Sentences for the owner.
const (
	ReachOK       = "The camera answers at this address."
	ReachFailed   = "No camera answered at this address. Check the address, and that the camera is switched on and on the home Wi-Fi."
	SignInOK      = "The camera accepted the sign-in."
	SignInUnsure  = "The camera accepted the sign-in. Its hardware ID could not be confirmed, so Argus will not follow it if its address changes."
	SignInRefused = "The camera did not accept the sign-in. It needs the same user name and password as the other cameras (CAMERA_USERNAME and CAMERA_PASSWORD in the settings file)."
	SignInSilent  = "The camera did not answer the sign-in."
	WrongCamera   = "The device at this address is not this camera."
	SignInSkipped = "Not tried, because no camera answered."
	VideoOK       = "Both video streams are there."
	VideoRefused  = "The camera did not accept the sign-in for its video."
	VideoUnsafe   = "The camera asked for the password in a way that is not safe, so it was not sent."
	VideoNoSharp  = "The camera's sharp video stream is not there."
	VideoNoSmall  = "The camera's small video stream is not there."
	VideoSilent   = "The camera did not answer when asked for its video."
	VideoSkipped  = "Not tried, because the sign-in did not work."
)

// Run tests the camera at ip. The caller must have checked that this machine is at home and that ip is an address
// a camera may have, because the sign-in is sent to ip.
//
// expect is the hardware ID of the camera that is supposed to be there, or empty for a camera not known yet. With
// expect set, the sign-in is sent only when this machine's neighbour table already shows that hardware ID at ip,
// and the camera must then claim the same one; otherwise the sign-in step fails with WrongCamera. For a new
// camera, the hardware ID is reported only when the neighbour table and the camera agree on it, the same rule the
// tracker follows cameras by.
func (t Tester) Run(ctx context.Context, ip, expect string) Result {
	res := Result{Address: ip, Checks: []Check{
		{Step: StepReach, Detail: ReachFailed},
		{Step: StepSignIn, Detail: SignInSkipped},
		{Step: StepVideo, Detail: VideoSkipped},
	}}
	pass := func(i int, detail string) { res.Checks[i].OK, res.Checks[i].Detail = true, detail }
	fail := func(i int, detail string) Result {
		res.Checks[i].Detail = detail
		return res
	}

	if !t.Probe(ctx, ip) {
		return res
	}
	pass(0, ReachOK)

	seen, seenErr := t.Neighbour(ip)
	if expect != "" && (seenErr != nil || seen != expect) {
		return fail(1, WrongCamera)
	}
	ask, cancel := context.WithTimeout(ctx, IdentifyWait)
	claimed, err := t.Identify(ask, ip)
	cancel()
	switch {
	case errors.Is(err, onvif.ErrSignIn):
		return fail(1, SignInRefused)
	case err != nil:
		return fail(1, SignInSilent)
	case expect != "" && claimed != expect:
		return fail(1, WrongCamera)
	}
	if seenErr == nil && seen == claimed {
		res.HardwareID = claimed
		pass(1, SignInOK)
	} else {
		pass(1, SignInUnsure)
	}

	for _, sharp := range []bool{true, false} {
		ask, cancel := context.WithTimeout(ctx, DescribeWait)
		format, err := t.Describe(ask, ip, sharp)
		cancel()
		switch {
		case errors.Is(err, rtsp.ErrSignIn):
			return fail(2, VideoRefused)
		case errors.Is(err, rtsp.ErrUnsafe):
			return fail(2, VideoUnsafe)
		case errors.Is(err, rtsp.ErrNoStream) && sharp:
			return fail(2, VideoNoSharp)
		case errors.Is(err, rtsp.ErrNoStream):
			return fail(2, VideoNoSmall)
		case err != nil:
			return fail(2, VideoSilent)
		}
		if sharp {
			res.Sharp = format
		} else {
			res.Small = format
		}
	}
	pass(2, VideoOK)
	res.OK = true
	return res
}
