package config

import (
	"os"
	"path/filepath"
	"testing"
)

// the person's prefs in a file of their own: read over the config's defaults, saved there only, so a new copy of the
// config (an app update) keeps them (the user, 2026-11-30)
func TestPrefsFileSurvivesANewConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "dialogue.yaml")
	conf := []byte("prefs_file: prefs.yaml\nprefs:\n  mic: true\n  voice: true\n  voice_name: Zephyr\n  narration: important\n")
	if err := os.WriteFile(cfg, conf, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Prefs.Mic || c.Prefs.VoiceName != "Zephyr" {
		t.Fatalf("the defaults: %+v", c.Prefs)
	}
	p := c.Prefs
	p.VoiceName, p.WakeWord, p.Bubble = "Kore", true, 2.5
	if err := c.SavePrefs(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != string(conf) {
		t.Fatalf("the config written: %s", b)
	}
	if err := os.WriteFile(cfg, conf, 0o644); err != nil { // the update: a new copy of the config
		t.Fatal(err)
	}
	c, err = Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c.Prefs.VoiceName != "Kore" || !c.Prefs.WakeWord || c.Prefs.Bubble != 2.5 || !c.Prefs.Mic {
		t.Fatalf("after the update: %+v", c.Prefs)
	}
}
