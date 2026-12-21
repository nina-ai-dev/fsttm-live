package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// stream: the "screen" events of her panel's event stream (GET /api/events), as they come.
func stream(t *testing.T, base string) <-chan map[string]any {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/events", nil)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan map[string]any, 16)
	go func() {
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var e map[string]any
				if json.Unmarshal([]byte(d), &e) == nil && e["ev"] == "screen" {
					out <- e
				}
			}
		}
	}()
	return out
}

func next(t *testing.T, c <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case e := <-c:
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("no screen event")
		return nil
	}
}

// post: a screen's write; its status and its answer.
func post(t *testing.T, base string, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := http.Post(base+"/api/screen", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v map[string]any
	json.NewDecoder(res.Body).Decode(&v)
	return res.StatusCode, v
}

func panelOn(t *testing.T) (*fakeHost, string) {
	t.Helper()
	h := newFakeHost()
	runWeb(t, &Web{Addr: "127.0.0.1:0"}, h)
	base := "http://" + h.logged(t, "web", "addr")["addr"].(string)
	return h, base
}

// waitStreams: each stream subscribed (her facts' own subscription, and one per stream).
func waitStreams(t *testing.T, h *fakeHost, n int) {
	t.Helper()
	for i := 0; h.subscribers() < n+1; i++ {
		if i > 300 {
			t.Fatalf("%d subscribers", h.subscribers())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// One screen's write is told to every screen at once (a browser, a head unit), whole and with its revision, and kept
// for the next one starting.
func TestAScreensWriteIsToldToEveryScreen(t *testing.T) {
	h, base := panelOn(t)
	a, b := stream(t, base), stream(t, base)
	waitStreams(t, h, 2)
	code, ans := post(t, base, map[string]any{"guests": map[string]any{"weather": map[string]any{"tool": "w"}}, "openGuest": "weather", "from": "a"})
	if code != 200 || ans["rev"] != 1.0 {
		t.Fatalf("%d %v", code, ans)
	}
	for _, c := range []<-chan map[string]any{a, b} {
		e := next(t, c)
		if e["rev"] != 1.0 || e["openGuest"] != "weather" || e["from"] != "a" || e["guests"] == nil {
			t.Errorf("the event: %v", e)
		}
	}
	st := map[string]any{}
	res, _ := http.Get(base + "/api/state")
	json.NewDecoder(res.Body).Decode(&st)
	res.Body.Close()
	if sc := st["facts"].(map[string]any)["screen"].(map[string]any); sc["rev"] != 1.0 || sc["openGuest"] != "weather" || sc["epoch"] == nil {
		t.Errorf("kept: %v", sc)
	}
}

// A write made from a revision that is no longer the last changes nothing: it is refused with the record as it is
// now, so a screen that missed a change does not undo it. A write names the fields it changes; the rest stay. The
// revisions are one run's (its epoch, the same in each).
func TestAWriteFromAnOlderRevisionIsRefused(t *testing.T) {
	h, base := panelOn(t)
	a := stream(t, base)
	waitStreams(t, h, 1)
	if code, _ := post(t, base, map[string]any{"rev": 0, "guests": map[string]any{"news": 1}, "openGuest": "news"}); code != 200 {
		t.Fatal(code)
	}
	next(t, a)
	code, ans := post(t, base, map[string]any{"rev": 0, "openGuest": "weather"}) // made before the write above
	sc, _ := ans["screen"].(map[string]any)
	if code != http.StatusConflict || sc["rev"] != 1.0 || sc["openGuest"] != "news" {
		t.Fatalf("the stale write: %d %v", code, ans)
	}
	code, ans = post(t, base, map[string]any{"rev": 1, "openGuest": nil}) // CONTROL: from the last revision
	if code != 200 || ans["rev"] != 2.0 {
		t.Fatalf("CONTROL: %d %v", code, ans)
	}
	if e := next(t, a); e["rev"] != 2.0 || e["openGuest"] != nil || e["guests"] == nil || e["epoch"] != sc["epoch"] {
		t.Errorf("the fields named change, the others stay: %v", e)
	}
	if code, ans = post(t, base, map[string]any{"rev": "1"}); code != http.StatusConflict {
		t.Errorf("a revision not a number: %d %v", code, ans)
	}
}

// Her core sets what her screens show too (a host event "screen_set"): kept and told as a screen's write is, and named
// as no screen's.
func TestHerCoreSetsTheScreen(t *testing.T) {
	h, base := panelOn(t)
	a := stream(t, base)
	waitStreams(t, h, 1)
	post(t, base, map[string]any{"openGuest": "news", "from": "page-a"})
	next(t, a)
	h.emit(map[string]any{"ev": "screen_set", "t": 5, "stg": map[string]any{"what": "weather"}})
	e := next(t, a)
	if e["rev"] != 2.0 || e["openGuest"] != "news" || e["stg"].(map[string]any)["what"] != "weather" || e["t"] == 5.0 {
		t.Errorf("her core's write: %v", e)
	}
	if e["from"] != nil { // the page that wrote before would take her core's write for its own, and not show it
		t.Errorf("her core's write names the page before it: %v", e["from"])
	}
}

// Her core puts a tool's card and drops one by key, against the record as it is: a person's change a moment before
// (another card docked, one closed) stays.
func TestAPutAndADropKeepTheOtherGuests(t *testing.T) {
	w := &Web{}
	w.writeScreen(map[string]any{"guests": map[string]any{"music": map[string]any{"kind": "music"}, "news": map[string]any{"kind": "info"}}, "openGuest": "news"})
	w.writeScreen(map[string]any{"guests": map[string]any{"music": map[string]any{"kind": "music", "min": true}, "news": map[string]any{"kind": "info"}}}) // a person docks the radio
	rec, _ := w.writeScreen(map[string]any{"put": map[string]any{"weather": map[string]any{"kind": "info", "scene": "weather"}}, "drop": []any{"news"}, "openGuest": "weather"})
	gs := rec["guests"].(map[string]any)
	if len(gs) != 2 || gs["music"].(map[string]any)["min"] != true || gs["weather"] == nil || gs["news"] != nil || rec["openGuest"] != "weather" {
		t.Fatalf("%v", rec)
	}
	if rec["put"] != nil || rec["drop"] != nil {
		t.Errorf("put and drop kept in the record: %v", rec)
	}
	rec, _ = w.writeScreen(map[string]any{"drop": []any{"weather"}})
	if rec["openGuest"] != nil || len(rec["guests"].(map[string]any)) != 1 {
		t.Errorf("the open card dropped stays open: %v", rec)
	}
}

// A write's open card with the one it saw (openWas): taken when the record's is still that one; kept when another
// opened it meanwhile (her core opened a tool's card while a person docked the one before).
func TestAnOpenCardChangesOnlyFromTheOneSeen(t *testing.T) {
	w := &Web{}
	w.writeScreen(map[string]any{"openGuest": "music"})
	w.writeScreen(map[string]any{"openGuest": "info"}) // her core opens another
	rec, _ := w.writeScreen(map[string]any{"openGuest": nil, "openWas": "music"})
	if rec["openGuest"] != "info" || rec["openWas"] != nil {
		t.Fatalf("a dock of the radio closed her core's card: %v", rec)
	}
	rec, _ = w.writeScreen(map[string]any{"openGuest": nil, "openWas": "info"})
	if rec["openGuest"] != nil {
		t.Fatalf("the card seen open was not closed: %v", rec)
	}
	rec, _ = w.writeScreen(map[string]any{"openGuest": "music", "openWas": nil}) // none seen open, none open: taken
	if rec["openGuest"] != "music" {
		t.Errorf("%v", rec)
	}
}
