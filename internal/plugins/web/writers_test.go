package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// her panel's writers (the roadmap's must-have for a shared network): reads from anyone; changes only from this
// device, the tailnet (directly or through Tailscale's proxy here) and the networks named; none named: anyone
func TestWritersOnly(t *testing.T) {
	ok := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(204) })
	w := &Web{Writers: []string{"local", "tailnet", "10.0.0.0/8"}}
	h := w.writersOnly(ok)
	try := func(method, path, from, fwd string) int {
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = from + ":5000"
		if fwd != "" {
			r.Header.Set("X-Forwarded-For", fwd)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	for _, c := range []struct {
		method, path, from, fwd string
		want                    int
	}{
		{"GET", "/api/state", "192.168.1.20", "", 204},           // a read: anyone
		{"POST", "/api/do", "192.168.1.20", "", 403},             // the shared Wi-Fi
		{"POST", "/api/do", "192.168.1.20", "100.64.0.9", 403},   // a claim from elsewhere is not believed
		{"GET", "/api/audio", "192.168.1.20", "", 403},           // her microphone is a change
		{"POST", "/api/prefs", "127.0.0.1", "", 204},             // this device
		{"POST", "/api/do", "127.0.0.1", "100.101.102.103", 204}, // Tailscale serve here, from the tailnet
		{"POST", "/api/do", "127.0.0.1", "192.168.1.20", 403},    // a local proxy for someone outside
		{"POST", "/api/do", "100.64.0.9", "", 204},               // the tailnet, directly
		{"POST", "/api/do", "10.1.2.3", "", 204},                 // a network named
	} {
		if got := try(c.method, c.path, c.from, c.fwd); got != c.want {
			t.Errorf("%s %s from %s (fwd %q): %d, want %d", c.method, c.path, c.from, c.fwd, got, c.want)
		}
	}
	open := (&Web{}).writersOnly(ok) // none named: the owner's choice, anyone
	r := httptest.NewRequest("POST", "/api/do", nil)
	r.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	open.ServeHTTP(rec, r)
	if rec.Code != 204 {
		t.Fatalf("open panel: %d", rec.Code)
	}
}
