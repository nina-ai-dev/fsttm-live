package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The kept sound of her wake word (prefs.mic_dump) goes only to the device itself: its loopback, not through a proxy,
// never to another machine; only kept files by their own names.
func TestHerMicrophonesSoundOnlyToTheDeviceItself(t *testing.T) {
	dir := t.TempDir()
	name := "mic-20261218-183000.123-004.wav"
	os.WriteFile(filepath.Join(dir, name), []byte("RIFF....WAVE"), 0o600)
	os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("no"), 0o600)
	w := &Web{micDir: dir}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/debug/mic", w.micDump)
	mux.HandleFunc("GET /api/debug/mic/{name}", w.micDump)
	get := func(path, from, fwd string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = from
		if fwd != "" {
			r.Header.Set("X-Forwarded-For", fwd)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	rec := get("/api/debug/mic", "127.0.0.1:5000", "")
	var list struct{ Files []string }
	json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != 200 || len(list.Files) != 1 || list.Files[0] != name {
		t.Fatalf("this device's list: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/api/debug/mic/"+name, "[::1]:5000", ""); rec.Code != 200 || rec.Body.String() != "RIFF....WAVE" {
		t.Errorf("this device's file: %d", rec.Code)
	}
	if rec := get("/api/debug/mic/secret.txt", "127.0.0.1:5000", ""); rec.Code != 404 {
		t.Errorf("another file by name: %d, want 404", rec.Code)
	}
	if rec := get("/api/debug/mic", "192.168.1.20:5000", ""); rec.Code != 403 {
		t.Errorf("another machine: %d, want 403", rec.Code)
	}
	if rec := get("/api/debug/mic/"+name, "127.0.0.1:5000", "100.64.0.7"); rec.Code != 403 {
		t.Errorf("through a proxy: %d, want 403", rec.Code)
	}
}
