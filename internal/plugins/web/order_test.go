package web

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sse: her event stream over HTTP, each event as its kind, its id line and its data, until the test ends.
type sseEvent struct{ kind, id, data string }

func sse(t *testing.T, base string) <-chan sseEvent {
	t.Helper()
	res, err := http.Get(base + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	out := make(chan sseEvent, 1024)
	go func() {
		defer close(out)
		var e sseEvent
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				out <- e
				e = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				e.kind = line[7:]
			case strings.HasPrefix(line, "id: "):
				e.id = line[4:]
			case strings.HasPrefix(line, "data: "):
				e.data = line[6:]
			}
		}
	}()
	return out
}

// getJSON: her panel's answer to a GET, read into v, and its headers.
func getJSON(t *testing.T, url string, v any) http.Header {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatalf("%s: %v", url, err)
	}
	return res.Header
}

func nextSSE(t *testing.T, c <-chan sseEvent, what string) sseEvent {
	t.Helper()
	select {
	case e, ok := <-c:
		if !ok {
			t.Fatalf("%s: her stream ended", what)
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing in 5 s", what)
		return sseEvent{}
	}
}

// Her events are numbered once, and a snapshot says the last number it has: over HTTP each "ev" of her stream has an
// id line, "<run>.<seq>", going up; her status has none (it is whole each time); /api/state says "run" and
// "through", and the two lists say them in headers. An event her pages are not shown has a number too, so the
// numbers a stream sees have gaps.
func TestHerEventsAreNumberedOverHTTP(t *testing.T) {
	h, base := panelOn(t)
	evs := sse(t, base)
	if first := nextSSE(t, evs, "her status"); first.kind != "status" || first.id != "" {
		t.Fatalf("the first: %+v, want her status with no id", first)
	}
	waitStreams(t, h, 1)
	var st map[string]any
	getJSON(t, base+"/api/state", &st)
	run, _ := st["run"].(string)
	was, _ := st["through"].(float64) // her panel's own first lines are events too
	if run == "" {
		t.Fatalf("her state names no run: %v", st)
	}
	id := func(n float64) string { return fmt.Sprintf("%s.%.0f", run, was+n) }
	h.emit(map[string]any{"ev": "turn", "text": "one", "turn": 1})
	h.emit(map[string]any{"ev": "kept_back", "x": 1}) // not shown to her pages: numbered, not streamed
	h.emit(map[string]any{"ev": "turn", "text": "two", "turn": 2})
	a, b := nextSSE(t, evs, "the first turn"), nextSSE(t, evs, "the second turn")
	if a.kind != "ev" || a.id != id(1) || b.id != id(3) || !strings.Contains(b.data, `"two"`) {
		t.Errorf("the two turns: %+v, %+v; want ids %s and %s", a, b, id(1), id(3))
	}
	for _, path := range []string{"/api/conversation", "/api/recent"} {
		var list []any
		hd := getJSON(t, base+path, &list)
		if got, want := hd.Get(HeaderRun)+"."+hd.Get(HeaderThrough), id(3); got != want {
			t.Errorf("%s: its headers say %q, want %q", path, got, want)
		}
	}
	st = nil
	if getJSON(t, base+"/api/state", &st); st["through"] != was+3 || st["run"] != run {
		t.Errorf("her state after three: through %v run %v, want %v", st["through"], st["run"], was+3)
	}
}

// What "through" promises, tried against her panel while turns come in: a turn is in her conversation exactly when
// its number is not above the conversation's "through". So a screen that applies the events numbered above it shows
// no turn twice and loses none, whenever it happens to read. The conversation is read as fast as it answers while a
// hundred turns are told, so that many of the readings fall in between.
func TestThroughIsExact(t *testing.T) {
	h, base := panelOn(t)
	evs := sse(t, base)
	nextSSE(t, evs, "her status")
	waitStreams(t, h, 1)
	const turns = 100 // fewer than her conversation keeps (120): none is let go meanwhile
	told := make(chan struct{})
	go func() {
		defer close(told)
		for i := 1; i <= turns; i++ {
			h.emit(map[string]any{"ev": "turn", "text": fmt.Sprintf("turn-%d", i), "turn": i})
			time.Sleep(200 * time.Microsecond)
		}
	}()
	type reading struct {
		through uint64
		has     map[string]bool
	}
	var readings []reading
	read := func() {
		var list []map[string]any
		hd := getJSON(t, base+"/api/conversation", &list)
		r := reading{has: map[string]bool{}}
		r.through, _ = strconv.ParseUint(hd.Get(HeaderThrough), 10, 64)
		for _, e := range list {
			text, _ := e["text"].(string)
			r.has[text] = true
		}
		readings = append(readings, r)
	}
	for done := false; !done; {
		select {
		case <-told:
			done = true
		default:
		}
		read()
	}
	number := map[string]uint64{}
	for len(number) < turns {
		e := nextSSE(t, evs, "a turn")
		var ev map[string]any
		_ = json.Unmarshal([]byte(e.data), &ev)
		_, n, _ := strings.Cut(e.id, ".")
		seq, _ := strconv.ParseUint(n, 10, 64)
		text, _ := ev["text"].(string)
		if seq == 0 || text == "" {
			t.Fatalf("a turn on her stream: %+v", e)
		}
		number[text] = seq
	}
	between := 0
	for _, r := range readings {
		if n := len(r.has); n > 0 && n < turns {
			between++
		}
		for text, seq := range number {
			if r.has[text] != (seq <= r.through) {
				t.Fatalf("%s has number %d; a reading of her conversation says through %d and has it: %v", text, seq, r.through, r.has[text])
			}
		}
	}
	if between == 0 {
		t.Fatalf("none of %d readings fell between the turns: this run shows nothing", len(readings))
	}
	t.Logf("%d readings, %d of them between the turns", len(readings), between)
}

// A stream that does not take her events is ended when one cannot be given to it: none is dropped in silence. Another
// stream is not touched by it.
func TestAStreamThatFallsBehindIsEnded(t *testing.T) {
	w := &Web{}
	slow, endSlow := w.listen()
	defer endSlow()
	quick, endQuick := w.listen()
	defer endQuick()
	got := 0
	for i := 1; i <= 300; i++ {
		w.mu.Lock()
		w.tell(numbered{w.number(), map[string]any{"ev": "turn"}})
		w.mu.Unlock()
		e := <-quick
		if e.n != uint64(i) {
			t.Fatalf("the quick stream's event %d has number %d", i, e.n)
		}
	}
	for ended := false; !ended; {
		select {
		case e, ok := <-slow:
			if !ok {
				ended = true
				break
			}
			got++
			if e.n != uint64(got) {
				t.Fatalf("the slow stream's event %d has number %d", got, e.n)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("the slow stream was not ended: %d events taken from it, and it is still open", got)
		}
	}
	if got != 256 {
		t.Errorf("the slow stream had %d events before it was ended, want the 256 it could hold", got)
	}
	w.mu.Lock()
	left := len(w.streams)
	w.mu.Unlock()
	if left != 1 {
		t.Errorf("%d streams left, want the quick one", left)
	}
}
