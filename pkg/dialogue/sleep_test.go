package dialogue

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// The user, 2026-12-08: her voice (or her microphone) turned off, she sleeps at once: the person stops her, and what
// she was saying or reading has no reason to go on. CONTROL: turned on again, she is not woken.
func TestVoiceOffSendsHerToSleep(t *testing.T) {
	c := noiseConfig(t, "", false)
	c.Prefs.Voice, c.Prefs.Mic = true, true
	var evs []string
	e := dialog.New(dialog.Config{MindLinger: time.Hour}, nil, nil, nil, nil, func(k string, _ map[string]any) { evs = append(evs, k) })
	n := &Dialogue{Cfg: c, Ev: evlog.New(), prefs: c.Prefs, Engine: e, spk: audio.NewSpeaker("", 24000),
		SavePrefs: func(Prefs) error { return nil }}
	if !e.Attn.Awake() {
		t.Fatal("not awake to begin with")
	}
	run := func() {
		for len(e.Ctl) > 0 {
			(<-e.Ctl)(e)
		}
	}
	if _, err := n.SetPrefs(func(p *config.Prefs) { p.Voice = false }); err != nil {
		t.Fatal(err)
	}
	run()
	if e.Attn.Awake() {
		t.Fatalf("awake after her voice was turned off: %v", evs)
	}
	e.Wake()
	if _, err := n.SetPrefs(func(p *config.Prefs) { p.Voice = true }); err != nil {
		t.Fatal(err)
	}
	run()
	if !e.Attn.Awake() {
		t.Fatal("CONTROL: turning her voice on put her to sleep")
	}
}
