package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// inside: the panel asked inside the host's process, as a host does it by the routes it was given.
func inside(h *fakeHost, method, path string, body []byte) (int, []byte) {
	h.mu.Lock()
	p := h.panel
	h.mu.Unlock()
	rd := io.Reader(http.NoBody)
	if body != nil {
		rd = bytes.NewReader(body)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(method, path, rd))
	return rec.Code, rec.Body.Bytes()
}

// A host is given the panel's routes as the panel starts, and a call by them inside the process is answered as the
// same call over HTTP is: the same state, the same change, the same refusal in the same words. The checks of a wire
// are not in them: a panel that takes changes from nowhere (writers) still takes the host's own.
func TestTheHostAsksThePanelInsideItsProcess(t *testing.T) {
	h := newFakeHost()
	runWeb(t, &Web{Addr: "127.0.0.1:0", Writers: []string{"192.0.2.1"}}, h)
	base := "http://" + h.logged(t, "web", "addr")["addr"].(string)
	h.emit(map[string]any{"ev": "ready", "mind": "m"})
	waitStreams(t, h, 0)

	var over, in map[string]any
	getJSON(t, base+"/api/state", &over)
	code, b := inside(h, "GET", "/api/state", nil)
	if code != 200 || json.Unmarshal(b, &in) != nil || !reflect.DeepEqual(over, in) || in["prefs"] == nil {
		t.Fatalf("the state inside the process: %d %s\nover HTTP: %v", code, b, over)
	}
	// a change: taken from the host, refused over the wire from a device that is no writer
	if code, b := inside(h, "POST", "/api/do", []byte(`{"action":"wake","arg":"now"}`)); code != 200 {
		t.Fatalf("the host's own action: %d %s", code, b)
	}
	h.mu.Lock()
	done := append([][2]string(nil), h.done...)
	h.mu.Unlock()
	if len(done) != 1 || done[0] != [2]string{"wake", "now"} {
		t.Errorf("the host was asked to do %v, want wake now once", done)
	}
	res, err := http.Post(base+"/api/do", "application/json", bytes.NewReader([]byte(`{"action":"wake","arg":"now"}`)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("the same change over the wire from no writer: %d, want 403", res.StatusCode)
	}
	// a refusal: the panel's own words and status, as over HTTP
	code, b = inside(h, "POST", "/api/prefs", []byte(`{"no_such_preference":1}`))
	var said map[string]any
	if code != 400 || json.Unmarshal(b, &said) != nil || said["error"] != `no preference "no_such_preference"` {
		t.Errorf("a preference there is none of: %d %s", code, b)
	}
	if code, _ := inside(h, "GET", "/api/nothing", nil); code != 404 {
		t.Errorf("a path there is none of: %d, want 404", code)
	}
}
