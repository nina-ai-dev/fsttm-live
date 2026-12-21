package dialogue

import (
	"io"
	"testing"
	"time"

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

// Aside for a while ("for:DURATION", another of her on this machine in front, the user 2026-12-21): aside, told again
// before its end it lasts, untold it ends by itself (a window gone without telling her); "off" ends it at once and
// "on" keeps it for good. CONTROL: a duration not a duration, or past 10m, is refused.
func TestAsideForAWhileEndsByItselfUnlessToldAgain(t *testing.T) {
	e := dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Engine: e, spk: audio.NewSpeaker("", 24000)}
	n.Ev = evlog.New(io.Discard)
	n.prefs = config.Prefs{Mic: true, Voice: true}
	go func() {
		for f := range e.Ctl {
			f(e)
		}
	}()
	waitAside := func(want bool, within time.Duration) bool {
		for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if n.Status().Aside == want {
				return true
			}
		}
		return n.Status().Aside == want
	}
	if err := n.Do("aside", "for:150ms"); err != nil || !n.Status().Aside {
		t.Fatalf("aside for 150ms: %v, aside %v", err, n.Status().Aside)
	}
	for i := 0; i < 4; i++ { // told again every 80 ms: it lasts past its first 150 ms
		time.Sleep(80 * time.Millisecond)
		n.Do("aside", "for:150ms")
		if !n.Status().Aside {
			t.Fatalf("told again, it ended (%d)", i)
		}
	}
	if !waitAside(false, time.Second) {
		t.Fatal("untold, it did not end by itself")
	}
	n.Do("aside", "for:150ms")
	n.Do("aside", "off") // off: at once
	if n.Status().Aside {
		t.Fatal("off did not end it")
	}
	n.Do("aside", "for:50ms")
	n.Do("aside", "on") // on: for good, its end dropped
	time.Sleep(150 * time.Millisecond)
	if !n.Status().Aside {
		t.Fatal("on after for: ended by the old end")
	}
	n.Do("aside", "off")
	for _, bad := range []string{"for:", "for:soon", "for:-1s", "for:11m"} {
		if err := n.Do("aside", bad); err == nil {
			t.Errorf("CONTROL: %q taken", bad)
		}
	}
}
