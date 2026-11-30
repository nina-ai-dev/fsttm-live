package dialogue

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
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
	if c.Dialog.Wake.Mode != "cloud" || c.Dialog.StartAsleep || c.Dialog.AwakeFor != 12*time.Hour || n.wakeOn {
		t.Fatalf("fell back to: %+v %v %v %v", c.Dialog.Wake.Mode, c.Dialog.StartAsleep, c.Dialog.AwakeFor, n.wakeOn)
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
