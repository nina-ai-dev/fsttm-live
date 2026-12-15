package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Her panel's own token (the user, 2026-12-09: "per-user token"): without it, nothing, a read neither; with it as a
// bearer, through; a page opened once with ?token= gets the cookie and is sent on without it, and then the cookie is
// enough. CONTROL: no token set, everything through (a kiosk, the app).
func TestTokenOnly(t *testing.T) {
	const tok = "0123456789abcdef0123"
	ok := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(204) })
	h := tokenOnly(tok, "nina_panel", ok)
	do := func(method, target string, set func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.RemoteAddr = "127.0.0.1:5000"
		if set != nil {
			set(r)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if c := do("GET", "/api/state", nil).Code; c != 401 {
		t.Errorf("a read without the token: %d", c)
	}
	if c := do("POST", "/api/do", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }).Code; c != 204 {
		t.Errorf("its bearer: %d", c)
	}
	if c := do("GET", "/api/state", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok+"x") }).Code; c != 401 {
		t.Errorf("another bearer: %d", c)
	}
	rec := do("GET", "/nina/shell.html?remote&token="+tok+"&lite&scale=0.7", nil)
	if rec.Code != 303 || rec.Header().Get("Location") != "/nina/shell.html?remote&lite&scale=0.7" {
		t.Fatalf("a page with the token: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	ck := rec.Result().Cookies()
	if len(ck) != 1 || ck[0].Name != "nina_panel" || ck[0].Value != tok || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("its cookie: %+v", ck)
	}
	if c := do("GET", "/api/events", func(r *http.Request) { r.AddCookie(ck[0]) }).Code; c != 204 {
		t.Errorf("with its cookie: %d", c)
	}
	if c := do("GET", "/?token=nottheone0123456789", nil).Code; c != 401 {
		t.Errorf("a page with another token: %d", c)
	}
	if c := do("POST", "/api/do?token="+tok, nil).Code; c != 401 {
		t.Errorf("a change with the token in its address (only a page's visit takes it): %d", c)
	}
	if c := do("GET", "/api/state", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "nina_panel", Value: "nope"}) }).Code; c != 401 {
		t.Errorf("another cookie: %d", c)
	}
	// CONTROL: no token: everything through
	r := httptest.NewRequest("POST", "/api/do", nil)
	rec = httptest.NewRecorder()
	tokenOnly("", "nina_panel", ok).ServeHTTP(rec, r)
	if rec.Code != 204 {
		t.Errorf("CONTROL: no token set: %d", rec.Code)
	}
}

func TestReadToken(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "panel.token")
	os.WriteFile(f, []byte("  0123456789abcdef0123  \nignored\n"), 0o600)
	if tok, err := readToken(f); err != nil || tok != "0123456789abcdef0123" {
		t.Errorf("its first line: %q %v", tok, err)
	}
	os.WriteFile(f, []byte("short\n"), 0o600)
	if _, err := readToken(f); err == nil || !strings.Contains(err.Error(), "no token") {
		t.Errorf("CONTROL: a short one is no token: %v", err)
	}
	if _, err := readToken(filepath.Join(d, "none")); err == nil {
		t.Error("CONTROL: no file is an error, never no token")
	}
}
