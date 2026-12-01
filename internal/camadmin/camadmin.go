// Package camadmin adds, changes and removes cameras while the app runs. It checks every request against the
// rules (at home, an address on the home network, a camera that passes its test), saves the camera list, and hands
// the new list to the running parts: the tracker with the video engine, the server, the settings and the recorder.
package camadmin

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"argus/internal/camcheck"
	"argus/internal/config"
	"argus/internal/events"
	"argus/internal/netguard"
	"argus/internal/onvif"
	"argus/internal/roster"
	"argus/internal/settings"
)

// Away is what every request that needs the cameras is answered with while this machine is not at home.
const Away = "Argus is away from home, so it cannot reach the cameras"

// Errors the server turns into answers.
var (
	// ErrAway means this machine is not on the home network, so no camera may be contacted.
	ErrAway = errors.New(Away)
	// ErrUnknown means there is no camera with that id.
	ErrUnknown = roster.ErrUnknown
	// ErrFull means the list already holds as many cameras as it may.
	ErrFull = roster.ErrFull
	// ErrSearch means the search for cameras could not be sent out at all.
	ErrSearch = errors.New("Argus could not look for cameras just now; try again, or enter the address instead")
)

// Refused is a request turned down because of what it asks, in plain words. Conflict is set when the request was
// well formed but clashes with a camera already in the list.
type Refused struct {
	Reason   string
	Conflict bool
}

func (e *Refused) Error() string { return e.Reason }

// Failed is a camera that did not pass its test; nothing was saved.
type Failed struct {
	Result camcheck.Result
}

func (e *Failed) Error() string { return e.Result.Failure() }

// Found is one camera a search turned up that is not in the list yet.
type Found struct {
	Address string `json:"address"`
	Label   string `json:"label"`
}

// Tracker is the part of the camera tracker the manager uses.
type Tracker interface {
	Cameras() []config.Camera
	Change(edit func(cams []config.Camera) ([]config.Camera, error), save func(next []config.Camera) error) ([]config.Camera, error)
	Search(ctx context.Context)
}

// Recorder is the part of the recorder the manager uses.
type Recorder interface {
	Hold() (release func())
	SetCameras(cams []config.Camera)
	DeleteCamera(id string) (int64, error)
}

// Options are what a Manager needs. List, Home, Rule, Test, Tracker and Logf are required.
type Options struct {
	List *roster.Store
	// Home reports whether this machine is on the home network now.
	Home func() bool
	// Rule decides which addresses a camera may have.
	Rule netguard.HomeRule
	// Search looks for cameras from local, this machine's own address on a home network, with no sign-in: on the
	// whole network at once, and by asking each address in direct.
	Search func(ctx context.Context, local netip.Addr, direct []netip.Addr) ([]onvif.Found, error)
	// Test tests the camera at ip; expect is the hardware ID it must have, or empty.
	Test    func(ctx context.Context, ip, expect string) camcheck.Result
	Tracker Tracker
	// Settings, if set, learns the new list of camera ids after every change.
	Settings interface{ SetCameras(ids []string) error }
	Recorder Recorder
	// Uploads, if set, drops a removed camera's files that wait for upload.
	Uploads interface {
		DropCamera(id string) (int, error)
	}
	// Record, if set, writes an event down.
	Record func(ev events.Event)
	// Name, if set, gives the name the owner sees for a camera; the list's own name is used otherwise.
	Name func(id string) string
	Logf func(format string, args ...any)
	// SettleWait is how long an add or address change waits for the next look at the cameras, so the answer already
	// says whether the camera is live (DefaultSettleWait when zero).
	SettleWait time.Duration
}

// DefaultSettleWait is how long a change waits for the cameras to be looked for again.
const DefaultSettleWait = 20 * time.Second

// Manager makes changes to the camera list one at a time. It is safe for concurrent use.
type Manager struct {
	opt Options
	mu  sync.Mutex
}

// New checks opt and returns a Manager.
func New(opt Options) (*Manager, error) {
	if opt.List == nil || opt.Home == nil || opt.Test == nil || opt.Tracker == nil || opt.Logf == nil {
		return nil, errors.New("camera manager: options are missing")
	}
	if opt.SettleWait <= 0 {
		opt.SettleWait = DefaultSettleWait
	}
	return &Manager{opt: opt}, nil
}

// taken lists the addresses cameras in the list have, saved or in use right now, leaving out camera except.
func (m *Manager) taken(except string) []string {
	var out []string
	for _, list := range [][]config.Camera{m.opt.List.Cameras(), m.opt.Tracker.Cameras()} {
		for _, c := range list {
			if c.ID != except && c.IP != "" {
				out = append(out, c.IP)
			}
		}
	}
	return out
}

func (m *Manager) accept(address, except string) (string, error) {
	ip, err := m.opt.Rule.Check(address, m.taken(except))
	var bad *netguard.AddressError
	switch {
	case errors.As(err, &bad):
		return "", &Refused{Reason: bad.Reason, Conflict: bad.Taken}
	case err != nil:
		m.opt.Logf("argus: an address for a camera could not be checked: %v", err)
		return "", &Refused{Reason: "Argus could not tell which home network it is on, so it cannot check that address", Conflict: true}
	}
	return ip, nil
}

func (m *Manager) name(c config.Camera) string {
	if m.opt.Name != nil {
		if n := m.opt.Name(c.ID); n != "" {
			return n
		}
	}
	return c.Name
}

func (m *Manager) record(kind events.Kind, id, name, detail string) {
	if m.opt.Record != nil {
		m.opt.Record(events.Event{Kind: kind, Camera: id, CameraName: name, Detail: detail})
	}
}

// Search looks for cameras on the home network that are not in the list yet, sorted by address. Besides the
// search of the whole network, every address a new camera could have is asked directly, because a camera can stop
// hearing the network-wide search while it still works. No sign-in is sent. An answer from an address a camera may
// not have is left out.
func (m *Manager) Search(ctx context.Context) ([]Found, error) {
	if !m.opt.Home() {
		return nil, ErrAway
	}
	out := []Found{}
	if m.opt.Search == nil {
		return out, nil
	}
	taken := m.taken("")
	home, err := m.opt.Rule.Candidates(taken)
	if err != nil {
		m.opt.Logf("argus: the search for cameras could not start: %v", err)
		return nil, &Refused{Reason: "Argus could not tell which home network it is on, so it cannot look for cameras", Conflict: true}
	}
	seen := map[string]bool{}
	var failure error
	for _, n := range home {
		answers, err := m.opt.Search(ctx, n.Self, n.Addresses)
		if err != nil {
			failure = err
			continue
		}
		for _, a := range answers {
			ip, err := m.opt.Rule.Check(a.Address, taken)
			if err != nil || seen[ip] {
				continue
			}
			seen[ip] = true
			out = append(out, Found{Address: ip, Label: a.Label})
		}
	}
	if failure != nil && len(out) == 0 {
		m.opt.Logf("argus: the search for cameras failed: %v", failure)
		return nil, ErrSearch
	}
	slices.SortFunc(out, func(a, b Found) int {
		x, _ := netip.ParseAddr(a.Address)
		y, _ := netip.ParseAddr(b.Address)
		return x.Compare(y)
	})
	return out, nil
}

// Test checks the camera at address without saving anything.
func (m *Manager) Test(ctx context.Context, address string) (camcheck.Result, error) {
	if !m.opt.Home() {
		return camcheck.Result{}, ErrAway
	}
	ip, err := m.accept(address, "")
	if err != nil {
		return camcheck.Result{}, err
	}
	return m.opt.Test(ctx, ip, ""), nil
}

// Add tests the camera at address and, when it passes, saves it under name and makes it part of the running app.
// by names the device that asked, for the event. A camera that fails its test gives a *Failed and saves nothing.
func (m *Manager) Add(ctx context.Context, address, name, by string) (config.Camera, camcheck.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.opt.Home() {
		return config.Camera{}, camcheck.Result{}, ErrAway
	}
	name, err := settings.CleanName(name)
	if err != nil {
		return config.Camera{}, camcheck.Result{}, &Refused{Reason: err.Error()}
	}
	if len(m.opt.List.Cameras()) >= roster.MaxCameras {
		return config.Camera{}, camcheck.Result{}, ErrFull
	}
	ip, err := m.accept(address, "")
	if err != nil {
		return config.Camera{}, camcheck.Result{}, err
	}
	res := m.opt.Test(ctx, ip, "")
	if !res.OK {
		return config.Camera{}, res, &Failed{Result: res}
	}
	if !m.opt.Home() {
		return config.Camera{}, res, ErrAway
	}
	if res.HardwareID != "" {
		for _, c := range m.opt.List.Cameras() {
			if c.MAC == res.HardwareID {
				return config.Camera{}, res, &Refused{Reason: fmt.Sprintf("this camera is already in the list, as %s", m.name(c)), Conflict: true}
			}
		}
	}

	cam := config.Camera{ID: m.opt.List.NextID(), Name: name, IP: ip, MAC: res.HardwareID}
	release := m.hold()
	defer release()
	next, err := m.opt.Tracker.Change(
		func(cams []config.Camera) ([]config.Camera, error) {
			return append(slices.Clone(cams), cam), nil
		},
		func(next []config.Camera) error {
			if err := m.opt.List.Add(cam); err != nil {
				return err
			}
			m.settings(next)
			return nil
		})
	if err != nil {
		m.opt.Logf("argus: the camera %s could not be added: %v", name, err)
		return config.Camera{}, res, err
	}
	if m.opt.Recorder != nil {
		m.opt.Recorder.SetCameras(next)
	}
	release()
	m.settle(ctx)
	m.opt.Logf("argus: camera %s added at %s by %s", name, ip, by)
	m.record(events.CameraAdded, cam.ID, name, fmt.Sprintf("%s was added by %s", name, by))
	return cam, res, nil
}

// Move changes the address of camera id by hand, after the same test as Add. A camera with a known hardware ID
// must be found at the new address as that same camera.
func (m *Manager) Move(ctx context.Context, id, address, by string) (camcheck.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cam, ok := m.find(id)
	if !ok {
		return camcheck.Result{}, ErrUnknown
	}
	if !m.opt.Home() {
		return camcheck.Result{}, ErrAway
	}
	ip, err := m.accept(address, id)
	if err != nil {
		return camcheck.Result{}, err
	}
	res := m.opt.Test(ctx, ip, cam.MAC)
	if !res.OK {
		return res, &Failed{Result: res}
	}
	if !m.opt.Home() {
		return res, ErrAway
	}
	if cam.IP == ip && slices.ContainsFunc(m.opt.Tracker.Cameras(), func(c config.Camera) bool { return c.ID == id && c.IP == ip }) {
		return res, nil
	}
	release := m.hold()
	defer release()
	_, err = m.opt.Tracker.Change(
		func(cams []config.Camera) ([]config.Camera, error) {
			out := slices.Clone(cams)
			for i := range out {
				if out[i].ID == id {
					out[i].IP = ip
				}
			}
			return out, nil
		},
		func([]config.Camera) error { return m.opt.List.SetAddress(id, ip) })
	if err != nil {
		m.opt.Logf("argus: the address of %s could not be changed: %v", m.name(cam), err)
		return res, err
	}
	release()
	m.settle(ctx)
	m.opt.Logf("argus: camera %s moved to %s by %s", m.name(cam), ip, by)
	m.record(events.CameraChanged, id, m.name(cam), fmt.Sprintf("the address of %s was changed by %s", m.name(cam), by))
	return res, nil
}

// Remove takes camera id out of the list and deletes its switches in the settings, its files waiting for upload
// and its recordings. It works at home and away. It returns how many bytes of recordings were deleted.
func (m *Manager) Remove(_ context.Context, id, by string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cam, ok := m.find(id)
	if !ok {
		return 0, ErrUnknown
	}
	name := m.name(cam)
	release := m.hold()
	defer release()
	next, err := m.opt.Tracker.Change(
		func(cams []config.Camera) ([]config.Camera, error) {
			return slices.DeleteFunc(slices.Clone(cams), func(c config.Camera) bool { return c.ID == id }), nil
		},
		func(next []config.Camera) error {
			if err := m.opt.List.Remove(id); err != nil {
				return err
			}
			m.settings(next)
			return nil
		})
	if err != nil {
		m.opt.Logf("argus: the camera %s could not be removed: %v", name, err)
		return 0, err
	}
	var deleted int64
	if m.opt.Recorder != nil {
		m.opt.Recorder.SetCameras(next)
		if deleted, err = m.opt.Recorder.DeleteCamera(id); err != nil {
			m.opt.Logf("argus: %s was removed, but its recordings could not all be deleted: %v", name, err)
		}
	}
	release()
	if m.opt.Uploads != nil {
		if _, err := m.opt.Uploads.DropCamera(id); err != nil {
			m.opt.Logf("argus: %v", err)
		}
	}
	m.opt.Logf("argus: camera %s removed by %s; %d MB of its recordings deleted", name, by, deleted>>20)
	m.record(events.CameraRemoved, id, name, fmt.Sprintf("%s was removed by %s", name, by))
	return deleted, nil
}

func (m *Manager) find(id string) (config.Camera, bool) {
	for _, c := range m.opt.List.Cameras() {
		if c.ID == id {
			return c, true
		}
	}
	return config.Camera{}, false
}

func (m *Manager) hold() func() {
	if m.opt.Recorder == nil {
		return func() {}
	}
	return m.opt.Recorder.Hold()
}

func (m *Manager) settings(next []config.Camera) {
	if m.opt.Settings == nil {
		return
	}
	ids := make([]string, 0, len(next))
	for _, c := range next {
		ids = append(ids, c.ID)
	}
	if err := m.opt.Settings.SetCameras(ids); err != nil {
		m.opt.Logf("argus: the settings could not be saved after the camera list changed; they are put right the next time they are saved: %v", err)
	}
}

// settle has the cameras looked for again, so a camera just added or moved is reported live or offline at once.
func (m *Manager) settle(ctx context.Context) {
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.opt.SettleWait)
	defer cancel()
	m.opt.Tracker.Search(wait)
}
