package dialogue

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

func wakeConfig(t *testing.T, on bool) *config.Config {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "d.yaml")
	y := "dialog:\n  awake_for: 12h\n  start_asleep: false\n  wake:\n    mode: cloud\n    pref: local\n    asleep_after: 90s\n    engine: oww\n" +
		"    model: " + dir + "/oww\n    word: " + dir + "/oww/nina.onnx\nprefs:\n  wake_word: " + map[bool]string{true: "true", false: "false"}[on] + "\n"
	if err := os.WriteFile(p, []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// the wake word chosen but not loadable (no models here): she starts as the config says (her name the
// transcriber's, awake), and the choice is not offered
func TestPrefWakeFallsBack(t *testing.T) {
	c := wakeConfig(t, true)
	n := &Dialogue{Cfg: c}
	var evs []string
	if sp := n.prefWake(c, func(k string, _ map[string]any) { evs = append(evs, k) }); sp != nil {
		t.Fatalf("a spotter without models: %v", sp)
	}
	if c.Dialog.Wake.Mode != "cloud" || c.Dialog.StartAsleep || c.Dialog.AwakeFor != 12*time.Hour || n.wakeOn.Load() {
		t.Fatalf("fell back to: %+v %v %v %v", c.Dialog.Wake.Mode, c.Dialog.StartAsleep, c.Dialog.AwakeFor, n.wakeOn.Load())
	}
	if len(evs) == 0 || evs[0] != "kws_error" {
		t.Fatalf("its error logged: %v", evs)
	}
	if n.wakeAvailable() || n.wakeChoice() != nil {
		t.Fatal("offered without its models")
	}
}

// not chosen: the config's mode, nothing loaded
func TestPrefWakeOff(t *testing.T) {
	c := wakeConfig(t, false)
	n := &Dialogue{Cfg: c}
	if sp := n.prefWake(c, func(string, map[string]any) {}); sp != nil || c.Dialog.Wake.Mode != "cloud" || c.Dialog.StartAsleep {
		t.Fatalf("off: %v %s %v", sp, c.Dialog.Wake.Mode, c.Dialog.StartAsleep)
	}
}

// chosen, with its models and the runtime here: local, asleep at the start, asleep after asleep_after; offered as on
func TestPrefWakeOn(t *testing.T) {
	models, _ := filepath.Abs("../../models/oww")
	if _, err := os.Stat(filepath.Join(models, "nina.onnx")); err != nil {
		t.Skip("no wake word models")
	}
	c := wakeConfig(t, true)
	c.Dialog.Wake.Model, c.Dialog.Wake.Word = models, filepath.Join(models, "nina.onnx")
	n := &Dialogue{Cfg: c}
	if !n.wakeAvailable() {
		t.Skip("no ONNX runtime in this process (ORT_LIB)")
	}
	if sp := n.prefWake(c, func(string, map[string]any) {}); sp == nil {
		t.Fatal("no spotter")
	}
	if c.Dialog.Wake.Mode != "local" || !c.Dialog.StartAsleep || c.Dialog.AwakeFor != 90*time.Second || n.wakeChoice()[0] != "on" {
		t.Fatalf("on: %s %v %v %v", c.Dialog.Wake.Mode, c.Dialog.StartAsleep, c.Dialog.AwakeFor, n.wakeChoice())
	}
}

// switched while she runs, it takes effect at once (the controller, 2026-12-16: a switch turned on that then read off
// until her next start was a bug to the person): on, local, her spotter in the engine, asleep, asleep after
// asleep_after, reported on; off again, the start's cloud, no spotter, awake, awake_for 12 h, reported off. CONTROL:
// before the switch, cloud and off.
func TestWakeSwitchesAtOnce(t *testing.T) {
	models, _ := filepath.Abs("../../models/oww")
	if _, err := os.Stat(filepath.Join(models, "nina.onnx")); err != nil {
		t.Skip("no wake word models")
	}
	c := wakeConfig(t, false)
	c.Dialog.Wake.Model, c.Dialog.Wake.Word = models, filepath.Join(models, "nina.onnx")
	n := &Dialogue{Cfg: c, Ev: evlog.New()}
	if !n.wakeAvailable() {
		t.Skip("no ONNX runtime in this process (ORT_LIB)")
	}
	if sp := n.prefWake(c, n.Ev.Ev); sp != nil {
		t.Fatal("CONTROL: a spotter while off")
	}
	n.Engine = dialog.New(dialog.Config{AwakeFor: c.Dialog.AwakeFor, Wake: c.Dialog.Wake.Mode, MindLinger: time.Hour}, nil, nil, nil, nil, func(string, map[string]any) {})
	run := func() { // the dialog's goroutine: what the switch sent it
		for len(n.Engine.Ctl) > 0 {
			(<-n.Engine.Ctl)(n.Engine)
		}
	}
	if n.wakeChoice()[0] != "off" || n.Status().Ears != "cloud" || !n.Engine.Attn.Awake() {
		t.Fatalf("CONTROL off: %v %q", n.wakeChoice(), n.Status().Ears)
	}
	if err := n.setWake(true); err != nil {
		t.Fatal(err)
	}
	run()
	if n.wakeChoice()[0] != "on" || n.Status().Ears != "local" || !n.wakeHear.Load() || n.stream() == nil {
		t.Fatalf("on: %v %q %v", n.wakeChoice(), n.Status().Ears, n.wakeHear.Load())
	}
	if n.Engine.Attn.Awake() || n.Engine.Attn.AwakeFor != 90*time.Second {
		t.Fatalf("on: awake %v, awake for %v", n.Engine.Attn.Awake(), n.Engine.Attn.AwakeFor)
	}
	if err := n.setWake(false); err != nil {
		t.Fatal(err)
	}
	run()
	if n.wakeChoice()[0] != "off" || n.Status().Ears != "cloud" || n.wakeHear.Load() || c.Dialog.Wake.Mode != "cloud" {
		t.Fatalf("off: %v %q %v %s", n.wakeChoice(), n.Status().Ears, n.wakeHear.Load(), c.Dialog.Wake.Mode)
	}
	if !n.Engine.Attn.Awake() || n.Engine.Attn.AwakeFor != 12*time.Hour {
		t.Fatalf("off: awake %v, awake for %v", n.Engine.Attn.Awake(), n.Engine.Attn.AwakeFor)
	}
}
