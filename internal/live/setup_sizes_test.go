package live

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/genai"
)

// What her setup costs is logged when her mind connects, once for each setup: its system instruction and each tool's
// declaration, as sent; a new charter (another persona) is logged again.
func TestHerSetupsCostIsLoggedOncePerSetup(t *testing.T) {
	small := &genai.FunctionDeclaration{Name: "home_timers", Description: "a timer"}
	big := &genai.FunctionDeclaration{Name: "delegate", Description: strings.Repeat("a long description ", 40)}
	tools := []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{small, big}}}
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("test\n"), 0o600)
	var setups []map[string]any
	m := &TextMind{URL: "http://127.0.0.1:1", Model: "m", KeyFile: key, System: strings.Repeat("x", 4000), Tools: tools,
		Log: func(k string, d map[string]any) {
			if k == "voice_setup" {
				setups = append(setups, d)
			}
		}}
	_ = m.Connect(context.Background())
	_ = m.Connect(context.Background()) // the same setup again: not logged again
	if len(setups) != 1 {
		t.Fatalf("one setup, logged %d times", len(setups))
	}
	s := setups[0]
	sb, _ := json.Marshal(small)
	bb, _ := json.Marshal(big)
	by := s["by_tool"].(map[string]int)
	if s["system_chars"] != 4000 || s["system_tokens"] != 1000 || s["tools"] != 2 ||
		by["home_timers"] != len(sb) || by["delegate"] != len(bb) || s["tools_chars"] != len(sb)+len(bb) {
		t.Fatalf("its sizes: %v", s)
	}
	m.System = "another persona's charter"
	_ = m.Connect(context.Background())
	if len(setups) != 2 || setups[1]["system_chars"] != len("another persona's charter") {
		t.Fatalf("a new setup is logged again: %v", setups)
	}
}

// FSTTM_SETUP_FILE gets the whole setup as sent (a harness puts the same tools before another model); without it,
// nothing is written (CONTROL).
func TestHerSetupIsWrittenWhereFSTTMSetupFileSays(t *testing.T) {
	f := &genai.FunctionDeclaration{Name: "home_timers", Description: "a timer"}
	tools := []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{f}}}
	dir := t.TempDir()
	out := filepath.Join(dir, "setup.json")
	t.Setenv("FSTTM_SETUP_FILE", "")
	var last string
	logSetup(func(string, map[string]any) {}, &last, "her charter", tools)
	if _, err := os.Stat(out); err == nil {
		t.Fatal("CONTROL: no file named, none written")
	}
	t.Setenv("FSTTM_SETUP_FILE", out)
	last = ""
	logSetup(func(string, map[string]any) {}, &last, "her charter", tools)
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		System string                       `json:"system"`
		Tools  []*genai.FunctionDeclaration `json:"tools"`
	}
	if err := json.Unmarshal(b, &got); err != nil || got.System != "her charter" || len(got.Tools) != 1 || got.Tools[0].Name != "home_timers" {
		t.Fatalf("the setup written: %s (%v)", b, err)
	}
}
