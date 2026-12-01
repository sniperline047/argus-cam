// Package devicecmd is the command-line way to see and change the device list, for when the page cannot be used.
// It reads only the settings file and the device list; it never contacts the cameras or the network.
package devicecmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"argus/internal/access"
	"argus/internal/config"
)

// Usage explains the command's forms.
const Usage = `usage:
  argus -env FILE devices list
  argus -env FILE devices set-role DEVICE-ID ROLE   (ROLE is admin, viewer, pending or blocked)
  argus -env FILE devices forget DEVICE-ID`

// ErrUsage is returned when the arguments do not match any form of the command.
var ErrUsage = errors.New(Usage)

// Run carries out args, which start with "devices", against the device list in the state folder named by
// the settings file at envPath. It is safe to use while the app is running.
func Run(envPath string, args []string, out io.Writer) error {
	if len(args) < 2 || args[0] != "devices" {
		return ErrUsage
	}
	cfg, err := config.Load(envPath)
	if err != nil {
		return err
	}
	if err := sameOwner(cfg.StateDir); err != nil {
		return err
	}
	store, err := access.OpenLogged(filepath.Join(cfg.StateDir, "devices.json"), func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	})
	if err != nil {
		return err
	}
	switch {
	case args[1] == "list" && len(args) == 2:
		return List(store, out)
	case args[1] == "set-role" && len(args) == 4:
		role := access.Role(args[3])
		if !role.Valid() {
			return fmt.Errorf("%q is not a role; use admin, viewer, pending or blocked", args[3])
		}
		if err := store.SetRole(args[2], role); err != nil {
			return fmt.Errorf("changing the role of %s: %w", args[2], err)
		}
		_, err := fmt.Fprintf(out, "%s is now %s\n", describe(store, args[2]), role)
		return err
	case args[1] == "forget" && len(args) == 3:
		name := describe(store, args[2])
		if err := store.Remove(args[2]); err != nil {
			return fmt.Errorf("forgetting %s: %w", args[2], err)
		}
		_, err := fmt.Fprintf(out, "%s was forgotten; if it opens the page again it will wait for approval\n", name)
		return err
	}
	return ErrUsage
}

// List prints the devices as a plain table, newest contact first. CODE is the approval code of a pending device.
func List(store *access.Store, out io.Writer) error {
	devices := store.List()
	if len(devices) == 0 {
		if _, err := fmt.Fprintln(out, "No devices have opened the page yet."); err != nil {
			return err
		}
		return listSkipped(store, out)
	}
	rows := [][]string{{"ID", "NAME", "ROLE", "CODE", "USER", "LAST USED"}}
	for _, d := range devices {
		seen := "never"
		if !d.LastSeen.IsZero() {
			seen = d.LastSeen.Local().Format(time.DateTime)
		}
		code := d.Code
		if code == "" {
			code = "-"
		}
		rows = append(rows, []string{d.ID, d.Name, string(d.Role), code, d.User, seen})
	}
	if err := writeTable(out, rows); err != nil {
		return err
	}
	return listSkipped(store, out)
}

// columnGap is the number of spaces between the widest cell of a column and the next column.
const columnGap = 2

// writeTable prints rows as columns that line up on a terminal, measuring each cell by the space it takes on
// screen (see Width), not by its number of characters.
func writeTable(out io.Writer, rows [][]string) error {
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], Width(cell))
		}
	}
	var b strings.Builder
	for _, row := range rows {
		for i, cell := range row {
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-Width(cell)+columnGap))
			}
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// wide lists the characters a terminal draws two columns wide: East Asian wide and full-width forms, and emoji.
var wide = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x1100, Hi: 0x115F, Stride: 1},
		{Lo: 0x231A, Hi: 0x231B, Stride: 1},
		{Lo: 0x2E80, Hi: 0x303E, Stride: 1},
		{Lo: 0x3041, Hi: 0xA4CF, Stride: 1},
		{Lo: 0xAC00, Hi: 0xD7A3, Stride: 1},
		{Lo: 0xF900, Hi: 0xFAFF, Stride: 1},
		{Lo: 0xFE30, Hi: 0xFE6F, Stride: 1},
		{Lo: 0xFF00, Hi: 0xFF60, Stride: 1},
		{Lo: 0xFFE0, Hi: 0xFFE6, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1F300, Hi: 0x1F64F, Stride: 1},
		{Lo: 0x1F680, Hi: 0x1F6FF, Stride: 1},
		{Lo: 0x1F900, Hi: 0x1FAFF, Stride: 1},
		{Lo: 0x20000, Hi: 0x3FFFD, Stride: 1},
	},
}

const (
	zeroWidthJoiner = 0x200D
	emojiSelector   = 0xFE0F
)

// Width is the number of terminal columns s takes: two for East Asian wide characters and emoji, none for marks
// that sit on the character before them, joiners and other invisible characters, one for everything else. A
// character followed by the emoji selector is drawn as an emoji, two wide; characters joined into one emoji count
// once. Terminals differ on the rarer cases, so this follows the common ones.
func Width(s string) int {
	total, last, joined := 0, 0, false
	for _, r := range s {
		switch {
		case r == zeroWidthJoiner:
			joined = true
			continue
		case r == emojiSelector:
			total += 2 - last
			last = 2
			continue
		case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || unicode.IsControl(r):
			continue
		}
		if joined {
			joined = false
			continue
		}
		last = 1
		if unicode.Is(wide, r) {
			last = 2
		}
		total += last
	}
	return total
}

func listSkipped(store *access.Store, out io.Writer) error {
	for _, why := range store.Skipped() {
		if _, err := fmt.Fprintf(out, "Not shown, could not be used: %s\n", why); err != nil {
			return err
		}
	}
	return nil
}

// sameOwner refuses to go on when the state folder belongs to another user, so running the command as the wrong
// user (for example root) cannot leave files the app cannot read. A missing folder is fine.
func sameOwner(dir string) error {
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking the state folder: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("the state folder %s belongs to another user; run this command as the user the app runs as", dir)
	}
	return nil
}

func describe(store *access.Store, id string) string {
	for _, d := range store.List() {
		if d.ID == id && d.Name != "" {
			return fmt.Sprintf("%s (%s)", d.Name, id)
		}
	}
	return id
}
