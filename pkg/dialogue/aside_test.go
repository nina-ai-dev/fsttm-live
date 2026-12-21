package dialogue

import (
	"io"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// Aside (her Qt app's profiles, the user 2026-12-21: "one profile at a time from topmost window"): another window of
// hers in front, she neither hears this machine nor speaks aloud here; back in front, as her preferences say. Nothing
// of her preferences changes. CONTROL: a remote screen's microphone and voice are its own, aside or not.
func TestAsideSheNeitherHearsNorSpeaksHereAndNothingIsSaved(t *testing.T) {
	e := dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Engine: e, spk: audio.NewSpeaker("", 24000)}
	n.Ev = evlog.New(io.Discard)
	n.prefs = config.Prefs{Mic: true, Voice: true}
	run := func() { // what was sent to her dialog's goroutine, run
		for len(e.Ctl) > 0 {
			(<-e.Ctl)(e)
		}
	}
	if n.deaf() || n.Status().Aside {
		t.Fatal("aside before any")
	}
	if err := n.Do("aside", "on"); err != nil {
		t.Fatal(err)
	}
	run()
	if !n.deaf() || n.Status().Ears != "" || !n.Status().Aside || !e.Silent() {
		t.Fatalf("aside: deaf %v, ears %q, aside %v, silent %v", n.deaf(), n.Status().Ears, n.Status().Aside, e.Silent())
	}
	if p := n.Prefs(); !p.Mic || !p.Voice {
		t.Fatalf("her preferences changed: %+v", p)
	}
	n.remoteMic.Store(true) // CONTROL: a remote screen's microphone hears, aside or not
	if n.deaf() {
		t.Error("a remote screen's microphone not heard aside")
	}
	n.remoteMic.Store(false)
	if err := n.Do("aside", "off"); err != nil {
		t.Fatal(err)
	}
	run()
	if n.deaf() || n.Status().Aside || e.Silent() {
		t.Fatalf("back in front: deaf %v, aside %v, silent %v", n.deaf(), n.Status().Aside, e.Silent())
	}
	n.prefs.Voice = false // her voice off by her preference: still silent back in front
	n.Do("aside", "on")
	n.Do("aside", "off")
	run()
	if !e.Silent() {
		t.Error("back in front, her voice off by her preference was heard")
	}
	if err := n.Do("aside", "maybe"); err == nil {
		t.Error("aside maybe taken")
	}
}
