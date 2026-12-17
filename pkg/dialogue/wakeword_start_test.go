package dialogue

import (
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// A persona standing in from before her start (or across an update) has its own wake word on her microphone from the
// first second: SetWakeWord before the listener is made is kept, and the listener is made with it (nina-controller,
// 2026-12-17: Elio active, the Pixel's mic had Nina's word). A switch back to the config's word ("") is kept too.
// CONTROL: no persona's word set: the config's.
func TestAPersonasWakeWordIsOnTheMicFromItsStart(t *testing.T) {
	cfg := &config.Config{}
	cfg.Dialog.Wake.Word, cfg.Dialog.Wake.Label, cfg.Dialog.Wake.Threshold = "/m/nina.onnx", "NINA", 0.3
	n := &Dialogue{Cfg: cfg}
	if w, th, l, p := n.wordNow(cfg); w != "/m/nina.onnx" || th != 0.3 || l != "NINA" || p {
		t.Fatalf("CONTROL: the config's: %s %v %s %v", w, th, l, p)
	}
	if err := n.SetWakeWord("/p/elio/wake/elio.onnx", "ELIO", 0.8); err != nil { // no listener yet: kept, no error
		t.Fatal(err)
	}
	if w, th, l, p := n.wordNow(cfg); w != "/p/elio/wake/elio.onnx" || th != 0.8 || l != "ELIO" || !p {
		t.Fatalf("Elio's word for the listener made at her start: %s %v %s %v", w, th, l, p)
	}
	n.SetWakeWord("", "", 0) // Nina again
	if w, _, _, p := n.wordNow(cfg); w != "/m/nina.onnx" || p {
		t.Fatalf("back to the config's: %s %v", w, p)
	}
}
