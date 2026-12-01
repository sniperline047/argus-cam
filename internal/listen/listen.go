// Package listen decides where the local admin page listens: a loopback address, a private unix socket, or nowhere.
package listen

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Kind is one of the three ways the local page can be offered.
type Kind string

const (
	TCP  Kind = "tcp"
	Unix Kind = "unix"
	Off  Kind = "off"
)

// Local is the parsed APP_LISTEN setting. Hosts are the names the local page accepts in Host and Origin.
type Local struct {
	Kind    Kind
	Address string
	Hosts   []string
}

// Parse reads APP_LISTEN. A loopback address answers to itself and to localhost on the same port.
// "unix:/absolute/path" answers to localHosts, which are only names: nothing listens on them.
// "off" is refused when remote is false, because nothing could reach the app.
func Parse(listen string, localHosts []string, remote bool) (Local, error) {
	switch {
	case listen == "off":
		if !remote {
			return Local{}, errors.New("APP_LISTEN is off and TAILSCALE_HOSTNAME is empty, so nothing could reach the app; set one of them")
		}
		return Local{Kind: Off}, nil
	case strings.HasPrefix(listen, "unix:"):
		path := strings.TrimPrefix(listen, "unix:")
		if !filepath.IsAbs(path) {
			return Local{}, fmt.Errorf("APP_LISTEN is %s, but the socket path must start with /", listen)
		}
		if len(localHosts) == 0 {
			return Local{}, errors.New("APP_LOCAL_HOSTS is empty, so the local page would accept no name")
		}
		return Local{Kind: Unix, Address: filepath.Clean(path), Hosts: localHosts}, nil
	}
	hosts, err := LoopbackHosts(listen)
	if err != nil {
		return Local{}, err
	}
	return Local{Kind: TCP, Address: listen, Hosts: hosts}, nil
}

// LoopbackHosts checks that listen is a loopback address and port and returns the Host names the local
// page answers to: the address itself and localhost on the same port.
func LoopbackHosts(listen string) ([]string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, fmt.Errorf("APP_LISTEN: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("APP_LISTEN is %s, but the local page is the admin console and only listens on this machine (127.0.0.1)", listen)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return nil, fmt.Errorf("APP_LISTEN is %s, but the port must be a number from 1 to 65535", listen)
	}
	return []string{net.JoinHostPort(host, port), net.JoinHostPort("localhost", port)}, nil
}

// Open starts listening for l. It returns nil and no error for Off. A unix socket is created with mode 600
// and is removed again when the listener is closed.
func Open(l Local) (net.Listener, error) {
	switch l.Kind {
	case Off:
		return nil, nil
	case Unix:
		return UnixSocket(l.Address)
	default:
		ln, err := net.Listen("tcp", l.Address)
		if err != nil {
			return nil, fmt.Errorf("opening the local page on %s: %w", l.Address, err)
		}
		return ln, nil
	}
}

// UnixSocket listens on a socket at path, mode 600. It sets the process-wide umask to 177 for the bind and puts
// it back; that is safe only while no other goroutine is creating files, so call it at start-up, before any other
// goroutine runs. The folder holding it must belong to the user running the
// app and be closed to everyone else, so nobody can swap the path or connect before it is private. A socket left
// behind by an earlier run is removed only if nothing answers on it; any other file there is left alone.
func UnixSocket(path string) (net.Listener, error) {
	folder := filepath.Dir(path)
	dir, err := os.Stat(folder)
	if err != nil {
		return nil, fmt.Errorf("checking the folder for the local socket: %w", err)
	}
	owner := -1
	if st, ok := dir.Sys().(*syscall.Stat_t); ok {
		owner = int(st.Uid)
	}
	if !dir.IsDir() || owner != os.Getuid() || dir.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the folder %s for the local socket must belong to you and be closed to other users; run: chmod 700 %s", folder, folder)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s already exists and is not a socket; move it away or pick another APP_LISTEN path", path)
		}
		if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
			conn.Close()
			return nil, fmt.Errorf("another copy of the app is already answering on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("removing the old socket left by an earlier run: %w", err)
		}
	}
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, fmt.Errorf("opening the local socket: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		ln.Close()
		return nil, fmt.Errorf("the local socket %s did not come out private; refusing to use it", path)
	}
	return ln, nil
}
