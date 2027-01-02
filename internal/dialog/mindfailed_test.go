package dialog

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// failingRig: the engine with a real text mind whose server refuses while down is true, and else answers with answer.
func failingRig(t *testing.T, cfg Config, answer string) (*rig, *atomic.Bool) {
	down := &atomic.Bool{}
	down.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			http.Error(w, `{"error":{"message":"overloaded"}}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"` + answer + `"}}]}`))
	}))
	t.Cleanup(srv.Close)
	r := newRig(t, cfg)
	r.e.mind = &live.TextMind{URL: srv.URL, Model: "local", Out: r.e.MindEv}
	return r, down
}

// answered hands the engine what the mind sends, to the turn's end.
func (r *rig) answered(t *testing.T) {
	for {
		select {
		case m := <-r.e.MindEv:
			r.e.onMind(m)
			if m.Kind == live.MindDone {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the turn did not end")
		}
	}
}

// A note's turn (a reminder) that the mind fails is no delivery: nothing of hers is said, and the note is kept and
// delivered at the next try.
func TestANoteWhoseMindFailsIsKeptForTheNextTry(t *testing.T) {
	r, down := failingRig(t, Config{Silent: true, Spoken: true}, "The tea timer is up.")
	note := Note{Level: Urgent, Text: "The tea timer is up."}
	r.e.onNote(note)
	r.e.tryNote()
	r.answered(t)
	if len(r.e.pending) != 1 || r.e.pending[0] != note || r.e.replying {
		t.Fatalf("the note of a failed turn was not kept: pending %v, said %q", r.e.pending, r.dones)
	}
	if len(r.chunks) != 0 {
		t.Fatalf("a note's failed turn said something: %q", r.chunks)
	}
	down.Store(false)
	r.e.noteRetryAt = time.Time{}
	r.e.tryNote()
	r.answered(t)
	if len(r.e.pending) != 0 || len(r.e.notesInTurn) != 0 || len(r.chunks) != 1 || r.chunks[0] != "The tea timer is up." {
		t.Fatalf("the note was not delivered at the next try: pending %v, said %q", r.e.pending, r.chunks)
	}
}

// A person's turn that the mind fails says so once, in the engine's words or the host's.
func TestAPersonsTurnWhoseMindFailsSaysSoOnce(t *testing.T) {
	for _, c := range []struct {
		host func(error) string
		want string
	}{
		{nil, UnreachableWords},
		{func(error) string { return "" }, UnreachableWords},
		{func(err error) string { return "No mind here." }, "No mind here."},
	} {
		r, _ := failingRig(t, Config{Silent: true, Unreachable: c.host}, "")
		r.e.onTyped("How warm is it?")
		r.answered(t)
		if len(r.chunks) != 1 || r.chunks[0] != c.want || len(r.dones) != 1 || r.e.replying {
			t.Fatalf("said %q, replies %q; want %q once", r.chunks, r.dones, c.want)
		}
	}
}
