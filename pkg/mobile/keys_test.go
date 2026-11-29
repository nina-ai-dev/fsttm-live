package mobile

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
