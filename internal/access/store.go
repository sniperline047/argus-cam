// Package access records which devices may use the app and with what role.
package access

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"
)

// Role is what a device is allowed to do.
type Role string

const (
	Blocked Role = "blocked"
	Pending Role = "pending"
	Viewer  Role = "viewer"
	Admin   Role = "admin"
)

const (
	maxDevices   = 200
	seenInterval = time.Minute
)

var ranks = map[Role]int{Blocked: 0, Pending: 1, Viewer: 2, Admin: 3}

// Allows reports whether role r meets the minimum role.
func (r Role) Allows(minimum Role) bool { return ranks[r] >= ranks[minimum] }

// Valid reports whether r is one of the known roles.
func (r Role) Valid() bool { _, ok := ranks[r]; return ok }

// Device is one phone, tablet, TV or computer that has contacted the app.
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	User      string    `json:"user"`
	Role      Role      `json:"role"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	// Code is a 4-digit approval code shown on a pending device so an admin can tell which one to approve.
	// Only pending devices have one, and no two pending devices share one.
	Code string `json:"code,omitempty"`
	// AdminSince is when the device became an admin. It is zero for a device that is not an admin, and for one
	// that already was an admin before this was recorded; such an admin counts as the earliest of all.
	AdminSince time.Time `json:"adminSince,omitzero"`

	kept bool
}

// ErrSenior is returned when an admin device tries to lower, block or forget an admin that is not newer than it.
var ErrSenior = errors.New("that device was an admin before this one; it can only be changed on the hub")

// ErrNotAdmin is returned when a device that is not an admin tries to change the device list.
var ErrNotAdmin = errors.New("this device is not allowed to do that")

// Outranks reports whether admin a may lower, block or forget admin b: only when b became an admin after a did.
// An admin with no recorded time counts as the earliest of all, so nobody outranks it, and two of them cannot
// touch each other.
func Outranks(a, b Device) bool {
	if b.AdminSince.IsZero() {
		return false
	}
	return a.AdminSince.IsZero() || a.AdminSince.Before(b.AdminSince)
}

// Store keeps the device list in a private file. Other processes, such as the devices command, may change the
// same file: every change re-reads it under a lock file first, and reads pick up outside changes within a second.
type Store struct {
	path string
	logf func(format string, args ...any)

	writeMu sync.Mutex

	mu         sync.Mutex
	devices    map[string]*Device
	skipped    []string
	raw        map[string]json.RawMessage
	noID       []json.RawMessage
	warnings   []string
	stamp      fileStamp
	badStamp   fileStamp
	reported   bool
	recovered  bool
	checked    time.Time
	generation uint64
}

// Open loads the device list at path, creating an empty one if the file does not exist. A damaged file is
// replaced by its backup copy <path>.bak when that one can be read; only when neither can be read is it refused.
func Open(path string) (*Store, error) { return OpenLogged(path, nil) }

// Seen records a contact from a device and returns its current entry. An unknown device starts as pending.
func (s *Store) Seen(id, name, user string) (Device, bool, error) {
	now := time.Now().UTC()
	s.mu.Lock()
	s.refreshLocked(false)
	if d, known := s.devices[id]; known && (d.kept || d.Name == name && d.User == user && now.Sub(d.LastSeen) <= seenInterval &&
		(d.Role != Pending || d.Code != "")) {
		out := *d
		s.mu.Unlock()
		return out, false, nil
	}
	s.mu.Unlock()

	var out Device
	var isNew bool
	err := s.change(func(devices map[string]*Device) error {
		d, known := devices[id]
		if !known {
			if len(devices) >= maxDevices {
				return errors.New("device list is full")
			}
			d = &Device{ID: id, Name: name, User: user, Role: Pending, FirstSeen: now, LastSeen: now}
			devices[id] = d
			isNew = true
			return nil
		}
		d.Name, d.User, d.LastSeen = name, user, now
		out = *d
		return nil
	})
	if err != nil {
		return Device{}, false, err
	}
	s.mu.Lock()
	if d, ok := s.devices[id]; ok {
		out = *d
	}
	s.mu.Unlock()
	return out, isNew, nil
}

// Lookup returns the device with id as the list has it, without recording a contact or adding the device. It
// picks up changes made by other processes like List does.
func (s *Store) Lookup(id string) (Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(false)
	d, ok := s.devices[id]
	if !ok {
		return Device{}, false
	}
	return *d, true
}

// List returns every device, newest contact first; devices seen at the same moment are in id order.
func (s *Store) List() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(false)
	out := make([]Device, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SetRole changes a known device's role, whatever the device is. It is for the hub itself: the devices command
// and the local page. A device becoming an admin is given the time it did, later than every other admin's.
func (s *Store) SetRole(id string, role Role) error {
	if !role.Valid() {
		return errors.New("unknown role")
	}
	return s.change(func(devices map[string]*Device) error {
		return setRole(devices, id, role)
	})
}

// SetRoleAs changes a device's role on behalf of the admin device actor. Lowering or blocking another admin is
// refused with ErrSenior unless that admin is newer than actor (see Outranks).
func (s *Store) SetRoleAs(actor, id string, role Role) error {
	if !role.Valid() {
		return errors.New("unknown role")
	}
	return s.change(func(devices map[string]*Device) error {
		if err := mayChange(devices, actor, id, role != Admin); err != nil {
			return err
		}
		return setRole(devices, id, role)
	})
}

// Remove forgets a device, whatever it is. It is for the hub itself. If the device contacts the app again it
// starts as pending.
func (s *Store) Remove(id string) error {
	return s.change(func(devices map[string]*Device) error {
		return remove(devices, id)
	})
}

// RemoveAs forgets a device on behalf of the admin device actor. Forgetting another admin is refused with
// ErrSenior unless that admin is newer than actor.
func (s *Store) RemoveAs(actor, id string) error {
	return s.change(func(devices map[string]*Device) error {
		if err := mayChange(devices, actor, id, true); err != nil {
			return err
		}
		return remove(devices, id)
	})
}

func mayChange(devices map[string]*Device, actor, id string, lowers bool) error {
	a, ok := devices[actor]
	if !ok || a.Role != Admin {
		return ErrNotAdmin
	}
	target, ok := devices[id]
	if !ok {
		return errors.New("unknown device")
	}
	if lowers && target.Role == Admin && !Outranks(*a, *target) {
		return ErrSenior
	}
	return nil
}

func setRole(devices map[string]*Device, id string, role Role) error {
	d, ok := devices[id]
	if !ok {
		return errors.New("unknown device")
	}
	if role != Pending || d.Role != Pending {
		d.Code = ""
	}
	switch {
	case role != Admin:
		d.AdminSince = time.Time{}
	case d.Role != Admin:
		d.AdminSince = newestAdmin(devices)
	}
	d.Role, d.kept = role, false
	return nil
}

// newestAdmin is the time given to a device becoming an admin now: the current time, moved past every other
// admin's time, so a clock that was set back never makes a new admin look older than an existing one.
func newestAdmin(devices map[string]*Device) time.Time {
	at := time.Now().UTC().Round(0)
	for _, d := range devices {
		if d.Role == Admin && !d.AdminSince.Before(at) {
			at = d.AdminSince.Add(time.Nanosecond)
		}
	}
	return at
}

func remove(devices map[string]*Device, id string) error {
	if _, ok := devices[id]; !ok {
		return errors.New("unknown device")
	}
	delete(devices, id)
	return nil
}

// newCode makes a 4-digit approval code that no pending device in devices has.
func newCode(devices map[string]*Device) (string, error) {
	taken := map[string]bool{}
	for _, d := range devices {
		if d.Role == Pending && d.Code != "" {
			taken[d.Code] = true
		}
	}
	if len(taken) >= 10000 {
		return "", errors.New("making an approval code: every code is in use")
	}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(10000))
		if err != nil {
			return "", fmt.Errorf("making an approval code: %w", err)
		}
		if code := fmt.Sprintf("%04d", n.Int64()); !taken[code] {
			return code, nil
		}
	}
}
