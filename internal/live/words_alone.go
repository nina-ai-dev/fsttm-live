package live

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// A round that ends in words and no call, in a turn that has had no call (the car's SITL, 2026-12-29: "It starts."
// with no radio; "Passenger window opened. Swiss Jazz is now playing." with neither; and a call written out as text
// in the answer, `{"act":"Open",…,"app":"android-auto"}Android Auto is now on the screen.`).
//
// A text mind's answer is whole before it is said, so it can be held while two things are asked of it. The host is
// asked (Closing): it knows the person's turn and her tools, and gives a line or none. And the answer is looked at
// for a call written as text, which is no reading of anyone's words: an object whose fields are one tool's declared
// parameters is not speech. With either, the answer is neither said nor kept (the model copies what it sees in its
// history), and the same place is asked again with the lines, for that round only, as for an enum slip. Once in a
// turn: what comes then is said, or is a call and goes its way. A call written as text again is not said.

// WrittenCall is the line for a model whose answer wrote a tool call out as text.
const WrittenCall = "Your answer wrote a tool call out as text: that calls nothing, and nothing was done. " +
	"Call the tool itself, or answer in plain words and say only what is so."

// spoken: the words of a reply that would be said ("": none, or it has calls).
func spoken(reply map[string]any) string {
	if calls, _ := reply["tool_calls"].([]any); len(calls) > 0 {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(reply["content"]))
	if s == "" || s == "<nil>" || stageDirection(s) {
		return ""
	}
	return s
}

// wordsAlone: the lines to ask the model again with, in place of saying this reply ("": it goes on as it is).
func (m *TextMind) wordsAlone(ctx context.Context, id int, reply map[string]any) string {
	s := spoken(reply)
	if s == "" {
		return ""
	}
	var lines []string
	host := false
	if m.Closing != nil {
		if line := strings.TrimSpace(m.Closing(ctx, s)); line != "" {
			lines, host = append(lines, line), true
		}
	}
	written := m.writtenCall(s) != ""
	if written {
		lines = append(lines, WrittenCall)
	}
	if len(lines) == 0 {
		return ""
	}
	if m.Log != nil { // no word of the answer or of the person's: the turn's own rows have them
		m.Log("mind_words_alone", map[string]any{"turn": id, "host": host, "written": written, "asked_again": 1})
	}
	return strings.Join(lines, "\n")
}

// callWritten: the reply would be said, and holds a tool call written as text.
func (m *TextMind) callWritten(reply map[string]any) bool {
	s := spoken(reply)
	return s != "" && m.writtenCall(s) != ""
}

// writtenCall: the tool whose call s holds written as text ("": none): a JSON object somewhere in it whose fields,
// one at least, are all declared parameters of one tool offered now, or that names such a tool beside its arguments
// (the shape a call has on the wire).
func (m *TextMind) writtenCall(s string) string {
	if !strings.Contains(s, "{") {
		return ""
	}
	params := map[string]map[string]bool{}
	var names []string
	for _, t := range m.tools() {
		f, _ := t["function"].(map[string]any)
		name, _ := f["name"].(string)
		if name == "" {
			continue
		}
		var decl struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		b, _ := json.Marshal(f["parameters"])
		_ = json.Unmarshal(b, &decl)
		params[name] = map[string]bool{}
		for k := range decl.Properties {
			params[name][k] = true
		}
		names = append(names, name)
	}
	for i := strings.IndexByte(s, '{'); i >= 0; {
		var obj map[string]any
		if json.NewDecoder(strings.NewReader(s[i:])).Decode(&obj) == nil && len(obj) > 0 {
			if name, _ := obj["name"].(string); params[name] != nil {
				if _, has := obj["arguments"]; has {
					return name
				}
				if _, has := obj["parameters"]; has {
					return name
				}
			}
			for _, name := range names {
				all := true
				for k := range obj {
					all = all && params[name][k]
				}
				if all {
					return name
				}
			}
		}
		next := strings.IndexByte(s[i+1:], '{')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return ""
}
