package main

import (
	"context"
	"testing"
)

// The sample's one tool switches its lamp and says how it is. CONTROL: an intent it does not know changes nothing.
func TestDemoLamp(t *testing.T) {
	d := &demo{}
	call := d.funcs()["demo_lamp"]
	if call == nil || len(d.tools()) != 1 || d.tools()[0].FunctionDeclarations[0].Name != "demo_lamp" {
		t.Fatal("the sample does not declare demo_lamp")
	}
	if got := call(context.Background(), map[string]any{"intent": "on"}); got["lamp"] != "on" {
		t.Fatalf("on: %v", got)
	}
	if got := call(context.Background(), map[string]any{"intent": "BLINK"}); got["error"] == nil {
		t.Fatalf("CONTROL, an unknown intent: %v", got)
	}
	if got := call(context.Background(), map[string]any{"intent": "QUERY"}); got["lamp"] != "on" {
		t.Fatalf("the unknown intent changed it: %v", got)
	}
}
