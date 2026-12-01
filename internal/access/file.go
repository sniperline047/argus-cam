package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"
)

// RefreshEvery is the longest a read goes without checking whether another process changed the file.
const RefreshEvery = time.Second

// LockWait is how long a change waits for another process to finish changing the device list.
const LockWait = 2 * time.Second

// errDamaged marks a device list file that exists but cannot be read as a list.
var errDamaged = errors.New("damaged")

type fileStamp struct {
	info os.FileInfo
}

func (a fileStamp) same(b fileStamp) bool {
	if a.info == nil || b.info == nil {
		return a.info == nil && b.info == nil
	}
	return os.SameFile(a.info, b.info) && a.info.ModTime().Equal(b.info.ModTime()) && a.info.Size() == b.info.Size()
}

func stampOf(path string) (fileStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, fmt.Errorf("checking the device list: %w", err)
	}
	return fileStamp{info: info}, nil
}

// OpenLogged is Open with a log for problems the owner should hear about: a damaged file, a backup copy used
// in its place, or a file other users could read.
func OpenLogged(path string, logf func(format string, args ...any)) (*Store, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := &Store{path: path, logf: logf, devices: map[string]*Device{}}
	s.removeOldTemps()
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0o600 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("making the device list private: %w", err)
		}
		logf("argus: the device list could be read by other users; it is now private")
	}
	if err := s.load(); err != nil {
		if !errors.Is(err, errDamaged) {
			return nil, err
		}
		l, bakErr := readList(path + ".bak")
		if bakErr != nil {
			return nil, fmt.Errorf("%w, and its backup copy could not be used either: %v", err, bakErr)
		}
		s.use(l)
		s.recovered = true
		s.badStamp, _ = stampOf(path)
		s.reported = true
		s.warn("the device list file is damaged; the backup copy saved before the last change is in use")
	}
	s.checked = time.Now()
	for _, why := range s.skipped {
		s.warn("device list: %s", why)
	}
	if s.needsCodes() {
		if err := s.change(func(map[string]*Device) error { return nil }); err != nil {
			logf("argus: could not give waiting devices their approval codes yet: %v", err)
		}
	}
	return s, nil
}

func (s *Store) use(l list) {
	s.devices, s.raw, s.noID, s.skipped = l.devices, l.raw, l.noID, l.skipped
}

func (s *Store) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.warnings = append(s.warnings, msg)
	s.logf("argus: %s", msg)
}

// Warnings lists problems with the device list in plain words, for /api/system.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string(nil), s.warnings...)
	if s.reported && !s.recovered {
		out = append(out, "the device list file is damaged; the last good copy is in use and changes are refused")
	}
	return out
}

func (s *Store) needsCodes() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.Role == Pending && d.Code == "" {
			return true
		}
	}
	return false
}

func (s *Store) removeOldTemps() {
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(s.path), ".devices-*"))
	for _, m := range matches {
		if info, err := os.Lstat(m); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > time.Minute {
			_ = os.Remove(m)
		}
	}
}

// Refresh re-reads the file now if another process changed it, so the server notices a change even when no
// device is making requests. Reads also do this on their own, at most once per RefreshEvery.
func (s *Store) Refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(true)
}

// Generation counts how many times a change made by another process has been picked up.
func (s *Store) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

func (s *Store) refreshLocked(now bool) {
	if !now && time.Since(s.checked) < RefreshEvery {
		return
	}
	s.checked = time.Now()
	stamp, err := stampOf(s.path)
	if err != nil || stamp.same(s.stamp) || stamp.same(s.badStamp) {
		return
	}
	if err := s.load(); err != nil {
		s.badStamp = stamp
		s.reportDamage(err)
	}
}

func (s *Store) reportDamage(err error) {
	if !s.reported {
		s.reported = true
		s.logf("argus: the device list file is damaged; keeping the last good copy: %v", err)
	}
}

// list is what a device list file holds: the usable devices and, kept exactly as found, the entries that cannot
// be used (no id, or an unknown role). A device with an unknown role is in devices as blocked, marked kept.
type list struct {
	devices map[string]*Device
	raw     map[string]json.RawMessage
	noID    []json.RawMessage
	skipped []string
}

var fourDigits = regexp.MustCompile(`^[0-9]{4}$`)

func readList(path string) (list, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return list{}, fmt.Errorf("reading the device list: %w", err)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return list{}, fmt.Errorf("device list %s is %w: %v", path, errDamaged, err)
	}
	l := list{devices: map[string]*Device{}, raw: map[string]json.RawMessage{}}
	for i, entry := range entries {
		var d Device
		if json.Unmarshal(entry, &d) != nil || d.ID == "" {
			l.noID = append(l.noID, entry)
			l.skipped = append(l.skipped, fmt.Sprintf("entry %d has no device id", i+1))
			continue
		}
		if !d.Role.Valid() {
			l.raw[d.ID] = entry
			l.skipped = append(l.skipped, fmt.Sprintf("device %s has the unknown role %q; it is treated as blocked and left in the file as it is", d.ID, d.Role))
			d.Role, d.Code, d.kept = Blocked, "", true
		}
		if d.Role != Pending || !fourDigits.MatchString(d.Code) {
			d.Code = ""
		}
		if d.Role != Admin {
			d.AdminSince = time.Time{}
		}
		l.devices[d.ID] = &d
	}
	return l, nil
}

// Skipped describes the entries in the file that were left out because they could not be used.
func (s *Store) Skipped() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.skipped...)
}

// load replaces the in-memory list with the file's contents. On error the list is left as it was.
func (s *Store) load() error {
	stamp, err := stampOf(s.path)
	if err != nil {
		return err
	}
	l := list{devices: map[string]*Device{}}
	if stamp.info != nil {
		if l, err = readList(s.path); err != nil {
			return err
		}
	}
	if !stamp.same(s.stamp) && !s.checked.IsZero() {
		s.generation++
	}
	if s.reported && !s.recovered {
		s.logf("argus: the device list file is readable again")
	}
	s.use(l)
	s.stamp, s.badStamp, s.reported, s.recovered = stamp, fileStamp{}, false, false
	return nil
}

func cloneDevices(in map[string]*Device) map[string]*Device {
	out := make(map[string]*Device, len(in))
	for id, d := range in {
		c := *d
		out[id] = &c
	}
	return out
}

// change takes the lock file, re-reads the list, applies apply to a copy, saves it, and only then makes the copy
// the current list, so a failed save changes nothing. The store's own lock is not held while waiting.
func (s *Store) change(apply func(devices map[string]*Device) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	mainGood := true
	if err := s.load(); err != nil {
		if !s.recovered || !errors.Is(err, errDamaged) {
			s.reportDamage(err)
			return err
		}
		mainGood = false
	}
	next := cloneDevices(s.devices)
	if err := apply(next); err != nil {
		return err
	}
	for _, d := range next {
		if d.Role == Pending && d.Code == "" {
			code, err := newCode(next)
			if err != nil {
				return err
			}
			d.Code = code
		}
	}
	if err := s.save(next, mainGood); err != nil {
		return err
	}
	if s.recovered {
		s.logf("argus: the device list file was rewritten from the backup copy")
	}
	stamp, err := stampOf(s.path)
	if err != nil {
		return err
	}
	s.devices, s.stamp, s.badStamp, s.reported, s.recovered = next, stamp, fileStamp{}, false, false
	return nil
}

func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the device list lock: %w", err)
	}
	deadline := time.Now().Add(LockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, fmt.Errorf("locking the device list: %w", err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("the device list is busy: another copy of argus is changing it; try again in a moment")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// save writes devices over the file, first keeping the current file as <name>.bak when it is a good list.
// Both writes reach the disk before save returns.
func (s *Store) save(devices map[string]*Device, mainGood bool) error {
	ids := make([]string, 0, len(devices))
	for id := range devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	entries := make([]json.RawMessage, 0, len(ids)+len(s.noID))
	for _, id := range ids {
		d := devices[id]
		if raw, ok := s.raw[id]; ok && d.kept {
			entries = append(entries, raw)
			continue
		}
		one, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("preparing the device list: %w", err)
		}
		entries = append(entries, one)
	}
	entries = append(entries, s.noID...)
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return fmt.Errorf("preparing the device list: %w", err)
	}
	if mainGood {
		old, err := os.ReadFile(s.path)
		switch {
		case err == nil:
			if err := writeAtomic(s.path+".bak", old); err != nil {
				return fmt.Errorf("keeping a backup of the device list: %w", err)
			}
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("reading the device list before saving: %w", err)
		}
	}
	if err := writeAtomic(s.path, data); err != nil {
		return fmt.Errorf("saving the device list: %w", err)
	}
	return nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".devices-*")
	if err != nil {
		return fmt.Errorf("creating a temporary file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("making the temporary file private: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flushing the temporary file to disk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing the temporary file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("putting the new file in place: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("opening the folder to flush it: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("flushing the folder to disk: %w", err)
	}
	return nil
}
