package dialogue

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// WITHOUT dialog.wake.stops.keywords NOTHING CHANGES (Nina Live's configs name none): no spotter's stop words, no event
// of theirs, the frames go where they went. With keywords but no spotter loaded (wake.kws not set, or not loaded): said
// (stops_error), and none. CONTROL: a config that names keywords reads them.
func TestWithoutStopKeywordsNothingChanges(t *testing.T) {
	c := wakeConfig(t, true)
	n := &Dialogue{Cfg: c, Ev: evlog.New(io.Discard), prefs: c.Prefs}
	var evs []string
	ev := func(k string, _ map[string]any) { evs = append(evs, k) }
	if s := n.loadKWSStops(c, ev); s != nil || len(evs) != 0 {
		t.Fatalf("no keywords: stops %v, events %v", s, evs)
	}
	n.tapFrame(make([]byte, 640)) // no stop words of the spotter's: nothing to feed
	kw := filepath.Join(t.TempDir(), "stops.txt")
	if err := os.WriteFile(kw, []byte("▁ST O P @STOP\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Dialog.Wake.Stops.Keywords = kw
	if s := n.loadKWSStops(c, ev); s != nil || len(evs) != 1 || evs[0] != "stops_error" {
		t.Fatalf("keywords, no spotter: stops %v, events %v", s, evs)
	}
	// CONTROL: the config's field is read
	p := filepath.Join(t.TempDir(), "d.yaml")
	y := "dialog:\n  wake:\n    stops:\n      keywords: " + kw + "\n      say:\n        NINA_STOP: Nina, stop.\n"
	if err := os.WriteFile(p, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if st := r.Dialog.Wake.Stops; st.Keywords != kw || st.Say["NINA_STOP"] != "Nina, stop." {
		t.Fatalf("CONTROL: the config read as %q, %v", st.Keywords, st.Say)
	}
}

// A spotter's stop label is the turn the config gives it, else its words. CONTROL: a label given "" in the config is
// her name (StopWord's).
func TestAStopLabelsTurn(t *testing.T) {
	say := map[string]string{"NINA_STOP": "Nina, stop.", "NINA": ""}
	for label, want := range map[string]string{"STOP": "Stop.", "WAIT": "Wait.", "NINA_STOP": "Nina, stop.", "HOLD_ON": "Hold on.", "NINA": ""} {
		if got := labelSay(label, say); got != want {
			t.Errorf("%s: %q, want %q", label, got, want)
		}
	}
}
