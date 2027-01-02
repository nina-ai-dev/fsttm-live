package live

import (
	"context"
	"strings"
	"testing"
)

// The two beginnings that were given as the answer on 2 January 2027, and other forms of the same.
var thoughts = []string{
	"We need to parse the user request. The user says: \"Call Ada Example.\" The user presumably wants to call the Ada example?",
	"We need to respond with a brief, plain sentence or two. The user didn't ask anything specific. They gave system info.",
	"User asks for the next station. We call the tool.",
	"<|channel|>analysis<|message|>So the radio is on.",
	"Okay. The user wants the fan lower, so hvac_fan.",
}

func TestThinkingIsKnownByTheModelsProfile(t *testing.T) {
	for _, s := range thoughts {
		if strings.HasPrefix(s, "<|") { // a channel mark, every model's (machineShape)
			continue
		}
		if !profileThinking("openai/gpt-oss:20b", s) {
			t.Errorf("taken as an answer: %q", s)
		}
		if profileThinking("another-model", s) {
			t.Errorf("one model's fault laid on another: %q", s)
		}
	}
	for _, s := range []string{
		"The fan is at 40 percent.", "We need to charge before Lindenau: 12 percent is left.", "I need to know which Anna: at home or at work?",
		"The user manual says to check the coolant when the engine is cold.", "On page four the user said it was too loud.",
		"Anna wrote that the user wants a refund.", "They said the garage closes at six.", "We should answer Anna's message when we stop.", "",
	} {
		if profileThinking("gpt-oss:20b", s) {
			t.Errorf("taken as thinking: %q", s)
		}
	}
}

// An ordinary answer with "the user said" in it is said.
func TestAnAnswerThatSpeaksOfTheUserIsSaid(t *testing.T) {
	const s = "Your message from Anna reads: the user said the gate is open."
	m, out, requests, _, _ := writingMind(t, s)
	m.Model = "gpt-oss:20b"
	if said, _ := turnOf(t, m, out); said != s+"|" || len(*requests) != 1 {
		t.Errorf("said %q after %d requests", said, len(*requests))
	}
}

func TestThinkingIsNeverSaid(t *testing.T) {
	const call = `call go_to {"act":"request","evidence":"please","place":"Lindenau","said_to":"you"}`
	for name, c := range map[string]struct {
		answers  []string
		said     string
		wordless bool
		called   int
	}{
		"asked again, it answers":        {[]string{thoughts[0], "Which Ada?"}, "Which Ada?|", false, 0},
		"asked again, it makes the call": {[]string{thoughts[1], call, "We are going."}, "We are going.|", false, 1},
		"it thinks aloud twice":          {[]string{thoughts[0], thoughts[1]}, "", true, 0},
		"first as a call, then thinking": {[]string{`{"tool":"nothing","arguments":{"x":1}}`, thoughts[1]}, "", true, 0},
		"an answer stays what it was":    {[]string{"The road is clear."}, "The road is clear.|", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			m, out, requests, called, _ := writingMind(t, c.answers...)
			m.Model = "gpt-oss:20b"
			said, wordless := turnOf(t, m, out)
			if said != c.said || wordless != c.wordless || len(*called) != c.called {
				t.Errorf("said %q wordless %v called %v", said, wordless, *called)
			}
			for _, r := range *requests {
				if strings.Contains(r, "parse the user request") || strings.Contains(r, "brief, plain sentence") {
					t.Error("her thinking is in what the model is given")
				}
			}
			for _, h := range m.history {
				if s, _ := h["content"].(string); profileThinking(m.Model, s) {
					t.Errorf("kept: %q", s)
				}
			}
		})
	}
}

// The result of a tool, repeated as the answer, is never said, shown or kept: the model is asked once more, and told what it
// was. CONTROL: an answer with a brace or a quote in it is an answer.
func TestAToolsResultIsNeverSaid(t *testing.T) {
	const call = `call go_to {"act":"request","evidence":"please","place":"Lindenau","said_to":"you"}`
	const result = `Done: end function (way): {"reason":"OK","state":{"phase":"BROWSING","say":"Guidance has stopped."}}`
	for name, c := range map[string]struct {
		answers  []string
		said     string
		wordless bool
	}{
		"asked again, it says it":      {[]string{call, result, "Guidance has stopped."}, "Guidance has stopped.|", false},
		"twice":                        {[]string{call, result, result}, "", true},
		"CONTROL: a record of its own": {[]string{call, `The sign says {"open": "nine"}.`}, `The sign says {"open": "nine"}.|`, false},
	} {
		t.Run(name, func(t *testing.T) {
			m, out, requests, called, _ := writingMind(t, c.answers...)
			m.Funcs["go_to"] = func(context.Context, map[string]any) map[string]any {
				*called = append(*called, "go_to")
				return map[string]any{"status": "done", "text": result}
			}
			said, wordless := turnOf(t, m, out)
			if said != c.said || wordless != c.wordless || len(*called) != 1 {
				t.Errorf("said %q wordless %v called %v", said, wordless, *called)
			}
			for _, h := range m.history {
				if s, _ := h["content"].(string); h["role"] == "assistant" && strings.Contains(s, "BROWSING") {
					t.Errorf("kept: %q", s)
				}
			}
			if name == "twice" && !strings.Contains((*requests)[2], "a tool's result") {
				t.Error("the model is not told what it did")
			}
		})
	}
}
