package dialogue

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// prefs.mic_front: "" (the plain mic while she sleeps, the default), plain, or call (the call's always), nothing else;
// kept as her prefs are (the Pixel, 2026-12-18).
func TestMicFrontIsTheCallsOrPlain(t *testing.T) {
	c := noiseConfig(t, "", false)
	e := dialog.New(dialog.Config{MindLinger: time.Hour}, nil, nil, nil, nil, func(string, map[string]any) {})
	var saved Prefs
	n := &Dialogue{Cfg: c, Ev: evlog.New(), prefs: c.Prefs, Engine: e, spk: audio.NewSpeaker("", 24000),
		SavePrefs: func(p Prefs) error { saved = p; return nil }}
	set := func(v string) error {
		_, err := n.SetPrefs(func(p *config.Prefs) { p.MicFront = v })
		for len(e.Ctl) > 0 {
			(<-e.Ctl)(e)
		}
		return err
	}
	if err := set("loud"); err == nil {
		t.Error("mic_front \"loud\" taken")
	}
	if err := set("plain"); err != nil || n.Prefs().MicFront != "plain" || saved.MicFront != "plain" {
		t.Fatalf("plain: %v, now %q, saved %q", err, n.Prefs().MicFront, saved.MicFront)
	}
	if err := set("call"); err != nil || n.Prefs().MicFront != "call" || saved.MicFront != "call" {
		t.Errorf("the call's always: %v", err)
	}
	if err := set(""); err != nil || n.Prefs().MicFront != "" {
		t.Errorf("back to the default: %v", err)
	}
}
