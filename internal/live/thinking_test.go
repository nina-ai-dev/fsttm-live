package live

import (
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

func TestThinkingIsKnownFromAnAnswer(t *testing.T) {
	for _, s := range thoughts {
		if !thinking(s) {
			t.Errorf("taken as an answer: %q", s)
		}
	}
	for _, s := range []string{
		"The fan is at 40 percent.", "We need to charge before Lindenau: 12 percent is left.", "I need to know which Anna: at home or at work?",
		"The user manual says to check the coolant when the engine is cold.", "They said the garage closes at six.", "I can call Anna now, if you like.",
		"We should answer Anna's message when we stop.", "You asked for jazz; it starts now.", "",
	} {
		if thinking(s) {
			t.Errorf("taken as thinking: %q", s)
		}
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
				if s, _ := h["content"].(string); thinking(s) {
					t.Errorf("kept: %q", s)
				}
			}
		})
	}
}
