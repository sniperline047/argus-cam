package logfile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"argus/internal/logfile"
)

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRotatesAtTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	w, err := logfile.Open(path, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for _, line := range []string{"first line\n", "second\n", "third line\n", "fourth line\n"} {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, path); got != "fourth line\n" {
		t.Errorf("current file = %q, want only the newest line", got)
	}
	if got := read(t, path+".1"); got != "third line\n" {
		t.Errorf("previous file = %q, want the line before, replacing the earlier previous file", got)
	}
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Errorf("a second old file was kept: %v", err)
	}
	for _, p := range []string{path, path + ".1"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", filepath.Base(p), perm)
		}
		if info.Size() > 20 {
			t.Errorf("%s is %d bytes, past the 20-byte limit", filepath.Base(p), info.Size())
		}
	}
}

func TestKeepsExistingLogAndTightensMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	if err := os.WriteFile(path, []byte("from before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := logfile.Open(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("after\n")); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if got := read(t, path); got != "from before\nafter\n" {
		t.Errorf("file = %q, want the old line kept", got)
	}
	info, _ := os.Stat(path)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
	if _, err := w.Write([]byte("late\n")); err == nil {
		t.Error("writing after Close succeeded")
	}
}

func TestOversizedLineStillWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	w, err := logfile.Open(path, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("a line longer than the limit\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != "a line longer than the limit\n" {
		t.Errorf("file = %q", got)
	}
	if _, err := logfile.Open(path, 0); err == nil {
		t.Error("a zero size limit was accepted")
	}
}

func TestConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.log")
	w, err := logfile.Open(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				_, _ = fmt.Fprintf(w, "writer %d line %03d\n", g, i)
			}
		}()
	}
	wg.Wait()
	_ = w.Close()

	text := read(t, path+".1") + read(t, path)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		var g, i int
		if n, err := fmt.Sscanf(line, "writer %d line %d", &g, &i); n != 2 || err != nil {
			t.Fatalf("a line was mixed up between writers: %q", line)
		}
	}
	for _, p := range []string{path, path + ".1"} {
		if info, err := os.Stat(p); err != nil || info.Size() > 4096 {
			t.Errorf("%s: size past the limit or missing: %v", filepath.Base(p), err)
		}
	}
}

func write(t *testing.T, w *logfile.Writer, s string) {
	t.Helper()
	if n, err := w.Write([]byte(s)); err != nil || n != len(s) {
		t.Fatalf("writing %q: wrote %d, %v", s, n, err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestFillingExactlyToTheLimitDoesNotRotate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	w, err := logfile.Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write(t, w, "12345\n")
	write(t, w, "abc\n")
	if exists(path + ".1") {
		t.Fatal("a file filled exactly to its limit was moved aside")
	}
	if got := read(t, path); got != "12345\nabc\n" {
		t.Errorf("file = %q, want both lines", got)
	}
	write(t, w, "x\n")
	if got := read(t, path+".1"); got != "12345\nabc\n" {
		t.Errorf("previous file = %q, want the full file", got)
	}
	if got := read(t, path); got != "x\n" {
		t.Errorf("current file = %q, want the one byte past the limit to start a new file", got)
	}
}

func TestOversizedLineAfterOtherLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	w, err := logfile.Open(path, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	big := strings.Repeat("y", 30) + "\n"
	write(t, w, "small\n")
	write(t, w, big)
	if got := read(t, path+".1"); got != "small\n" {
		t.Errorf("previous file = %q, want the small line", got)
	}
	if got := read(t, path); got != big {
		t.Errorf("current file = %q, want the whole oversized line, not cut", got)
	}
	write(t, w, "next\n")
	if got := read(t, path+".1"); got != big {
		t.Errorf("previous file = %q, want the oversized line moved aside", got)
	}
	if got := read(t, path); got != "next\n" {
		t.Errorf("current file = %q, want only the next line", got)
	}
}

func TestSecondRotationReplacesThePreviousFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.log")
	if err := os.WriteFile(path+".1", []byte("ancient\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := logfile.Open(path, 6)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, line := range []string{"one\n", "two\n", "three\n"} {
		write(t, w, line)
	}
	if got := read(t, path+".1"); got != "two\n" {
		t.Errorf("previous file = %q, want two, replacing one and the ancient file", got)
	}
	if got := read(t, path); got != "three\n" {
		t.Errorf("current file = %q", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("folder holds %d files, want only the log and one previous file", len(entries))
	}
	info, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("previous file mode = %o after replacing a 644 one, want 600", perm)
	}
}

func TestRotatedOpenFileIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	if err := os.WriteFile(path, []byte("from before, readable by all\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := logfile.Open(path, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write(t, w, "pushes it over\n")
	for _, p := range []string{path, path + ".1"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", filepath.Base(p), perm)
		}
	}
}

func TestConcurrentWritersLoseNoLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	const writers, each = 8, 250
	line := func(g, i int) string { return fmt.Sprintf("writer %d line %04d\n", g, i) }
	total := writers * each * len(line(0, 0))
	w, err := logfile.Open(path, int64(total*2/3))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				if _, err := w.Write([]byte(line(g, i))); err != nil {
					t.Errorf("writer %d: %v", g, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !exists(path + ".1") {
		t.Fatal("the log never rotated, so the test proved nothing")
	}
	seen := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSuffix(read(t, path+".1")+read(t, path), "\n"), "\n") {
		var g, i int
		if n, err := fmt.Sscanf(l, "writer %d line %d", &g, &i); n != 2 || err != nil || l+"\n" != line(g, i) {
			t.Fatalf("a torn or mixed line: %q", l)
		}
		if seen[l] {
			t.Errorf("line written twice: %q", l)
		}
		seen[l] = true
	}
	if len(seen) != writers*each {
		t.Errorf("found %d lines across both files, want %d", len(seen), writers*each)
	}
}

func TestFolderRemovedWhileRunning(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "argus.log")
	w, err := logfile.Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write(t, w, "123456\n")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	write(t, w, "after the folder went\n")
	write(t, w, "and again\n")
	if got := read(t, path); got != "after the folder went\nand again\n" {
		t.Errorf("file = %q, want the lines written after the folder was made again", got)
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != want {
			t.Errorf("%s mode = %o, want %o", filepath.Base(p), perm, want)
		}
	}
}

func TestUnwritableFolderKeepsLogging(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "argus.log")
	w, err := logfile.Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write(t, w, "123456\n")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	write(t, w, "still here\n")
	write(t, w, "and here\n")
	if got := read(t, path); got != "and here\n" {
		t.Errorf("file = %q, want it emptied and restarted instead of growing past its limit", got)
	}
	if exists(path + ".1") {
		t.Error("a previous file appeared in a folder that cannot be written")
	}

	if _, err := logfile.Open(filepath.Join(dir, "other.log"), 10); err == nil {
		t.Error("opening a new log file in a folder that cannot be written succeeded")
	}
}

func TestCloseTwiceAndNegativeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	if _, err := logfile.Open(path, -1); err == nil {
		t.Error("a negative size limit was accepted")
	}
	w, err := logfile.Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("closing twice: %v", err)
	}
	if n, err := w.Write([]byte("late\n")); err == nil || n != 0 {
		t.Errorf("write after Close: wrote %d, %v; want nothing and an error", n, err)
	}
	if got := read(t, path); got != "" {
		t.Errorf("file = %q after a write past Close", got)
	}
}

func TestFallsBackToStandardErrorAndComesBack(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	dir := filepath.Join(parent, "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "argus.log")
	w, err := logfile.Open(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var spill strings.Builder
	w.Fallback = &spill

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	write(t, w, "line one\n")
	write(t, w, "line two\n")
	got := spill.String()
	if !strings.Contains(got, "line one\n") || !strings.Contains(got, "line two\n") {
		t.Errorf("standard error got %q, want both lines", got)
	}
	if strings.Count(got, "cannot be written") != 1 {
		t.Errorf("the switch to standard error was announced %d times, want once: %q", strings.Count(got, "cannot be written"), got)
	}

	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, w, "line three\n")
	if read(t, path) != "line three\n" {
		t.Errorf("after the folder could be made again the file holds %q", read(t, path))
	}
	if strings.Contains(spill.String(), "line three") {
		t.Error("a line went to standard error although the file works again")
	}
}

func TestFileReplacedFromOutsideIsReopened(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argus.log")
	w, err := logfile.Open(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write(t, w, "before\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write(t, w, "after\n")
	if got := read(t, path); got != "after\n" {
		t.Errorf("file = %q, want the line written after it was deleted", got)
	}
}
