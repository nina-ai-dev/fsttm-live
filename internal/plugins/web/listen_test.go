package web

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sockDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ns") // short: a socket's path has at most 107 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// A Unix socket for an app's own core: its folder made, the socket 0600, named back as unix:///path; a socket left by
// a gone core taken over, one a core still answers on refused; a relative path refused; removed when closed.
func TestAUnixSocketOfItsOwn(t *testing.T) {
	p := filepath.Join(sockDir(t), "run", "a.sock")
	ln, err := Listen("unix:" + p)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("its mode: %v", fi)
	}
	if fi, _ := os.Stat(filepath.Dir(p)); fi.Mode().Perm() != 0o700 {
		t.Errorf("its folder: %v", fi.Mode())
	}
	if Bound(ln) != "unix://"+p {
		t.Errorf("named %q", Bound(ln))
	}
	go func(ln net.Listener) {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}(ln)
	if _, err := Listen("unix://" + p); err == nil || !strings.Contains(err.Error(), "answers") {
		t.Fatalf("a socket in use was taken: %v", err)
	}
	ln.Close()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("left behind when closed: %v", err)
	}
	// a socket a gone core left (not removed): taken over
	l2, _ := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	l2.SetUnlinkOnClose(false)
	l2.Close()
	ln, err = Listen("unix:///" + strings.TrimPrefix(p, "/"))
	if err != nil {
		t.Fatalf("a gone core's socket: %v", err)
	}
	ln.Close()
	if _, err := Listen("unix:rel.sock"); err == nil {
		t.Error("a relative path was taken")
	}
	f := filepath.Join(filepath.Dir(p), "file")
	os.WriteFile(f, nil, 0o600)
	if _, err := Listen("unix:" + f); err == nil {
		t.Error("a file that is no socket was replaced")
	}
}

// A TCP address with port 0: a port the system picks, named back with it.
func TestARandomPort(t *testing.T) {
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if b := Bound(ln); !strings.HasPrefix(b, "127.0.0.1:") || strings.HasSuffix(b, ":0") {
		t.Fatalf("named %q", b)
	}
}
