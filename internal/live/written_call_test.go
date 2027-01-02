package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/genai"
)

// writingMind: a text mind with three tools, and a server that answers with each text in turn (the last again after); a
// text that begins with "call " is a call made as it should be: its tool, and its arguments.
func writingMind(t *testing.T, answers ...string) (m *TextMind, out chan MindEvent, requests, called, logged *[]string) {
	t.Helper()
	var mu sync.Mutex
	requests, called, logged = &[]string{}, &[]string{}, &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Messages []map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&b)
		all, _ := json.Marshal(b.Messages)
		mu.Lock()
		*requests = append(*requests, string(all))
		a := answers[min(len(*requests), len(answers))-1]
		mu.Unlock()
		msg := map[string]any{"role": "assistant", "content": a}
		if c, ok := strings.CutPrefix(a, "call "); ok {
			name, args, _ := strings.Cut(c, " ")
			msg = map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "c", "type": "function",
				"function": map[string]any{"name": name, "arguments": args}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	t.Cleanup(srv.Close)
	text := map[string]any{"type": "string"}
	gate := func(more map[string]any, needs ...string) map[string]any {
		props := map[string]any{"act": map[string]any{"type": "string", "enum": []any{"request", "question"}}, "said_to": text, "evidence": text, "also": map[string]any{"type": "array"}}
		for k, v := range more {
			props[k] = v
		}
		return map[string]any{"type": "object", "properties": props, "required": append([]string{"act", "said_to", "evidence"}, needs...)}
	}
	decl := func(name string, p map[string]any) *genai.FunctionDeclaration {
		return &genai.FunctionDeclaration{Name: name, ParametersJsonSchema: p}
	}
	out = make(chan MindEvent, 32)
	m = &TextMind{URL: srv.URL, Model: "local", connected: true, Out: out, cancelled: map[int]bool{}, Funcs: map[string]ToolFunc{},
		Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{
			decl("air_adjust", gate(map[string]any{"what": text, "zone": text, "celsius": map[string]any{"type": "number"}}, "what", "zone")),
			decl("air_switch", gate(map[string]any{"what": text, "on": map[string]any{"type": "boolean"}}, "what", "on")),
			decl("go_to", gate(map[string]any{"place": text})),
		}}},
		Log: func(k string, f map[string]any) {
			mu.Lock()
			defer mu.Unlock()
			if k == "mind_written_call" {
				*logged = append(*logged, fmt.Sprint(f["tool"], " ", f["taken"]))
				if len(f) != 2 {
					t.Errorf("more in her log than the tool's name: %v", f)
				}
			}
		}}
	for _, n := range []string{"air_adjust", "air_switch", "go_to"} {
		m.Funcs[n] = func(_ context.Context, args map[string]any) map[string]any {
			b, _ := json.Marshal(args)
			mu.Lock()
			*called = append(*called, n+" "+string(b))
			mu.Unlock()
			return map[string]any{"status": "done"}
		}
	}
	return m, out, requests, called, logged
}

func turnOf(t *testing.T, m *TextMind, out chan MindEvent) (said string, wordless bool) {
	t.Helper()
	if _, err := m.Turn(context.Background(), "please"); err != nil {
		t.Fatal(err)
	}
	for e := range out {
		switch e.Kind {
		case MindSaid:
			said += e.Text + "|"
		case MindWordless:
			wordless = true
		case MindDone:
			return said, wordless
		}
	}
	return
}

// The forms that gpt-oss:20b wrote on 2 January 2027, with other tools: each is taken as the call, nothing of it is said or
// kept as text, and the calls are made in their order.
func TestACallWrittenAsTextIsTheCall(t *testing.T) {
	const on = `{"act":"request","evidence":"automatic off","on":false,"said_to":"you","what":"automatic"}`
	const warm = `{"act":"request","celsius":22,"evidence":"22 degrees","said_to":"you","what":"temperature","zone":"driver"}`
	named := func(key, tool, args string) string {
		return fmt.Sprintf("{\n  %q: %q,\n  \"arguments\": %s\n}", key, tool, args)
	}
	for name, c := range map[string]struct {
		text string
		want []string
	}{
		"a list":                          {"[\n" + named("tool", "air_adjust", warm) + "\n]", []string{"air_adjust " + warm}},
		"a sentence, then two in fences":  {"Turning it off and to 22 degrees.  \n\n```json\n" + named("name", "air_switch", on) + "\n```\n```json\n" + named("name", "air_adjust", warm) + "\n```", []string{"air_switch " + on, "air_adjust " + warm}},
		"a sentence, then a list fenced":  {"It is now set.\n\n```json\n[" + named("name", "air_adjust", warm) + "," + named("name", "air_switch", on) + "]\n```", []string{"air_adjust " + warm, "air_switch " + on}},
		"under calls, fenced":             {"```json\n{\"calls\": [" + named("name", "air_switch", on) + "]}\n```", []string{"air_switch " + on}},
		"under function_calls":            {"{\"function_calls\": [" + named("name", "air_switch", on) + "]}", []string{"air_switch " + on}},
		"CONTROL: the call as it must be": {"call air_switch " + on, []string{"air_switch " + on}},
	} {
		m, out, requests, called, logged := writingMind(t, c.text, "Done.")
		said, wordless := turnOf(t, m, out)
		if said != "Done.|" || wordless || fmt.Sprint(*called) != fmt.Sprint(c.want) || len(*requests) != 2 {
			t.Errorf("%s: said %q (%v), called %v after %d requests", name, said, wordless, *called, len(*requests))
			continue
		}
		if strings.Contains((*requests)[1], "```") || strings.Contains((*requests)[1], "now set") || strings.Contains((*requests)[1], "Turning it") {
			t.Errorf("%s: the text stayed in the conversation: %s", name, (*requests)[1])
		}
		control := strings.HasPrefix(c.text, "call ")
		if want := strings.Fields(c.want[0])[0] + " true"; control && len(*logged) != 0 || !control && fmt.Sprint(*logged) != "["+want+"]" {
			t.Errorf("%s: logged %v", name, *logged)
		}
	}
}

// What cannot be taken is asked for once in a turn, with one line for that request alone; written again, nothing is said or
// kept, and the host has its words.
func TestAWrittenCallThatCannotBeTakenIsAskedForOnce(t *testing.T) {
	const good = `air_switch {"act":"request","evidence":"on","on":true,"said_to":"you","what":"heat"}`
	for name, c := range map[string]struct{ text, tool, line string }{
		"the arguments alone":       {`{"act":"request","evidence":"front","on":true,"said_to":"you","what":"front"}`, "", "You wrote a call as text"}, // no tool is guessed
		"alone, and two tools' own": {`{"act":"request","said_to":"you","evidence":"x"}`, "", "You wrote a call as text"},
		"one is missing":            {`[{"tool":"air_adjust","arguments":{"act":"request","celsius":22,"said_to":"you","evidence":"x","zone":"driver"}}]`, "air_adjust", "the call of air_adjust"},
		"one it does not have":      {`[{"tool":"go_to","arguments":{"act":"request","said_to":"you","evidence":"x","colour":"red"}}]`, "go_to", "the call of go_to"},
		"one of another type":       {`[{"tool":"go_to","arguments":{"act":"request","said_to":"you","evidence":"x","place":7}}]`, "go_to", "the call of go_to"},
		"no tool of hers":           {`[{"tool":"roof_open","arguments":{}}]`, "roof_open", "the call of roof_open"},
		"broken off":                {"```json\n{\"name\": \"go_to\", \"arguments\": {\"act\": \"requ", "go_to", "the call of go_to"},
		"one good, one cut short":   {"```json\n{\"name\":\"go_to\",\"arguments\":{\"act\":\"request\",\"said_to\":\"you\",\"evidence\":\"x\"}}\n```\n```json\n{\"name\": \"air_s", "go_to", "the call of go_to"},
		"one good, one not":         {"```json\n{\"name\":\"go_to\",\"arguments\":{\"act\":\"request\",\"said_to\":\"you\",\"evidence\":\"x\"}}\n```\n```json\n{\"name\":\"air_switch\",\"arguments\":{}}\n```", "go_to", "the call of go_to"},
	} {
		m, out, requests, called, logged := writingMind(t, c.text, "call "+good, "Done.")
		said, wordless := turnOf(t, m, out)
		if said != "Done.|" || wordless || len(*called) != 1 || len(*requests) != 3 || !strings.Contains((*requests)[1], c.line) || strings.Contains((*requests)[2], "as text") {
			t.Errorf("%s: said %q (%v), called %v, requests %v", name, said, wordless, *called, *requests)
		}
		if fmt.Sprint(*logged) != "["+c.tool+" false]" {
			t.Errorf("%s: logged %v", name, *logged)
		}

		m, out, requests, called, _ = writingMind(t, c.text, c.text, "Hello.")
		if said, wordless = turnOf(t, m, out); said != "" || !wordless || len(*called) != 0 || len(*requests) != 2 {
			t.Errorf("%s, twice: said %q (%v), called %v after %d requests", name, said, wordless, *called, len(*requests))
		}
		if said, _ = turnOf(t, m, out); said != "Hello.|" || strings.Contains((*requests)[2], "arguments") || strings.Contains((*requests)[2], `\"evidence`) {
			t.Errorf("%s: the next turn: said %q, asked with %s", name, said, (*requests)[2])
		}
	}
}

// Asked again, it answers in words: they are hers, and said.
func TestAWrittenCallAnsweredInWordsWhenAsked(t *testing.T) {
	m, out, _, called, _ := writingMind(t, `[{"tool":"air_switch","arguments":{}}]`, "Which one do you mean?")
	if said, wordless := turnOf(t, m, out); said != "Which one do you mean?|" || wordless || len(*called) != 0 {
		t.Errorf("said %q (%v), called %v", said, wordless, *called)
	}
}

// A call taken from the text with a value outside its choices is asked again as any call is; and that answer may be a
// written one too.
func TestAWrittenCallsValueIsHeldToItsChoices(t *testing.T) {
	one := func(act string) string {
		return `[{"tool":"go_to","arguments":{"act":"` + act + `","said_to":"you","evidence":"x","place":"home"}}]`
	}
	m, out, requests, called, logged := writingMind(t, one("drive"), one("request"), "Off we go.")
	if said, _ := turnOf(t, m, out); said != "Off we go.|" || len(*called) != 1 || !strings.Contains((*called)[0], `"act":"request"`) || len(*requests) != 3 || len(*logged) != 2 {
		t.Errorf("said %q, called %v after %d requests, logged %v", said, *called, len(*requests), *logged)
	}
}

// A reply that is JSON alone, a fence alone, a tagged call or one parenthesis is never said, whatever it holds.
func TestWhatIsWrittenForAMachineIsNeverSaid(t *testing.T) {
	const call = `{"name":"go_to","arguments":{"act":"request","said_to":"you","evidence":"x","place":"home"}}`
	for _, s := range []string{
		`{"title": "Shopping", "items": ["milk"]}`, `{"what": "milk"}`, "[]", "```\nmake air_switch\n```",
		"<tool_call>roof_open</tool_call>", "<|channel|>analysis<|message|>So the radio is on.",
	} {
		m, out, requests, called, _ := writingMind(t, s, "Which one?")
		if said, _ := turnOf(t, m, out); said != "Which one?|" || len(*called) != 0 || len(*requests) != 2 {
			t.Errorf("%q: said %q, called %v, %d requests", s, said, *called, len(*requests))
		}
	}
	for _, s := range []string{"(quiet)", "(The narration (briefly) speaks for itself.)."} {
		m, out, requests, _, _ := writingMind(t, s)
		if said, wordless := turnOf(t, m, out); said != "" || wordless || len(*requests) != 1 {
			t.Errorf("%q: said %q (%v), %d requests", s, said, wordless, len(*requests))
		}
	}
	for _, s := range []string{"<tool_call>" + call + "</tool_call>", `<function=go_to>{"act":"request","said_to":"you","evidence":"x"}</function>`} {
		m, out, _, called, _ := writingMind(t, s, "Done.")
		if said, _ := turnOf(t, m, out); said != "Done.|" || len(*called) != 1 {
			t.Errorf("%q: said %q, called %v", s, said, *called)
		}
	}
	m, out, _, _, _ := writingMind(t, "<think>hm</think>Twenty two degrees.")
	if said, _ := turnOf(t, m, out); said != "Twenty two degrees.|" {
		t.Errorf("after a think block: %q", said)
	}
}

// CONTROL: what is only an answer is said as it is, and nothing is called, asked or logged.
func TestAnAnswerIsNoWrittenCall(t *testing.T) {
	for _, s := range []string{
		"I can use air_switch for that, if you like.",
		`You said "air_adjust": that is a tool of mine, and its arguments are what and zone.`,
		`The note says {"name": "go_to"}, whatever that means.`,
		"{laughs} That was a good one.",
		"[sighs] All right, 22 degrees.",
		"Here it is:\n```\nmake air_switch\n```",
		"Here it is:\n```json\n{\"name\": \"go_to\", \"price\": 3}\n```",
	} {
		m, out, requests, called, logged := writingMind(t, s)
		if said, wordless := turnOf(t, m, out); said != s+"|" || wordless || len(*called) != 0 || len(*requests) != 1 || len(*logged) != 0 {
			t.Errorf("%q: said %q (%v), called %v, %d requests, logged %v", s, said, wordless, *called, len(*requests), *logged)
		}
	}
}
