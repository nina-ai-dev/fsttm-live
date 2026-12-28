package dialogue

import (
	"io"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// AN APPLICATION IS TOLD OF EACH CHANGE OF HER PREFERENCES (2026-12-28: the sound bubble did nothing where
// an application plays her voice through her own speaker): OnPrefs gets the preferences a change made, after it (her lock
// free: it may read them again); a change refused tells it nothing. CONTROL (planted by hand, not here): SetPrefs not
// calling OnPrefs fails the first check.
func TestAnApplicationIsToldOfEachChangeOfHerPreferences(t *testing.T) {
	c := wakeConfig(t, false)
	e := dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Cfg: c, Ev: evlog.New(io.Discard), prefs: c.Prefs, spk: audio.NewSpeaker("", 24000), Engine: e,
		SavePrefs: func(Prefs) error { return nil }}
	var told []config.Prefs
	n.OnPrefs = func(p config.Prefs) {
		_ = n.Prefs() // her lock is free
		told = append(told, p)
	}
	if _, err := n.SetPrefs(func(p *config.Prefs) { p.Bubble = 3 }); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].Bubble != 3 {
		t.Fatalf("told %d times (%+v); want once, bubble 3", len(told), told)
	}
	if _, err := n.SetPrefs(func(p *config.Prefs) { p.Bubble = 99 }); err == nil {
		t.Fatal("a bubble of 99 m was taken")
	}
	if len(told) != 1 {
		t.Fatalf("a refused change told it: %d times", len(told))
	}
}
