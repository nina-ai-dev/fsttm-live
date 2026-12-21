package web

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Listen: where her panel is served (HTTP, gRPC): "host:port" over TCP (port 0: one the system picks, a random free
// port), or a Unix socket "unix:/path" or "unix:///path" (an app that starts her core and alone reaches it: no port
// seen from outside; its folder made 0700, the socket 0600, removed when closed). A socket left by a core gone is
// taken over; one a running core still answers on is refused.
func Listen(addr string) (net.Listener, error) {
	path, ok := unixPath(addr)
	if !ok {
		return net.Listen("tcp", addr)
	}
	if path == "" || !filepath.IsAbs(path) {
		return nil, fmt.Errorf("a Unix socket's path must be absolute: %q", addr)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s: there, and not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, 300*time.Millisecond); err == nil {
			c.Close()
			return nil, fmt.Errorf("%s: another core answers on it", path)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// unixPath: a Unix socket's path of addr ("unix:/p", "unix:///p"), ok false for a TCP address.
func unixPath(addr string) (string, bool) {
	rest, ok := strings.CutPrefix(addr, "unix:")
	if !ok {
		return "", false
	}
	if p, ok := strings.CutPrefix(rest, "//"); ok {
		return p, true
	}
	return rest, true
}

// Bound: where a listener is reached, as a client names it: "host:port" (the port the system picked, for ":0"), or
// "unix:///path" (as gRPC clients and QtGrpc name a socket).
func Bound(ln net.Listener) string {
	if ln == nil {
		return ""
	}
	if a, ok := ln.Addr().(*net.UnixAddr); ok {
		return "unix://" + a.Name
	}
	return ln.Addr().String()
}
