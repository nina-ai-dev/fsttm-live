package live

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"

	"google.golang.org/genai"
)

// SetupSizes is what a mind's setup costs before anybody speaks: its system instruction and each tool's declaration,
// in characters as sent (a declaration as its JSON), and the same as tokens at about four characters each (the
// model's own count, its usage, includes the conversation). The user, 2026-12-14: "please check tokens they occupy"
// (her voice's first turn of a fresh session cost about 24 000 prompt tokens; her charter is under 3 000).
func SetupSizes(system string, tools []*genai.Tool) map[string]any {
	by := map[string]int{}
	total, n := 0, 0
	for _, t := range tools {
		if t == nil {
			continue
		}
		for _, f := range t.FunctionDeclarations {
			if f == nil {
				continue
			}
			b, _ := json.Marshal(f)
			by[f.Name] = len(b)
			total += len(b)
			n++
		}
		if t.GoogleSearch != nil { // a built-in tool: its name only
			by["google_search (built in)"] = 0
		}
	}
	return map[string]any{"system_chars": len(system), "system_tokens": tokensOf(len(system)),
		"tools": n, "tools_chars": total, "tools_tokens": tokensOf(total), "by_tool": by}
}

func tokensOf(chars int) int { return (chars + 3) / 4 }

// setupTokens: what a setup costs, in tokens by SetupSizes' estimate (its instruction and its tools' declarations).
func setupTokens(system string, tools []*genai.Tool) int64 {
	z := SetupSizes(system, tools)
	return int64(z["system_tokens"].(int) + z["tools_tokens"].(int))
}

// windowOf: the sliding window's trigger and target for a setup of setup tokens (setupTokens) and a conversation of
// window tokens: the trigger above the setup by the whole window, the target by half of it, whatever the setup grows
// to. The estimate is under the model's own count (her setup of 12-19: 20 800 estimated, 23 100 to 23 900 counted), so
// a quarter of the setup more is its floor.
func windowOf(setup, window int64) (trigger, target int64) {
	floor := setup + setup/4
	return floor + window, floor + window/2
}

// setupKey tells one setup from another: a persona's charter or another tool set is a new setup, logged again.
func setupKey(system string, tools []*genai.Tool) string {
	h := fnv.New64a()
	h.Write([]byte(system))
	for _, t := range tools {
		b, _ := json.Marshal(t)
		h.Write(b)
	}
	return fmt.Sprintf("%x", h.Sum64())
}

// logSetup logs "voice_setup" (SetupSizes) when this setup was not logged before (last: the key logged last).
func logSetup(log func(string, map[string]any), last *string, system string, tools []*genai.Tool, window ...*genai.ContextWindowCompressionConfig) {
	if log == nil {
		return
	}
	k := setupKey(system, tools)
	if k == *last {
		return
	}
	*last = k
	z := SetupSizes(system, tools)
	for _, w := range window { // the sliding window it was given: where the conversation is cut (Voice.Window)
		if w != nil && w.TriggerTokens != nil && w.SlidingWindow != nil && w.SlidingWindow.TargetTokens != nil {
			z["window_trigger"], z["window_target"] = *w.TriggerTokens, *w.SlidingWindow.TargetTokens
		}
	}
	log("voice_setup", z)
	dumpSetup(system, tools)
}

// dumpSetup writes the whole setup, as sent, to the file FSTTM_SETUP_FILE names (none: nothing written): its system
// instruction and every function declaration. A test harness reads it to put the same tools before another model
// (nina-narratives sitl/llm.py: the SITL's local model is given what her voice is given; the user, 2026-12-19:
// "Init toolchain should be the same as release"). Only the setup: no word of a conversation is in it.
func dumpSetup(system string, tools []*genai.Tool) {
	path := os.Getenv("FSTTM_SETUP_FILE")
	if path == "" {
		return
	}
	var fs []*genai.FunctionDeclaration
	for _, t := range tools {
		if t != nil {
			for _, f := range t.FunctionDeclarations {
				if f != nil {
					fs = append(fs, f)
				}
			}
		}
	}
	b, err := json.MarshalIndent(map[string]any{"system": system, "tools": fs}, "", " ")
	if err == nil {
		_ = os.WriteFile(path, append(b, '\n'), 0o644)
	}
}
