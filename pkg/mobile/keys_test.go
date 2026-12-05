package mobile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/pkg/dialogue"
)

// Her keys are written only from a JSON request: a form's text/plain post (no preflight) from a page elsewhere on
// the device is refused and writes nothing.
func TestKeysOnlyFromJSON(t *testing.T) {
	d := t.TempDir()
	mu.Lock()
	dir, keys = d, []Key{{Name: "gemini", Path: "keys/gemini"}}
	mu.Unlock()
	post := func(ct string) int {
		r := httptest.NewRequest("POST", "/api/keys", strings.NewReader(`{"gemini":"k1"}`))
		r.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		saveKeys(w, r)
		return w.Code
	}
	if c := post("text/plain"); c != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain: %d", c)
	}
	if _, err := os.Stat(filepath.Join(d, "keys/gemini")); err == nil {
		t.Fatal("a text/plain post wrote the key")
	}
	if c := post("application/json; charset=utf-8"); c != 200 {
		t.Fatalf("json: %d", c)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "keys/gemini")); string(b) != "k1\n" {
		t.Fatalf("key: %q", b)
	}
}

// PROTOTYPE (s-5621d2ba). The persona in its setup mode (no keys yet): the app opens its setup's guide, after the start
// page while a key typed there (her place) is missing; the start page offers the guide onward. Its next start (a
// restart with its keys) is whole: her panel. CONTROL: without a setup page set, her panel as before.
func TestHerSetupModesPage(t *testing.T) {
	d := t.TempDir()
	mu.Lock()
	dir, keys, panelURL, setupURL, setupMode = d, []Key{{Name: "place", Path: "place", Optional: true}}, "http://127.0.0.1:8770/nina/shell.html", "", false
	mu.Unlock()
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("whole: %q", p)
	}
	SetupMode(true)
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("CONTROL: no setup page: %q", p)
	}
	SetSetupPanel("http://127.0.0.1:8770/nina/setup.html")
	if p := Panel(); p != startPage {
		t.Fatalf("her place missing: %q", p)
	}
	mu.Lock()
	startPassed = true // "Next: her setup" with her place left empty: it is optional
	mu.Unlock()
	if p := Panel(); p != "http://127.0.0.1:8770/nina/setup.html" {
		t.Fatalf("her place skipped: %q", p)
	}
	mu.Lock()
	startPassed = false
	mu.Unlock()
	os.WriteFile(filepath.Join(d, "place"), []byte("48.85, 2.35\n"), 0o600)
	if p := Panel(); p != "http://127.0.0.1:8770/nina/setup.html" {
		t.Fatalf("her setup: %q", p)
	}
	mu.Lock()
	persona = func(context.Context, string) (*dialogue.Dialogue, error) { return nil, errors.New("a test's") }
	startPersona() // a restart: whole until it says otherwise
	mu.Unlock()
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("restarted: %q", p)
	}
	mu.Lock()
	cancel()
	mu.Unlock()
}
