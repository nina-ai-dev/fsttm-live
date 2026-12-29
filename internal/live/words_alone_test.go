package live

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

func saidOf(s string) string {
	b, _ := json.Marshal(s)
	return `{"choices":[{"message":{"role":"assistant","content":` + string(b) + `}}]}`
}

// allSaid: everything the turn said to the person, until it is done.
func allSaid(t *testing.T, out chan MindEvent) (said []string) {
	t.Helper()
	for {
		select {
		case e := <-out:
			if e.Kind == MindSaid {
				said = append(said, e.Text)
			}
			if e.Kind == MindDone {
				return said
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the turn did not end")
		}
	}
}

// hosted: the mind's host asked at each round's end in words: line for an answer that is one of held, none otherwise.
func hosted(m *TextMind, line string, held ...string) (asked *[]string, words *[]string) {
	var mu sync.Mutex
	asked, words = &[]string{}, &[]string{}
	m.Closing = func(ctx context.Context, said string) string {
		mu.Lock()
		defer mu.Unlock()
		*asked, *words = append(*asked, said), append(*words, ToolTurnWords(ctx))
		for _, h := range held {
			if h == said {
				return line
			}
		}
		return ""
	}
	return asked, words
}

const hostLine = "No tool has been called in this turn. The person's words name move."

// A round that ends in words and no call, in a turn that has had none: the host is asked, with the person's words;
// with its line the answer is neither said nor kept, the same place is asked again with the line for that round only,
// and the call made then goes its way. CONTROL: a host with no line: the answer is said, and the model asked once.
func TestTheTextMindAsksAgainWhenItsHostHasALine(t *testing.T) {
	m, requests, called, _, out := enumMind(t, saidOf("It moves."), callOf("up"), saidOK)
	asked, words := hosted(m, hostLine, "It moves.")
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "raise it"), "raise it"); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "moved" {
		t.Fatalf("said %q", said)
	}
	if len(*called) != 1 || (*called)[0]["kind"] != "up" {
		t.Fatalf("the tool got %v", *called)
	}
	if len(*asked) != 1 || (*asked)[0] != "It moves." || (*words)[0] != "raise it" {
		t.Fatalf("the host was asked %q with %q", *asked, *words)
	}
	if len(*requests) != 3 || strings.Contains((*requests)[0], hostLine) || !strings.Contains((*requests)[1], hostLine) ||
		strings.Contains((*requests)[2], hostLine) || strings.Contains((*requests)[1]+(*requests)[2], "It moves.") {
		t.Fatalf("requests %q", *requests)
	}
	m, requests, called, _, out = enumMind(t, saidOf("It moves."), callOf("up"), saidOK)
	asked, _ = hosted(m, hostLine)
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "raise it"), "raise it"); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "It moves." || len(*requests) != 1 || len(*called) != 0 || len(*asked) != 1 {
		t.Fatalf("CONTROL: said %q after %d requests, the tool got %v, the host asked %d times", said, len(*requests), *called, len(*asked))
	}
}

// A true answer asked again costs one round and comes out as the model gives it then: said once, kept once. And the
// host is asked once in a turn: the second answer is said though the host would hold it too.
func TestATrueAnswerAskedAgainIsSaid(t *testing.T) {
	m, requests, called, _, out := enumMind(t, saidOf("It is down."), saidOf("It is down, as before."))
	asked, _ := hosted(m, hostLine, "It is down.", "It is down, as before.")
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "is it up"), "is it up"); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "It is down, as before." || len(*requests) != 2 || len(*called) != 0 || len(*asked) != 1 {
		t.Fatalf("said %q after %d requests, the tool got %v, the host asked %d times", said, len(*requests), *called, len(*asked))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h, _ := json.Marshal(m.history); len(m.history) != 2 || strings.Contains(string(h), hostLine) || !strings.Contains(string(h), "as before") {
		t.Fatalf("kept %s", h)
	}
}

// A turn that has had a call is not asked about: what the model says after its tool answered is said.
func TestTheHostIsNotAskedAfterACall(t *testing.T) {
	m, requests, called, _, out := enumMind(t, callOf("up"), saidOf("It moves."))
	asked, _ := hosted(m, hostLine, "It moves.")
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "raise it"), "raise it"); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "It moves." || len(*requests) != 2 || len(*called) != 1 || len(*asked) != 0 {
		t.Fatalf("said %q after %d requests, the tool got %v, the host asked %d times", said, len(*requests), *called, len(*asked))
	}
}

// screenMind: enumMind with the car's screen_show in place of its tool, declared as her dialogue gate declares it.
func screenMind(t *testing.T, answers ...string) (*TextMind, *[]string, *[]map[string]any, chan MindEvent, *[]string) {
	m, requests, called, _, out := enumMind(t, answers...)
	text := map[string]any{"type": "string"}
	m.Tools = []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "screen_show", ParametersJsonSchema: map[string]any{
		"type": "object", "properties": map[string]any{"app": text, "act": text, "evidence": text, "said_to": text, "also": map[string]any{"type": "array"}}}}}}}
	m.Funcs = map[string]ToolFunc{"screen_show": m.Funcs["move"]}
	var mu sync.Mutex
	rows := &[]string{}
	m.Log = func(k string, f map[string]any) {
		b, _ := json.Marshal(f)
		mu.Lock()
		*rows = append(*rows, k+" "+string(b))
		mu.Unlock()
	}
	return m, requests, called, out, rows
}

// The car's SITL, 2026-12-29, as it came: "Open Android Auto." answered with the call's arguments written out and
// "Android Auto is now on the screen.", no call, the screen on Home.
const writtenAnswer = `{"act":"Open","evidence":"Open Android Auto.","app":"android-auto","said_to":"you"}Android Auto is now on the screen.`

const showCall = `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"screen_show","arguments":"{\"app\":\"android-auto\"}"}}]}}]}`

// An answer with a call written as text never reaches the person, with a host or without one: it is neither said nor
// kept, and the model is asked again with one line; the call made then goes its way. Written again, it is not said
// either, the model is not asked a third time, and she says that she cannot think.
func TestACallWrittenAsTextNeverReachesThePerson(t *testing.T) {
	m, requests, called, out, rows := screenMind(t, saidOf(writtenAnswer), showCall, saidOf("It is on the screen."))
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "Open Android Auto."), "Open Android Auto."); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "It is on the screen." {
		t.Fatalf("said %q", said)
	}
	if len(*called) != 1 || (*called)[0]["app"] != "android-auto" {
		t.Fatalf("the tool got %v", *called)
	}
	if len(*requests) != 3 || !strings.Contains((*requests)[1], WrittenCall) || strings.Contains((*requests)[2], WrittenCall) ||
		strings.Contains((*requests)[1]+(*requests)[2], "is now on the screen") {
		t.Fatalf("requests %q", *requests)
	}
	// the row: that it happened, and no word of the person's or of the answer
	if j := strings.Join(*rows, ";"); !strings.Contains(j, `mind_words_alone {"asked_again":1,"host":false,"turn":1,"written":true}`) {
		t.Fatalf("logged %v", *rows)
	}

	for _, again := range []string{writtenAnswer, `I'll do that: {"name":"screen_show","arguments":{"app":"android-auto"}}`, `screen_show({"app": "android-auto"})`} {
		m, requests, called, out, rows = screenMind(t, saidOf(writtenAnswer), saidOf(again), saidOf("never asked for"))
		if _, err := m.Turn(WithToolTurnWords(context.Background(), "Open Android Auto."), "Open Android Auto."); err != nil {
			t.Fatal(err)
		}
		if said := allSaid(t, out); len(said) != 1 || said[0] != CannotThink || len(*requests) != 2 || len(*called) != 0 {
			t.Fatalf("written again as %q: said %q after %d requests, the tool got %v", again, said, len(*requests), *called)
		}
		m.mu.Lock()
		h, _ := json.Marshal(m.history)
		m.mu.Unlock()
		if strings.Contains(string(h), "android-auto") || !strings.Contains(strings.Join(*rows, ";"), `mind_call_written {"dropped":true,"turn":1}`) {
			t.Fatalf("kept %s, logged %v", h, *rows)
		}
	}
}

// CONTROL: braces that are no call of a tool of hers are speech, and an answer in plain words is said as it is.
func TestBracesThatAreNoCallAreSaid(t *testing.T) {
	for _, plain := range []string{"Android Auto is on the screen.", "Use {curly} braces for that.", `{"mood":"fine"} is how I would write it.`,
		`A set like {1, 2} has two members.`, `{}`, `{"app":"android-auto","volume":3}`} {
		m, requests, called, out, rows := screenMind(t, saidOf(plain), saidOf("never asked for"))
		if _, err := m.Turn(WithToolTurnWords(context.Background(), "Tell me."), "Tell me."); err != nil {
			t.Fatal(err)
		}
		if said := allSaid(t, out); len(said) != 1 || said[0] != plain || len(*requests) != 1 || len(*called) != 0 || strings.Contains(strings.Join(*rows, ";"), "mind_words_alone") {
			t.Errorf("%q: said %q after %d requests, logged %v", plain, said, len(*requests), *rows)
		}
	}
}

// The host's line and the mind's own come together, in one ask.
func TestAWrittenCallAndTheHostsLineAreOneAsk(t *testing.T) {
	m, requests, called, out, rows := screenMind(t, saidOf(writtenAnswer), showCall, saidOf("It is on the screen."))
	hosted(m, hostLine, writtenAnswer)
	if _, err := m.Turn(WithToolTurnWords(context.Background(), "Open Android Auto."), "Open Android Auto."); err != nil {
		t.Fatal(err)
	}
	if said := allSaid(t, out); len(said) != 1 || said[0] != "It is on the screen." || len(*requests) != 3 || len(*called) != 1 ||
		!strings.Contains((*requests)[1], hostLine) || !strings.Contains((*requests)[1], WrittenCall) {
		t.Fatalf("said %q after %d requests, the tool got %v", said, len(*requests), *called)
	}
	if j := strings.Join(*rows, ";"); !strings.Contains(j, `mind_words_alone {"asked_again":1,"host":true,"turn":1,"written":true}`) || strings.Contains(j, hostLine) {
		t.Fatalf("logged %v", *rows)
	}
}
