// Package logfile writes the app log to a file that never grows past a size limit and never goes silent.
package logfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Writer appends to a log file. When a write would take the file past its limit, the file is renamed to
// <name>.1, replacing any earlier one, and a fresh file is started; if the rename fails the file is emptied
// instead. If the file or its folder disappears it is made again. While the file cannot be written at all,
// lines go to Fallback. It is safe for concurrent use.
type Writer struct {
	path string
	max  int64

	// Fallback receives lines that cannot be written to the file. It is standard error unless changed.
	Fallback io.Writer

	mu      sync.Mutex
	f       *os.File
	size    int64
	closed  bool
	failing bool
}

// Open opens or creates the log file at path with mode 600, keeping what is already in it.
// maxBytes must be at least 1.
func Open(path string, maxBytes int64) (*Writer, error) {
	if maxBytes < 1 {
		return nil, fmt.Errorf("log file size limit must be at least 1 byte, not %d", maxBytes)
	}
	w := &Writer{path: path, max: maxBytes, Fallback: os.Stderr}
	if err := w.open(false); err != nil {
		return nil, err
	}
	return w, nil
}

// Write appends p. It fails only after Close.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, fmt.Errorf("log file %s is closed", w.path)
	}
	if w.f != nil && w.moved() {
		w.drop()
	}
	if w.f == nil {
		if err := w.open(true); err != nil {
			return w.fallback(p, err)
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.max {
		if err := w.rotate(); err != nil {
			return w.fallback(p, err)
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	if err != nil {
		w.drop()
		return w.fallback(p[n:], fmt.Errorf("writing the log file: %w", err))
	}
	w.failing = false
	return n, nil
}

// Close closes the file. Later writes fail.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.f == nil {
		return nil
	}
	f := w.f
	w.f = nil
	return f.Close()
}

func (w *Writer) fallback(p []byte, cause error) (int, error) {
	if w.Fallback == nil {
		return 0, cause
	}
	if !w.failing {
		w.failing = true
		fmt.Fprintf(w.Fallback, "argus: the log file cannot be written, so the log continues here: %v\n", cause)
	}
	if _, err := w.Fallback.Write(p); err != nil {
		return 0, errors.Join(cause, err)
	}
	return len(p), nil
}

// moved reports whether the open file is no longer the one at path, for example because its folder was removed.
func (w *Writer) moved() bool {
	open, err1 := w.f.Stat()
	now, err2 := os.Stat(w.path)
	return err1 != nil || err2 != nil || !os.SameFile(open, now)
}

func (w *Writer) drop() {
	f := w.f
	w.f = nil
	_ = f.Close()
}

func (w *Writer) open(makeFolder bool) error {
	if makeFolder {
		if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
			return fmt.Errorf("making the log folder again: %w", err)
		}
	}
	return w.openWith(os.O_APPEND)
}

func (w *Writer) openWith(flag int) error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err != nil {
		return fmt.Errorf("opening the log file: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return fmt.Errorf("making the log file private: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("reading the log file size: %w", err)
	}
	w.f, w.size = f, info.Size()
	return nil
}

func (w *Writer) rotate() error {
	w.drop()
	if err := os.Rename(w.path, w.path+".1"); err != nil {
		if err := w.openWith(os.O_APPEND | os.O_TRUNC); err != nil {
			return fmt.Errorf("emptying the full log file after it could not be moved aside: %w", err)
		}
		return nil
	}
	return w.openWith(os.O_APPEND)
}
