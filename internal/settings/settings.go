// Package settings keeps the choices made on the Alerts and Recording screens in a private JSON file.
// Unknown fields are refused in changes, so a typo is reported instead of silently lost; a file that cannot be
// read is moved aside and the defaults are used, so the app always starts.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"argus/internal/aside"
	"argus/internal/config"
)

// Recording modes.
const (
	RecordAlways   = "always"
	RecordOnMotion = "motion"
	RecordOff      = "off"
)

// Camera holds the switches for one camera, and the name and place in the list the owner gave it. An empty Name
// and a zero Order mean the ones from the settings file (.env).
type Camera struct {
	MotionAlerts bool   `json:"motionAlerts"`
	Recording    bool   `json:"recording"`
	Name         string `json:"name,omitempty"`
	Order        int    `json:"order,omitempty"`
	// Sensitivity is how easily movement is reported: low, medium or high. Empty means medium.
	Sensitivity string `json:"sensitivity,omitempty"`
}

// Limits on camera names and places.
const (
	MaxNameLength = 20
	MaxOrder      = 99
)

// Named is a camera as the owner sees it: its effective name and place.
type Named struct {
	ID    string
	Name  string
	Order int
}

// Effective returns the cameras in their effective order with their effective names: the owner's choice where
// there is one, else the settings file's name and position. Ties keep the settings file's order.
func Effective(s Settings, cams []config.Camera) []Named {
	out := make([]Named, 0, len(cams))
	for i, c := range cams {
		n := Named{ID: c.ID, Name: c.Name, Order: i + 1}
		if sc, ok := s.Cameras[c.ID]; ok {
			if sc.Name != "" {
				n.Name = sc.Name
			}
			if sc.Order != 0 {
				n.Order = sc.Order
			}
		}
		out = append(out, n)
	}
	slices.SortStableFunc(out, func(a, b Named) int { return a.Order - b.Order })
	return out
}

// WithEffective returns s with every camera's Name and Order filled in with the effective values.
func WithEffective(s Settings, cams []config.Camera) Settings {
	out := s.Clone()
	for _, n := range Effective(s, cams) {
		c := out.Cameras[n.ID]
		c.Name, c.Order = n.Name, n.Order
		if c.Sensitivity == "" {
			c.Sensitivity = "medium"
		}
		out.Cameras[n.ID] = c
	}
	return out
}

func checkCamera(id string, c Camera) error {
	if c.Name != "" {
		if n := utf8.RuneCountInString(c.Name); n > MaxNameLength {
			return fmt.Errorf("the name of %s may be at most %d characters", id, MaxNameLength)
		}
		if strings.IndexFunc(c.Name, unicode.IsControl) >= 0 {
			return fmt.Errorf("the name of %s may not hold control characters", id)
		}
	}
	switch c.Sensitivity {
	case "", "low", "medium", "high":
	default:
		return fmt.Errorf("the motion sensitivity of %s must be low, medium or high, not %q", id, c.Sensitivity)
	}
	if c.Order < 0 || c.Order > MaxOrder {
		return fmt.Errorf("the place of %s in the list must be from 1 to %d", id, MaxOrder)
	}
	return nil
}

// CleanName checks a camera name given by the owner and returns it trimmed: 1 to MaxNameLength characters, none of
// them control characters.
func CleanName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameLength {
		return "", fmt.Errorf("the name must have 1 to %d characters", MaxNameLength)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errors.New("the name may not hold control characters")
	}
	return name, nil
}

// Problems holds which problems send an alert. Cameras behind one router that drop together always become one
// alert about that router, so there is no separate switch for it.
type Problems struct {
	CameraOffline bool `json:"cameraOffline"`
}

// QuietHours is a daily period, in local time, when motion alerts are held back. From may be later than To,
// in which case the period runs over midnight. Times are written "HH:MM".
type QuietHours struct {
	Enabled bool   `json:"enabled"`
	From    string `json:"from"`
	To      string `json:"to"`
}

// Recording holds how video is kept. CapGB is the space all recordings together may use, in gigabytes (2^30
// bytes); each camera gets an equal share and its oldest recordings are deleted when it passes its share.
type Recording struct {
	Mode  string `json:"mode"`
	CapGB int    `json:"capGB"`
}

// Settings is everything the owner can change on the Alerts and Recording screens.
type Settings struct {
	Cameras     map[string]Camera `json:"cameras"`
	Problems    Problems          `json:"problems"`
	QuietHours  QuietHours        `json:"quietHours"`
	Recording   Recording         `json:"recording"`
	AlertSender string            `json:"alertSender"`
}

// Clone returns a deep copy.
func (s Settings) Clone() Settings {
	out := s
	out.Cameras = make(map[string]Camera, len(s.Cameras))
	for id, c := range s.Cameras {
		out.Cameras[id] = c
	}
	return out
}

// InQuietHours reports whether t falls inside the quiet hours, read in t's own time zone.
func (q QuietHours) InQuietHours(t time.Time) bool {
	if !q.Enabled {
		return false
	}
	from, err1 := minutes(q.From)
	to, err2 := minutes(q.To)
	if err1 != nil || err2 != nil || from == to {
		return false
	}
	now := t.Hour()*60 + t.Minute()
	if from < to {
		return now >= from && now < to
	}
	return now >= from || now < to
}

func minutes(hhmm string) (int, error) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return 0, fmt.Errorf("%q is not a time like 22:30", hhmm)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// Limits on the space recordings may use, in gigabytes, and the default when RECORD_MAX_GB is not set.
const (
	MinCapGB     = 1
	MaxCapGB     = 100000
	DefaultCapGB = 20
)

// retired lists settings that no longer exist, by section. They are ignored when sent and dropped from a saved
// settings file, so a page or a file from an earlier version still works.
var retired = map[string][]string{"problems": {"routerDown"}, "recording": {"keepDays"}}

// Defaults returns the settings used before the owner changes anything: motion alerts off and the recording switch
// on for every camera, camera-offline alerts on, quiet hours off (22:00 to 07:00 once switched on), recording off
// with DefaultCapGB of space, alerts sent by sender.
func Defaults(cameraIDs []string, sender string) Settings {
	s := Settings{
		Cameras:     map[string]Camera{},
		Problems:    Problems{CameraOffline: true},
		QuietHours:  QuietHours{From: "22:00", To: "07:00"},
		Recording:   Recording{Mode: RecordOff, CapGB: DefaultCapGB},
		AlertSender: sender,
	}
	for _, id := range cameraIDs {
		s.Cameras[id] = Camera{MotionAlerts: false, Recording: true}
	}
	return s
}

// ErrInvalid marks a change that was refused because of what it says, not because saving failed. Every such
// error's text starts with "settings not accepted: ".
var ErrInvalid = errors.New("settings not accepted")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Options describe a settings store. Senders are the alert senders that are set up, in the order they are
// listed to the owner; Default is the one used when nothing else was chosen and must be among them.
//
// CapGB, when not zero, is the default space for recordings (RECORD_MAX_GB). Room, if set, reports the largest
// capGB the drive can hold now (recordings kept plus free space, less a reserve), and whether it could tell; a
// change to capGB above it is refused.
type Options struct {
	Path    string
	Cameras []string
	Senders []string
	Default string
	CapGB   int
	Room    func() (int, bool)
	Logf    func(format string, args ...any)
}

// withoutRetired returns raw, a JSON object, without the keys in names (matched without regard to case). Anything
// that is not an object is returned as it is, for strict to refuse.
func withoutRetired(raw json.RawMessage, names []string) json.RawMessage {
	if len(names) == 0 {
		return raw
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return raw
	}
	dropped := false
	for k := range m {
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(k, n) }) {
			delete(m, k)
			dropped = true
		}
	}
	if !dropped {
		return raw
	}
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

func (s *Store) defaults() Settings {
	d := Defaults(s.opt.Cameras, s.opt.Default)
	if s.opt.CapGB != 0 {
		d.Recording.CapGB = s.opt.CapGB
	}
	return d
}

// Store is the settings file. It is safe for concurrent use.
type Store struct {
	opt Options

	mu       sync.Mutex
	current  Settings
	warnings []string
}

// Open is OpenWith with the first sender as the default and no log.
func Open(path string, cameraIDs, senders []string) (*Store, error) {
	def := ""
	if len(senders) > 0 {
		def = senders[0]
	}
	return OpenWith(Options{Path: path, Cameras: cameraIDs, Senders: senders, Default: def})
}

// OpenWith loads the settings. A missing file means defaults. The app always starts: a file that cannot be read
// as settings is moved aside as <path>.damaged-<time> and defaults are used; in a readable file, anything that is
// no longer valid (a camera no longer listed, a sender no longer set up, a bad value) falls back to its default
// and the rest is kept. Each such problem is logged once and kept for Warnings.
func OpenWith(opt Options) (*Store, error) {
	if len(opt.Senders) == 0 || !slices.Contains(opt.Senders, opt.Default) {
		return nil, errors.New("opening the settings: no usable alert sender")
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	opt.Cameras, opt.Senders = slices.Clone(opt.Cameras), slices.Clone(opt.Senders)
	s := &Store{opt: opt}
	s.current = s.defaults()
	data, err := os.ReadFile(opt.Path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the settings: %w", err)
	}
	if info, err := os.Stat(opt.Path); err == nil && info.Mode().Perm() != 0o600 {
		if err := os.Chmod(opt.Path, 0o600); err != nil {
			return nil, fmt.Errorf("making the settings private: %w", err)
		}
		opt.Logf("argus: the settings file could be read by other users; it is now private")
	}
	loaded := s.current.Clone()
	if err := merge(data, &loaded, nil); err != nil {
		kept, rerr := aside.Move(opt.Path)
		if rerr != nil {
			return nil, rerr
		}
		s.warn("the settings file could not be read (%s); it was kept as %s and the defaults are in use", strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "), filepath.Base(kept))
		return s, nil
	}
	s.current = s.repair(loaded)
	return s, nil
}

func (s *Store) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.warnings = append(s.warnings, msg)
	s.opt.Logf("argus: %s", msg)
}

// repair keeps what is valid in loaded and puts defaults back for the rest.
func (s *Store) repair(loaded Settings) Settings {
	def := s.defaults()
	out := loaded.Clone()
	for id := range out.Cameras {
		if !slices.Contains(s.opt.Cameras, id) {
			delete(out.Cameras, id)
		}
	}
	for _, id := range s.opt.Cameras {
		if _, ok := out.Cameras[id]; !ok {
			out.Cameras[id] = def.Cameras[id]
		}
		if c := out.Cameras[id]; checkCamera(id, c) != nil {
			s.warn("the saved name or place of %s was not valid; the one from the settings file is used", id)
			c.Name, c.Order = "", 0
			out.Cameras[id] = c
		}
	}
	if err := checkQuietHours(out.QuietHours); err != nil {
		s.warn("the saved quiet hours were not valid (%v); the default quiet hours are in use", err)
		out.QuietHours = def.QuietHours
	}
	if err := checkMode(out.Recording.Mode); err != nil {
		s.warn("the saved recording mode was not valid; recording is off")
		out.Recording.Mode = def.Recording.Mode
	}
	if err := checkCapGB(out.Recording.CapGB); err != nil {
		s.warn("the saved space for recordings was not valid; %d GB is used", def.Recording.CapGB)
		out.Recording.CapGB = def.Recording.CapGB
	}
	if !slices.Contains(s.opt.Senders, out.AlertSender) {
		s.warn("alerts were set to go to %q, which is not set up in the settings file; they go to %q instead", out.AlertSender, s.opt.Default)
		out.AlertSender = s.opt.Default
	}
	return out
}

// Warnings lists problems found when opening, in plain words.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.warnings)
}

// Get returns a copy of the current settings.
func (s *Store) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current.Clone()
}

// SetCameras tells the store which cameras there are now, after one was added or removed in the app. A new camera
// gets the default switches and a removed one loses its switches, name and place. The change is in use at once
// even when saving it fails; the error then only says the file still holds the old list, which is harmless because
// camera ids are never used twice and the file is put right on the next save or start.
func (s *Store) SetCameras(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opt.Cameras = slices.Clone(ids)
	def := s.defaults()
	next := s.current.Clone()
	for id := range next.Cameras {
		if !slices.Contains(ids, id) {
			delete(next.Cameras, id)
		}
	}
	for _, id := range ids {
		if _, ok := next.Cameras[id]; !ok {
			next.Cameras[id] = def.Cameras[id]
		}
	}
	s.current = next
	return s.save(next)
}

// Senders lists the alert senders that may be chosen, in a fixed order.
func (s *Store) Senders() []string { return slices.Clone(s.opt.Senders) }

// Apply reads a change written as JSON in the same shape as Settings. Every field may be left out and keeps its
// current value; this goes all the way down, so {"cameras":{"cam2":{"motionAlerts":false}}} changes only that one
// switch. Key names match without regard to case. Unknown fields, unknown cameras, a section given as null and bad
// values are refused, and then nothing changes. The new settings are saved before they are returned.
func (s *Store) Apply(change []byte) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.current.Clone()
	if err := merge(change, &next, s.opt.Cameras); err != nil {
		return Settings{}, err
	}
	if err := s.validate(next); err != nil {
		return Settings{}, invalid("%v", err)
	}
	if next.Recording.CapGB > s.current.Recording.CapGB && s.opt.Room != nil {
		if room, ok := s.opt.Room(); ok && next.Recording.CapGB > room {
			return Settings{}, invalid("this drive has room for at most %d GB of recordings", max(room, 0))
		}
	}
	if err := s.save(next); err != nil {
		return Settings{}, err
	}
	s.current = next
	return next.Clone(), nil
}

type shadow struct {
	Cameras     json.RawMessage `json:"cameras"`
	Problems    json.RawMessage `json:"problems"`
	QuietHours  json.RawMessage `json:"quietHours"`
	Recording   json.RawMessage `json:"recording"`
	AlertSender json.RawMessage `json:"alertSender"`
}

// merge applies data onto onto field by field. When cameras is not nil, only those camera ids may appear;
// otherwise (reading the file) any id is accepted and sorted out later.
func merge(data []byte, onto *Settings, cameras []string) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return invalid("the change is empty")
	}
	var top shadow
	if err := strict(data, &top, ""); err != nil {
		return err
	}
	sections := []struct {
		name string
		raw  json.RawMessage
		into any
	}{
		{"problems", top.Problems, &onto.Problems},
		{"quietHours", top.QuietHours, &onto.QuietHours},
		{"recording", top.Recording, &onto.Recording},
		{"alertSender", top.AlertSender, &onto.AlertSender},
	}
	for _, sec := range sections {
		if sec.raw == nil {
			continue
		}
		if string(bytes.TrimSpace(sec.raw)) == "null" {
			return invalid("%s cannot be empty", sec.name)
		}
		if err := strict(withoutRetired(sec.raw, retired[sec.name]), sec.into, sec.name+"."); err != nil {
			return err
		}
	}
	if top.Cameras == nil {
		return nil
	}
	if string(bytes.TrimSpace(top.Cameras)) == "null" {
		return invalid("cameras cannot be empty")
	}
	var cams map[string]json.RawMessage
	if err := strict(top.Cameras, &cams, "cameras."); err != nil {
		return err
	}
	if onto.Cameras == nil {
		onto.Cameras = map[string]Camera{}
	}
	for id, raw := range cams {
		if cameras != nil && !slices.Contains(cameras, id) {
			return invalid("there is no camera %q", id)
		}
		if string(bytes.TrimSpace(raw)) == "null" {
			return invalid("cameras.%s cannot be empty", id)
		}
		c := onto.Cameras[id]
		if err := strict(raw, &c, "cameras."+id+"."); err != nil {
			return err
		}
		var given struct {
			Name  *string `json:"name"`
			Order *int    `json:"order"`
		}
		_ = json.Unmarshal(raw, &given)
		if given.Name != nil {
			c.Name = strings.TrimSpace(*given.Name)
			if c.Name == "" {
				return invalid("the name of %s must have 1 to %d characters", id, MaxNameLength)
			}
		}
		if given.Order != nil && *given.Order < 1 {
			return invalid("the place of %s in the list must be from 1 to %d", id, MaxOrder)
		}
		onto.Cameras[id] = c
	}
	return nil
}

// strict decodes one JSON value into v, refusing unknown fields and trailing data, with plain-words errors.
func strict(data []byte, v any, prefix string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case err == nil:
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return invalid("the change is not complete JSON")
	case errors.As(err, &syntax):
		return invalid("the change is not valid JSON")
	case errors.As(err, &typ):
		field := typ.Field
		if field == "" {
			return invalid("%s has the wrong kind of value", strings.TrimSuffix(prefix, "."))
		}
		return invalid("%s%s has the wrong kind of value", prefix, field)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return invalid("there is no setting called %s%s", prefix, strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`))
	default:
		return invalid("the change could not be read")
	}
	if dec.More() {
		return invalid("the change holds more than one value")
	}
	return nil
}

var hhmm = regexp.MustCompile(`^\d\d:\d\d$`)

func checkQuietHours(q QuietHours) error {
	for name, v := range map[string]string{"start": q.From, "end": q.To} {
		if !hhmm.MatchString(v) {
			return fmt.Errorf("quiet hours %s %q is not a time written HH:MM, like 07:05", name, v)
		}
		if _, err := minutes(v); err != nil {
			return fmt.Errorf("quiet hours %s: %w", name, err)
		}
	}
	if q.Enabled && q.From == q.To {
		return errors.New("quiet hours cannot start and end at the same time")
	}
	return nil
}

func checkMode(mode string) error {
	switch mode {
	case RecordAlways, RecordOnMotion, RecordOff:
		return nil
	}
	return fmt.Errorf("recording mode must be always, motion or off, not %q", mode)
}

func checkCapGB(n int) error {
	if n < MinCapGB || n > MaxCapGB {
		return fmt.Errorf("the space for recordings must be from %d to %d GB, not %d", MinCapGB, MaxCapGB, n)
	}
	return nil
}

func (s *Store) validate(v Settings) error {
	for id := range v.Cameras {
		if !slices.Contains(s.opt.Cameras, id) {
			return fmt.Errorf("there is no camera %q", id)
		}
	}
	if len(v.Cameras) != len(s.opt.Cameras) {
		return errors.New("every camera must be listed")
	}
	for id, c := range v.Cameras {
		if err := checkCamera(id, c); err != nil {
			return err
		}
	}
	if err := checkQuietHours(v.QuietHours); err != nil {
		return err
	}
	if err := checkMode(v.Recording.Mode); err != nil {
		return err
	}
	if err := checkCapGB(v.Recording.CapGB); err != nil {
		return err
	}
	if !slices.Contains(s.opt.Senders, v.AlertSender) {
		return fmt.Errorf("the alert sender %q is not set up; choose one of %s", v.AlertSender, strings.Join(s.opt.Senders, ", "))
	}
	return nil
}

func (s *Store) save(v Settings) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("saving the settings: %w", err)
	}
	dir := filepath.Dir(s.opt.Path)
	tmp, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return fmt.Errorf("saving the settings: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the settings: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("saving the settings: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flushing the settings to disk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("saving the settings: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.opt.Path); err != nil {
		return fmt.Errorf("saving the settings: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
