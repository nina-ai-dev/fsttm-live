package dialogue

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

func noiseConfig(t *testing.T, model string, on bool) *config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "d.yaml")
	y := "audio:\n  confirm:\n    model: " + model + "\n    pref: true\nprefs:\n  narration: important\n  noise_filter: " +
		map[bool]string{true: "true", false: "false"}[on] + "\n"
	if err := os.WriteFile(p, []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// the noise filter as the person's choice, where its detector does not load (the old 32-bit tablet: no ONNX
// runtime, no model): no detector, not offered, and turning it on is refused
func TestNoiseFilterNotOfferedWithoutItsDetector(t *testing.T) {
	c := noiseConfig(t, filepath.Join(t.TempDir(), "none.onnx"), false)
	n := &Dialogue{Cfg: c, Ev: evlog.New(), prefs: c.Prefs}
	if confirm, _ := n.noiseFilter(); confirm != nil {
		t.Fatal("a detector without its model")
	}
	if n.filterChoice() != nil {
		t.Fatal("offered without its detector")
	}
	if _, err := n.SetPrefs(func(p *config.Prefs) { p.NoiseFilter = true }); err == nil {
		t.Fatal("turned on without its detector")
	}
}

// with its detector: offered; off, every frame confirmed (each utterance starts as before); on, silence is not a voice
func TestNoiseFilterSwitchedAtOnce(t *testing.T) {
	model := filepath.Join(os.Getenv("HOME"), ".local/share/nina/models/vad/silero_vad.onnx")
	if _, err := os.Stat(model); err != nil {
		t.Skip("no silero_vad.onnx (scripts/vad-models.sh)")
	}
	c := noiseConfig(t, model, false)
	n := &Dialogue{Cfg: c, Ev: evlog.New(), prefs: c.Prefs}
	confirm, done := n.noiseFilter()
	if confirm == nil {
		t.Fatal("no detector")
	}
	defer done()
	if n.filterChoice() == nil {
		t.Fatal("not offered")
	}
	silence := make([]byte, 640)
	if !confirm(silence) {
		t.Fatal("off: an utterance held")
	}
	n.filterOn.Store(true) // SetPrefs' switch (its other effects need her engine)
	for i := 0; i < 50; i++ {
		if confirm(silence) {
			t.Fatal("on: silence confirmed as a voice")
		}
	}
}
