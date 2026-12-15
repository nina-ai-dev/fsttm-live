package main

import (
	"context"
	"strings"
	"sync"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
	"google.golang.org/genai"
)

// demo is the sample's one tool, for trying the voice with something to do: a lamp, on or off.
type demo struct {
	mu sync.Mutex
	on bool
}

func (d *demo) tools() []*genai.Tool {
	return []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{
		Name:        "demo_lamp",
		Description: "A lamp in the room: switch it on or off, or ask whether it is on.",
		Parameters: &genai.Schema{Type: genai.TypeObject, Properties: map[string]*genai.Schema{
			"intent": {Type: genai.TypeString, Description: "ON, OFF or QUERY"},
		}, Required: []string{"intent"}},
	}}}}
}

func (d *demo) funcs() map[string]live.ToolFunc {
	return map[string]live.ToolFunc{"demo_lamp": func(_ context.Context, args map[string]any) map[string]any {
		in, _ := args["intent"].(string)
		d.mu.Lock()
		defer d.mu.Unlock()
		switch strings.ToUpper(strings.TrimSpace(in)) {
		case "ON":
			d.on = true
		case "OFF":
			d.on = false
		case "QUERY":
		default:
			return map[string]any{"error": "intent must be ON, OFF or QUERY"}
		}
		state := "off"
		if d.on {
			state = "on"
		}
		return map[string]any{"lamp": state, "status": "done"}
	}}
}
