package web

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
)

// From outside (through Tailscale serve), "/" is her own screen; a local visit is this panel.
func TestRemoteRoot(t *testing.T) {
	w := &Web{Remote: "/nina/shell.html"}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "100.64.0.1")
	if !proxied(r) || w.Remote == "" {
		t.Fatal("a proxied request not seen")
	}
	if proxied(httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("a local request taken for a proxied one")
	}
}

// With Home, "/" leads every visit to her screen (a proxied one still to Remote); the panel is at /panel. Without, "/"
// is the panel as before.
func TestHomeRoot(t *testing.T) {
	sub, _ := fs.Sub(static, "static")
	get := func(w *Web, path string, proxy bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if proxy {
			r.Header.Set("X-Forwarded-For", "100.64.0.1")
		}
		rec := httptest.NewRecorder()
		w.root(sub)(rec, r)
		return rec
	}
	w := &Web{Home: "/nina/shell.html", Remote: "/nina/remote.html"}
	if rec := get(w, "/", false); rec.Code != 302 || rec.Header().Get("Location") != "/nina/shell.html" {
		t.Errorf("local /: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := get(w, "/", true); rec.Header().Get("Location") != "/nina/remote.html" {
		t.Errorf("proxied /: %q", rec.Header().Get("Location"))
	}
	for _, p := range []string{"/panel", "/panel/"} {
		if rec := get(w, p, false); rec.Code != 200 || !strings.Contains(rec.Body.String(), "app.js") {
			t.Errorf("%s: %d, not the panel", p, rec.Code)
		}
	}
	if rec := get(w, "/app.js", false); rec.Code != 200 {
		t.Errorf("the panel's files: %d", rec.Code)
	}
	if rec := get(&Web{}, "/", false); rec.Code != 200 || !strings.Contains(rec.Body.String(), "app.js") {
		t.Errorf("CONTROL, no Home: / is %d, not the panel", rec.Code)
	}
}
