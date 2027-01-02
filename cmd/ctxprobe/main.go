// ctxprobe: does her voice session keep the conversation? It drives live.Voice (the code her voice runs) with a
// setup as sent (FSTTM_SETUP_FILE's JSON), tells a code word in the first turn, talks of other things, then asks for it;
// each turn's prompt tokens (the model's usage, the one view of its context) show whether the context grows or is
// cut back. -drop takes a tool away mid-conversation (a plugin turned off): the session is replaced, its context kept.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
	"google.golang.org/genai"
)

func main() {
	setup := flag.String("setup", "", "the setup as sent (FSTTM_SETUP_FILE's JSON)")
	dup := flag.Int("dup", 0, "copies of the tools to add (a setup the size of a bigger one)")
	window := flag.Int64("window", 128000, "Voice.Window: the conversation kept beyond the setup (0: none)")
	key := flag.String("key", os.ExpandEnv("$HOME/.config/fsttm/gemini.key"), "API key file")
	model := flag.String("model", "gemini-3.1-flash-live-preview", "")
	drop := flag.String("drop", "", "a tool no longer offered from turn -at on (a plugin turned off)")
	at := flag.Int("at", 3, "the turn -drop takes effect")
	plain := flag.Bool("plain", false, "a plain system instruction instead of hers (her tools kept)")
	flag.Parse()

	var s struct {
		System string                       `json:"system"`
		Tools  []*genai.FunctionDeclaration `json:"tools"`
	}
	b, err := os.ReadFile(*setup)
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		panic(err)
	}
	if *plain {
		s.System = "You are a friendly voice assistant. Answer in a few words. Use a tool only when the person asks for something done."
	}
	decls := append([]*genai.FunctionDeclaration{}, s.Tools...)
	for i := 1; i <= *dup; i++ {
		for _, f := range s.Tools {
			c := *f
			c.Name = fmt.Sprintf("%s_spare%d", f.Name, i)
			decls = append(decls, &c)
		}
	}
	funcs := map[string]live.ToolFunc{}
	for _, f := range decls {
		name := f.Name
		funcs[name] = func(ctx context.Context, args map[string]any) map[string]any {
			fmt.Printf("    tool %s %v\n", name, args)
			return map[string]any{"status": "done", "text": "done"}
		}
	}

	var dropped bool
	var dmu sync.Mutex
	offer := func(name string) bool { dmu.Lock(); defer dmu.Unlock(); return !(dropped && name == *drop) }
	out := make(chan live.MindEvent, 1024)
	var mu sync.Mutex
	var prompts []int
	v := &live.Voice{
		Open:   func(ctx context.Context) (*genai.Client, error) { return live.NewClient(ctx, *key) },
		Model:  *model,
		System: s.System,
		Tools:  []*genai.Tool{{FunctionDeclarations: decls}},
		Funcs:  funcs,
		Offer:  offer,
		Window: *window,
		Out:    out,
		Log: func(ev string, d map[string]any) {
			switch ev {
			case "voice_usage":
				mu.Lock()
				prompts = append(prompts, int(d["prompt"].(int32)))
				mu.Unlock()
			case "voice_setup":
				fmt.Printf("setup: system ~%v tokens, %v tools ~%v tokens, window %v..%v\n", d["system_tokens"], d["tools"], d["tools_tokens"], d["window_target"], d["window_trigger"])
			case "voice_connected", "voice_closed", "voice_session_closed", "voice_go_away", "voice_resume_failed", "voice_timeout_reset":
				fmt.Printf("  [%s %v]\n", ev, d)
			}
		},
	}
	ctx := context.Background()
	if err := v.Connect(ctx); err != nil {
		panic(err)
	}
	defer v.Close()

	turns := []string{
		"For this conversation only, nothing to save anywhere: my code word is pelican forty-two. Just say okay.",
		"What is seven plus five?",
		"Name one colour of the sky at sunset.",
		"How many legs does a spider have?",
		"Say hello in Spanish, one word.",
		"What was my code word?",
	}
	fmt.Printf("window=%d dup=%d\n", *window, *dup)
	for i, t := range turns {
		if *drop != "" && i+1 == *at {
			dmu.Lock()
			dropped = true
			dmu.Unlock()
			fmt.Printf("  (%s no longer offered)\n", *drop)
		}
		mu.Lock()
		prompts = nil
		mu.Unlock()
		id, err := v.Turn(ctx, t)
		if err != nil {
			panic(err)
		}
		var said strings.Builder
		deadline := time.After(40 * time.Second)
	wait:
		for {
			select {
			case e := <-out:
				if e.Turn != id {
					continue
				}
				switch e.Kind {
				case live.MindSaid:
					said.WriteString(e.Text)
				case live.MindFailed:
					said.WriteString(" [failed: " + e.Err.Error() + "]")
				case live.MindDone, live.MindClosed:
					break wait
				}
			case <-deadline:
				said.WriteString(" [no turnComplete in 40 s]")
				break wait
			}
		}
		time.Sleep(300 * time.Millisecond) // the usage that follows the completion
		mu.Lock()
		fmt.Printf("%d. %q\n   prompt tokens per model call: %v\n   she: %s\n", i+1, t, prompts, strings.TrimSpace(said.String()))
		mu.Unlock()
	}
}
