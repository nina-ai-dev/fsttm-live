package dialogue

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// The user, 2026-12-10: her attention follows her microphone when the person switches it: off, she sleeps at once;
// on, she wakes. CONTROLS: her voice's switch, off or on, changes neither her attention nor her microphone; a pref
// that is neither (her knob) changes nothing; the microphone set to what it already was does not wake her.
func TestHerAttentionFollowsTheMicrophoneSwitch(t *testing.T) {
	c := noiseConfig(t, "", false)
	c.Prefs.Voice, c.Prefs.Mic = true, true
	var evs []string
	e := dialog.New(dialog.Config{MindLinger: time.Hour}, nil, nil, nil, nil, func(k string, _ map[string]any) { evs = append(evs, k) })
	n := &Dialogue{Cfg: c, Ev: evlog.New(), prefs: c.Prefs, Engine: e, spk: audio.NewSpeaker("", 24000),
		SavePrefs: func(Prefs) error { return nil }}
	set := func(f func(*config.Prefs)) Prefs {
		t.Helper()
		p, err := n.SetPrefs(f)
		if err != nil {
			t.Fatal(err)
		}
		for len(e.Ctl) > 0 {
			(<-e.Ctl)(e)
		}
		return p
	}
	if !e.Attn.Awake() {
		t.Fatal("not awake to begin with")
	}
	if p := set(func(p *config.Prefs) { p.Voice = false }); !e.Attn.Awake() || !p.Mic {
		t.Fatalf("CONTROL: her voice turned off: awake %v, mic %v: %v", e.Attn.Awake(), p.Mic, evs)
	}
	if p := set(func(p *config.Prefs) { p.Voice = true }); !e.Attn.Awake() || !p.Mic {
		t.Fatalf("CONTROL: her voice turned on: awake %v, mic %v", e.Attn.Awake(), p.Mic)
	}
	if set(func(p *config.Prefs) { p.Mic = false }); e.Attn.Awake() {
		t.Fatalf("awake after her microphone was turned off: %v", evs)
	}
	if p := set(func(p *config.Prefs) { p.Voice = false }); e.Attn.Awake() || p.Mic {
		t.Fatalf("CONTROL: asleep, her voice turned off: awake %v, mic %v", e.Attn.Awake(), p.Mic)
	}
	if p := set(func(p *config.Prefs) { p.Voice = true }); e.Attn.Awake() || p.Mic {
		t.Fatalf("CONTROL: asleep, her voice turned on woke her or opened her microphone: awake %v, mic %v", e.Attn.Awake(), p.Mic)
	}
	if set(func(p *config.Prefs) { p.Mic = true }); !e.Attn.Awake() {
		t.Fatalf("asleep after her microphone was turned on: %v", evs)
	}
	e.Sleep() // she fell asleep by herself, her microphone still on
	if set(func(p *config.Prefs) { p.Mic = true }); e.Attn.Awake() {
		t.Fatal("CONTROL: her microphone set to on when it was on woke her")
	}
}
