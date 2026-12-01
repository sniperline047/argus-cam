// Package web holds the browser files served by the app.
package web

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

//go:embed index.html manifest.json icons src styles
var embedded embed.FS

// FS is the page built into the program: index.html, manifest.json, icons/, src/ (the scripts) and styles/.
var FS fs.FS = embedded

// Files returns the page files to serve. With an empty devDir it is the built-in copy. For development only, devDir
// names a folder on disk to serve instead, so page changes show up on reload without rebuilding; it is used only when
// allowDev is true (the caller passes false whenever remote access is on) and the folder exists. Even then only
// index.html, manifest.json, icons/**, src/** and styles/** are served, only regular files, and never through a
// symbolic link. When the folder is refused, one line goes to standard error and the built-in copy is used.
func Files(devDir string, allowDev bool) fs.FS {
	if devDir == "" {
		return embedded
	}
	if !allowDev {
		fmt.Fprintln(os.Stderr, "argus: ARGUS_WEB_DIR is ignored while remote access is on; serving the built-in page")
		return embedded
	}
	root, err := filepath.Abs(devDir)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err == nil {
		var info os.FileInfo
		info, err = os.Stat(root)
		if err == nil && !info.IsDir() {
			err = errors.New("not a folder")
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "argus: ARGUS_WEB_DIR cannot be used (%v); serving the built-in page\n", err)
		return embedded
	}
	return devFS{root: root}
}

type devFS struct {
	root string
}

func allowedName(name string) bool {
	switch {
	case name == "." || name == "index.html" || name == "manifest.json" || name == "icons" || name == "src" || name == "styles":
		return true
	case strings.HasPrefix(name, "icons/") || strings.HasPrefix(name, "src/") || strings.HasPrefix(name, "styles/"):
		return true
	}
	return false
}

// Open opens the file first and then checks the opened handle, so nothing can be swapped in between a check and the
// open (without blocking, so a named pipe cannot hang the server): it must be a regular file or a folder, and its real path (after the system resolved every link) must be exactly
// the path asked for inside the folder, which rules out any symbolic link anywhere on the way.
func (d devFS) Open(name string) (fs.File, error) {
	refuse := &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	if !fs.ValidPath(name) || !allowedName(name) {
		return nil, refuse
	}
	want := filepath.Join(d.root, filepath.FromSlash(name))
	f, err := os.OpenFile(want, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, refuse
	}
	info, err := f.Stat()
	if err != nil || !(info.Mode().IsRegular() || info.IsDir()) {
		f.Close()
		return nil, refuse
	}
	real, err := openedPath(f)
	if err != nil || real != want {
		f.Close()
		return nil, refuse
	}
	if info.IsDir() {
		return devDir{File: f, name: name}, nil
	}
	return f, nil
}

type devDir struct {
	*os.File
	name string
}

// ReadDir lists only what Open would serve.
func (d devDir) ReadDir(n int) ([]fs.DirEntry, error) {
	all, err := d.File.ReadDir(n)
	out := all[:0]
	for _, e := range all {
		child := e.Name()
		if d.name != "." {
			child = d.name + "/" + child
		}
		if !allowedName(child) || !(e.Type().IsRegular() || e.IsDir()) {
			continue
		}
		out = append(out, e)
	}
	return out, err
}
