// Package cloudcmd is the "argus cloud" commands. "cloud test" uploads and deletes a tiny file so the owner can check
// that the cloud storage settings work. "cloud keygen" makes the pair of keys that uploaded clips are locked and
// unlocked with, "cloud keynumber" says which pair an unlocking key belongs to, "cloud lock" locks one file for a
// trial, and "cloud unlock" opens one downloaded clip; those four read no settings file, so they run on the owner's
// own computer, away from the hub.
package cloudcmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"argus/internal/certroots"
	"argus/internal/cloud"
	"argus/internal/config"
	"argus/internal/dnsfix"
	"argus/internal/lockbox"
)

// Usage explains the commands.
const Usage = `usage:
  argus -env FILE cloud test
  argus cloud keygen -out KEY-FILE
  argus cloud keynumber [-key KEY-FILE]
  argus cloud lock -to LOCKING-KEY [-out LOCKED-FILE] FILE
  argus cloud unlock [-key KEY-FILE] [-out CLIP-FILE] [-renamed] LOCKED-FILE
      without -key the unlocking key is piped in on standard input; it is never given on the command line
      and never typed or pasted at the keyboard
      -renamed unlocks a file that you renamed or moved yourself after downloading it`

// ErrUsage is returned when the arguments are not one of the commands.
var ErrUsage = errors.New(Usage)

// Run is RunWith reading the unlocking key, when one is asked for and no key file is named, from a pipe.
func Run(envPath string, args []string, out io.Writer) error {
	return RunWith(envPath, args, os.Stdin, out)
}

// RunWith carries out args, which start with "cloud". Only "cloud test" reads the settings file at envPath.
func RunWith(envPath string, args []string, in io.Reader, out io.Writer) error {
	if len(args) < 2 || args[0] != "cloud" {
		return ErrUsage
	}
	switch {
	case args[1] == "test" && len(args) == 2:
		return runTest(envPath, out)
	case args[1] == "keygen":
		return keygen(args[2:], out)
	case args[1] == "keynumber":
		return keynumber(args[2:], in, out)
	case args[1] == "lock":
		return lock(args[2:], out)
	case args[1] == "unlock":
		return unlock(args[2:], in, out)
	}
	return ErrUsage
}

// runTest checks the cloud settings of the settings file at envPath. Like the app at start, it first uses the
// certificate authorities and name servers a system without its own (Android) needs, so the test reaches the
// storage service from the same places the app does.
func runTest(envPath string, out io.Writer) error {
	cfg, err := config.Load(envPath)
	if err != nil {
		return err
	}
	certroots.Apply()
	dnsfix.Apply(cfg.DNSServers)
	if !cfg.Cloud.On() {
		return errors.New("cloud upload is not set up: fill in CLOUD_ENDPOINT, CLOUD_BUCKET, CLOUD_REGION, CLOUD_ACCESS_KEY and CLOUD_SECRET_KEY in the settings file")
	}
	s3, err := cloud.NewS3(cfg.Cloud)
	if err != nil {
		return err
	}
	err = Test(context.Background(), s3, cfg.Cloud.Bucket, cfg.Cloud.LockKey, out)
	_ = cloud.SaveResult(filepath.Join(cfg.StateDir, "cloud-queue.json"), err)
	if err != nil {
		return err
	}
	switch {
	case !cfg.Cloud.LockKey.IsZero():
	case cfg.Cloud.Unlocked:
		_, err = fmt.Fprintln(out, "Clips will be uploaded unlocked, because the settings file says CLOUD_ENCRYPT=off.")
	default:
		_, err = fmt.Fprintf(out, "The app will not start with these settings yet: %s.\n", strings.TrimPrefix(config.NoLockKey, "settings file: "))
	}
	return err
}

// Test uploads a tiny file to s3, deletes it again and says how it went. With a locking key the file is locked
// first, the way clips are, and the key number is printed: the test cannot tell whether the owner holds the
// unlocking key of that pair, so it says so and does not call the locking key working.
func Test(ctx context.Context, s3 *cloud.S3, bucket string, lockKey lockbox.PublicKey, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	key := "argus-test-" + time.Now().UTC().Format("20060102T150405Z") + ".txt"
	body, contentType, what := []byte("argus cloud test; safe to delete\n"), "text/plain", "a test file"
	if !lockKey.IsZero() {
		var locked bytes.Buffer
		if _, err := lockbox.Lock(&locked, bytes.NewReader(body), lockKey, key); err != nil {
			return fmt.Errorf("locking the test file: %w", err)
		}
		key += lockbox.Suffix
		body, contentType, what = locked.Bytes(), cloud.ContentType(key), "a locked test file"
	}
	if err := s3.PutBytes(ctx, key, body, contentType); err != nil {
		plain, _ := cloud.Explain(err)
		return &failed{fmt.Sprintf("uploading %s failed: %s", what, plain), err}
	}
	if err := s3.Delete(ctx, key); err != nil {
		plain, _ := cloud.Explain(err)
		return &failed{fmt.Sprintf("the test file %s was uploaded but could not be deleted; delete it by hand: %s", key, plain), err}
	}
	if lockKey.IsZero() {
		_, err := fmt.Fprintf(out, "Uploaded and deleted a test file in bucket %s: the cloud settings work.\n", bucket)
		return err
	}
	_, err := fmt.Fprintf(out, `Uploaded and deleted a locked test file in bucket %s: the cloud settings work.
Clips will be locked with key number %s. Only the unlocking key with the same number can open them, and this test
cannot check that you still have it: on your own computer, "argus cloud keynumber -key KEY-FILE" must print the same number.
`, bucket, lockKey.Number())
	return err
}

// failed is a plain message that still lets the cloud outcome be recorded.
type failed struct {
	msg   string
	cause error
}

func (f *failed) Error() string { return f.msg }
func (f *failed) Unwrap() error { return f.cause }

func flags(name string) *flag.FlagSet {
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	return set
}

// keygen makes a new key pair, writes the unlocking key to a new private file and prints the settings line that
// holds the locking key, with the key number of the pair. It never prints the unlocking key and never replaces a file.
func keygen(args []string, out io.Writer) error {
	set := flags("cloud keygen")
	path := set.String("out", "", "")
	if set.Parse(args) != nil || set.NArg() != 0 || *path == "" {
		return ErrUsage
	}
	key, err := lockbox.GenerateKey()
	if err != nil {
		return err
	}
	text, err := key.Text()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case errors.Is(err, os.ErrExist):
		return fmt.Errorf("%s already exists and was left as it is. It may hold a key you still need: choose another file name", *path)
	case err != nil:
		return fmt.Errorf("creating the key file: %w", err)
	}
	if err := writeKey(f, text); err != nil {
		_ = os.Remove(*path)
		return fmt.Errorf("writing the key file %s: %w", *path, err)
	}
	public := key.Public()
	_, err = fmt.Fprintf(out, `The unlocking key is in %[1]s (one line). Copy that line into your password manager, then delete the file.
Whoever has the unlocking key can watch the uploaded clips. If it is lost, clips locked with it can never be opened
again, by anyone. Keep it away from the hub.

This pair of keys has key number %[2]s. Note the number next to the unlocking key. The hub shows the
number of the key it locks with when it starts and in "cloud test"; if that is not this number, the hub is locking
with another pair and this unlocking key will not open its clips.

Paste this line into the settings file on the hub. It cannot open clips, but keep it private all the same: anyone
who has it could make clips that look as if they came from your cameras.

CLOUD_ENCRYPT_PUBLIC_KEY=%[3]s

Before you trust the pair with footage, try it once on this computer with any small file:

  argus cloud lock -to %[3]s FILE
  argus cloud unlock -key %[1]s -out FILE-unlocked FILE.enc
`, *path, public.Number(), public)
	return err
}

func writeKey(f *os.File, text string) error {
	err := f.Chmod(0o600)
	if err == nil {
		_, err = f.WriteString(text + "\n")
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// keynumber prints the key number of an unlocking key, so the owner can compare it with the number the hub shows,
// without unlocking anything.
func keynumber(args []string, in io.Reader, out io.Writer) error {
	set := flags("cloud keynumber")
	keyPath := set.String("key", "", "")
	if set.Parse(args) != nil || set.NArg() != 0 {
		return ErrUsage
	}
	key, err := readKey(*keyPath, in)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, `This unlocking key has key number %s.
It opens the clips of a hub that shows the same number when it starts and in "cloud test", and no others.
`, key.Public().Number())
	return err
}

// SettingsName is the name of the settings line that holds the locking key; "cloud lock" accepts the whole line.
const SettingsName = "CLOUD_ENCRYPT_PUBLIC_KEY="

// lock locks one file on this computer with a locking key given on the command line, the way the hub locks a clip,
// so the owner can try a pair of keys before trusting it with footage. It never replaces a file.
func lock(args []string, out io.Writer) error {
	set := flags("cloud lock")
	keyText := set.String("to", "", "")
	lockedPath := set.String("out", "", "")
	if set.Parse(args) != nil || set.NArg() != 1 || *keyText == "" {
		return ErrUsage
	}
	plainPath := set.Arg(0)
	key, err := lockbox.ParsePublicKey(strings.TrimPrefix(strings.TrimSpace(*keyText), SettingsName))
	switch {
	case errors.Is(err, lockbox.ErrPrivateGiven):
		return fmt.Errorf("what was given after -to: %w. %s", err, typedKey)
	case err != nil:
		return fmt.Errorf("what was given after -to: %w", err)
	}
	name := filepath.Base(plainPath)
	if !plainName(name) {
		return fmt.Errorf("%s has a name that a locked file cannot carry safely; copy it to a file with a plain name first", plainPath)
	}
	if *lockedPath == "" {
		*lockedPath = plainPath + lockbox.Suffix
	}
	src, err := os.Open(plainPath)
	if err != nil {
		return fmt.Errorf("opening the file to lock: %w", err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not an ordinary file", plainPath)
	}
	if exists(*lockedPath) {
		return fmt.Errorf("%s already exists and was left as it is; choose another name with -out LOCKED-FILE", *lockedPath)
	}
	part, err := startPart(*lockedPath+PartSuffix, info)
	if err != nil {
		return err
	}
	defer part.Close()
	_, err = lockbox.Lock(part, src, key, name)
	if err == nil {
		err = part.Sync()
	}
	if err == nil {
		err = place(part.Name(), *lockedPath)
	}
	if err != nil {
		return discard(part.Name(), plainPath+" was not locked", err)
	}
	_, err = fmt.Fprintf(out, `Locked %s into %s with key number %s, under the name %q.
Now unlock it with the unlocking key you kept. If that gives the file back, the pair matches:

  argus cloud unlock -key KEY-FILE -out NEW-FILE %s
`, plainPath, *lockedPath, key.Number(), name, *lockedPath)
	return err
}

// typedKey is what the owner is told when the unlocking key itself turned up on the command line.
const typedKey = "It was typed on the command line, so it may now be in this computer's command history, where it does not belong: remove it from the history, and if anyone else uses this computer, make a new pair of keys for the hub"

// PartSuffix ends the name of the working copy a file is written to before it is moved into place. A file with this
// ending is never a whole clip.
const PartSuffix = ".part"

// MaxKeyText is the most that is read when looking for an unlocking key.
const MaxKeyText = 4096

// unlock opens one locked file with the unlocking key from a private file or from a pipe. The clip is written to a
// working copy beside where it will go and moved into place only when the whole locked file checked out and the
// name it was locked under fits the file that was given, so nothing that looks like a clip is ever left half done.
func unlock(args []string, in io.Reader, out io.Writer) error {
	set := flags("cloud unlock")
	keyPath := set.String("key", "", "")
	clipPath := set.String("out", "", "")
	renamed := set.Bool("renamed", false, "")
	if set.Parse(args) != nil || set.NArg() != 1 {
		return ErrUsage
	}
	lockedPath := set.Arg(0)
	locked, err := os.Open(lockedPath)
	if err != nil {
		return fmt.Errorf("opening the locked file: %w", err)
	}
	defer locked.Close()
	var start bytes.Buffer
	label, err := lockbox.ReadLabel(io.TeeReader(locked, &start))
	if err != nil {
		return fmt.Errorf("%s was not unlocked and nothing was kept: %w", lockedPath, err)
	}
	if *clipPath == "" {
		base := label.Name[strings.LastIndex(label.Name, "/")+1:]
		if !plainName(base) {
			return fmt.Errorf("%s is marked with the name %q, which is not safe to use as a file name, so say where the unlocked clip should go: add -out CLIP-FILE before the file name", lockedPath, label.Name)
		}
		*clipPath = filepath.Join(filepath.Dir(lockedPath), base)
	}
	if exists(*clipPath) {
		return fmt.Errorf("%s already exists and was left as it is; choose another name with -out CLIP-FILE", *clipPath)
	}
	key, err := readKey(*keyPath, in)
	if err != nil {
		return err
	}
	source, err := locked.Stat()
	if err != nil {
		return fmt.Errorf("checking the locked file: %w", err)
	}
	part, err := startPart(*clipPath+PartSuffix, source)
	if err != nil {
		return err
	}
	defer part.Close()
	refused := lockedPath + " was not unlocked"
	name, err := lockbox.Unlock(part, io.MultiReader(&start, locked), key)
	if err == nil && name != label.Name {
		err = lockbox.ErrDamaged
	}
	if err == nil {
		err = part.Sync()
	}
	if err != nil {
		return discard(part.Name(), refused, err)
	}
	fit, given := compare(name, lockedPath)
	if fit == differs && !*renamed {
		return discard(part.Name(), refused, fmt.Errorf("it was locked under the name %q, but the file you gave is %q. If you did not rename or move it yourself, files may have been swapped or relabelled in the storage, and this is not the clip its label says. If you did rename or move it, run the command again with -renamed", name, given))
	}
	if err := place(part.Name(), *clipPath); err != nil {
		return discard(part.Name(), refused, err)
	}
	if _, err := fmt.Fprintf(out, "Unlocked %s into %s.\nIt was locked under the name %q.\n", lockedPath, *clipPath, name); err != nil {
		return err
	}
	switch fit {
	case differs:
		_, err = fmt.Fprintf(out, "The file you gave is %q; you said you renamed or moved it yourself, so it was unlocked all the same.\n", given)
	case nameOnly:
		_, err = fmt.Fprintln(out, "Only the file name could be compared with that: the folder the file is in does not say which camera and day it came from, as is usual after a download. Check that the camera and day in the name above are the ones you asked for.")
	}
	return err
}

// How the name a clip was locked under compares with the locked file that was handed in.
const (
	whole = iota
	nameOnly
	differs
)

// compare sets the name a clip was locked under against the path of the locked file, without its ending. The file
// names must be the same. The folders can be compared only when the file still sits in folders like the storage's:
// if every folder of the name is there, the whole name fits; if none is, only the file name could be compared; if
// some are and some are not, the file is filed under another camera or day and the names differ. given is the end
// of the path that was compared, for showing to the owner.
func compare(name, lockedPath string) (fit int, given string) {
	path := filepath.Clean(lockedPath)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	have := strings.Split(filepath.ToSlash(path), "/")
	want := strings.Split(name, "/")
	shown := strings.Join(have[max(len(have)-len(want), 0):], "/")
	last := len(have) - 1
	if strings.TrimSuffix(have[last], lockbox.Suffix) != want[len(want)-1] {
		return differs, have[last]
	}
	folders, same := len(want)-1, 0
	for i := 1; i <= folders; i++ {
		if last-i >= 0 && have[last-i] == want[folders-i] {
			same++
		}
	}
	switch same {
	case folders:
		return whole, shown
	case 0:
		return nameOnly, shown
	}
	return differs, shown
}

// plainName reports whether name is safe to use as the name of a file in a folder: one path element, not hidden,
// not an option, of printable characters only.
func plainName(name string) bool {
	if name == "" || len(name) > 200 || name[0] == '.' || name[0] == '-' {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) || strings.ContainsRune(`/\:`, r) {
			return false
		}
	}
	return true
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// startPart opens the working copy at path, private and empty. One left behind by a run that was stopped is used
// again; one that another run is writing at this moment is refused, and so is a path that is the file being read,
// source, itself.
func startPart(path string, source os.FileInfo) (*os.File, error) {
	for range 3 {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, fmt.Errorf("starting the working copy: %w", err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, fmt.Errorf("another run of this command is writing %s at this moment; wait for it to finish", path)
		}
		mine, err := f.Stat()
		there, lerr := os.Lstat(path)
		if err == nil && lerr == nil && os.SameFile(mine, there) {
			if !mine.Mode().IsRegular() || os.SameFile(mine, source) {
				f.Close()
				return nil, fmt.Errorf("%s is in the way of the working copy and was left as it is; choose another name with -out", path)
			}
			if err := errors.Join(f.Chmod(0o600), f.Truncate(0)); err != nil {
				f.Close()
				return nil, fmt.Errorf("starting the working copy: %w", err)
			}
			return f, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("the working copy %s kept changing under this command; try again", path)
}

// errInTheWay is why place refused to move a working copy.
var errInTheWay = errors.New("a file with the name it should get appeared meanwhile and was left as it is; choose another name with -out")

// place moves the finished working copy at part to path, which must not exist.
func place(part, path string) error {
	if exists(path) {
		return errInTheWay
	}
	if err := os.Rename(part, path); err != nil {
		return fmt.Errorf("giving the finished file its name: %w", err)
	}
	return nil
}

// discard removes the working copy at part and returns the refusal: what, the cause, and whether anything is left.
// It says that nothing was kept only when that is so.
func discard(part, what string, cause error) error {
	err := os.Remove(part)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s and nothing was kept: %w", what, cause)
	}
	return fmt.Errorf("%s: %w. The unfinished copy %s could not be removed (%v). It is not a whole file: delete it by hand", what, cause, part, pathless(err))
}

// pathless drops the file path from err, keeping what went wrong.
func pathless(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// readKey reads the unlocking key from the file at path, which must be an ordinary file that only its owner can
// read, or from in when path is empty. It refuses to read the key from a keyboard, where it would stay on the
// screen, and nothing it returns repeats the key or what was given in place of the file name.
func readKey(path string, in io.Reader) (lockbox.PrivateKey, error) {
	if path == "" {
		if f, ok := in.(*os.File); ok {
			if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
				return lockbox.PrivateKey{}, errors.New("the unlocking key is not read from the keyboard, because whatever is typed or pasted there stays on the screen. Put the key in a file only you can read and add -key KEY-FILE, or pipe it in from your password manager")
			}
		}
		line, err := bufio.NewReader(io.LimitReader(in, MaxKeyText)).ReadString('\n')
		if err != nil && err != io.EOF {
			return lockbox.PrivateKey{}, errors.New("the unlocking key could not be read from standard input")
		}
		key, err := lockbox.ParsePrivateKey(line)
		if err != nil {
			return lockbox.PrivateKey{}, fmt.Errorf("what was piped in: %w", err)
		}
		return key, nil
	}
	if strings.HasPrefix(strings.TrimSpace(path), lockbox.PrivatePrefix) {
		return lockbox.PrivateKey{}, errors.New("the unlocking key itself was given after -key, where the name of the file that holds it belongs. " + typedKey)
	}
	f, err := os.Open(path)
	if err != nil {
		return lockbox.PrivateKey{}, fmt.Errorf("the key file named after -key could not be opened: %w", pathless(err))
	}
	defer f.Close()
	info, err := f.Stat()
	switch {
	case err != nil:
		return lockbox.PrivateKey{}, fmt.Errorf("checking the key file: %w", pathless(err))
	case !info.Mode().IsRegular():
		return lockbox.PrivateKey{}, fmt.Errorf("the key file %s is not an ordinary file", path)
	case info.Mode().Perm()&0o077 != 0:
		return lockbox.PrivateKey{}, fmt.Errorf("the key file %s can be read by other users of this computer; run: chmod 600 %s", path, path)
	}
	text, err := io.ReadAll(io.LimitReader(f, MaxKeyText))
	if err != nil {
		return lockbox.PrivateKey{}, fmt.Errorf("reading the key file %s failed", path)
	}
	key, err := lockbox.ParsePrivateKey(string(text))
	if err != nil {
		return lockbox.PrivateKey{}, fmt.Errorf("the key file %s: %w", path, err)
	}
	return key, nil
}
