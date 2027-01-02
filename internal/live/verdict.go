package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// ONE VERDICT. Whatever a text mind's reply is, it goes through judge, which says one of four things: say it, make its
// calls, ask the model once more, or nothing. A turn has one "again" (answer) and "nothing" has one ending (run).
//
// What is not for a person is known by its structure: a reply that is JSON alone, a fence alone, a tagged call or one
// parenthesis is never said. It is a call only where it names a tool she has and its arguments hold by that tool's
// schema. Reasoning is told by the server's own channel; what one model lets slip into its text besides is in that
// model's profile (profile.go). This is the text mind's alone: Gemini's Live voice speaks itself.

// Reason: why a reply is not taken as it came.
type Reason string

const (
	reasonQuiet       Reason = "quiet"        // nothing, or one parenthesis: nothing was meant to be said
	reasonWrittenCall Reason = "written_call" // a call, or data, written as text
	reasonThinking    Reason = "thinking"     // what the model thought, given as its answer
	reasonRecord      Reason = "record"       // a tool's result given back as the answer
	reasonEnum        Reason = "enum"         // a value outside its declared choices
	reasonBrokenCall  Reason = "broken_call"  // the server could not read the call its model wrote
)

type verdictKind int

const (
	verdictSay verdictKind = iota
	verdictCall
	verdictAgain
	verdictNothing
)

// verdict: what a reply is. reply is what the history keeps (say, call, and a quiet nothing); told is what the model is
// told when it is asked again (verdictAgain; for reasonEnum, reply is the call as it stands).
type verdict struct {
	kind  verdictKind
	reply map[string]any
	why   Reason
	told  string
}

// declaredTool: of a tool's declaration, what a call is held against.
type declaredTool struct {
	Properties map[string]struct {
		Type any   `json:"type"`
		Enum []any `json:"enum"`
	} `json:"properties"`
	Required []string `json:"required"`
}

func (m *TextMind) declaredTools() map[string]declaredTool {
	out := map[string]declaredTool{}
	for _, t := range m.tools() {
		f, _ := t["function"].(map[string]any)
		name, _ := f["name"].(string)
		var d declaredTool
		if b, err := json.Marshal(f["parameters"]); err == nil && json.Unmarshal(b, &d) == nil && name != "" {
			out[name] = d
		}
	}
	return out
}

// fits: every argument is the tool's, of its type and one of its choices, and none that it needs is missing.
func (d declaredTool) fits(args map[string]any) bool {
	for _, k := range d.Required {
		if args[k] == nil {
			return false
		}
	}
	for k, v := range args {
		p, has := d.Properties[k]
		if !has {
			return false
		}
		if v == nil {
			continue
		}
		if len(p.Enum) > 0 && !slices.ContainsFunc(p.Enum, func(e any) bool { return fmt.Sprint(e) == fmt.Sprint(v) }) {
			return false
		}
		ok := true
		switch p.Type {
		case "string":
			_, ok = v.(string)
		case "boolean":
			_, ok = v.(bool)
		case "integer":
			n, is := v.(float64)
			ok = is && n == float64(int64(n))
		case "number":
			_, ok = v.(float64)
		case "array":
			_, ok = v.([]any)
		case "object":
			_, ok = v.(map[string]any)
		}
		if !ok {
			return false
		}
	}
	return true
}

// judge: the verdict on a reply of model's, or on err, the server's word that it could not read the model's call. msgs:
// what the model was given.
func (m *TextMind) judge(msgs []map[string]any, reply map[string]any, model string, err error) verdict {
	if errors.Is(err, errBrokenCall) {
		return verdict{kind: verdictAgain, why: reasonBrokenCall, told: "Your call came broken, and nothing was done. Make the call again."}
	}
	text, _ := reply["content"].(string)
	if calls, _ := reply["tool_calls"].([]any); len(calls) > 0 {
		// the calls are as good as any; what stands beside them and is not for a person is kept from the history
		if why := m.unsayable(msgs, text, model); why != "" {
			m.note("mind_"+string(why)+"_said", map[string]any{"with_call": true})
			reply = map[string]any{"role": "assistant", "content": "", "tool_calls": calls}
		}
		return m.calls(reply)
	}
	text = answerOf(text)
	if text == "" || oneParenthesis(text) {
		return verdict{kind: verdictNothing, why: reasonQuiet, reply: reply}
	}
	pieces, shaped, marked := machineShape(text)
	tool, calls, isCall := m.callsIn(pieces)
	switch {
	case calls != nil:
		m.note("mind_written_call", map[string]any{"tool": tool, "taken": true})
		m.mu.Lock()
		m.writtenN++
		n := m.writtenN
		m.mu.Unlock()
		for i, c := range calls {
			c.(map[string]any)["id"] = fmt.Sprintf("written_%d_%d", n, i)
		}
		return m.calls(map[string]any{"role": "assistant", "content": "", "tool_calls": calls})
	case marked: // a reasoning mark that no channel took
		m.note("mind_thinking_said", map[string]any{"with_call": false})
		return thought()
	case isCall || shaped:
		m.note("mind_written_call", map[string]any{"tool": tool, "taken": false})
		of := "a call"
		if tool != "" {
			of = "the call of " + tool
		}
		return verdict{kind: verdictAgain, why: reasonWrittenCall, told: "You wrote " + of +
			" as text, and nothing was done. Make the call itself, or say in plain words what the person is to hear."}
	}
	switch why := m.unsayable(msgs, text, model); why {
	case reasonThinking:
		m.note("mind_thinking_said", map[string]any{"with_call": false})
		return thought()
	case reasonRecord:
		m.note("mind_record_said", map[string]any{"with_call": false})
		return verdict{kind: verdictAgain, why: why,
			told: "That was a tool's result, and nobody heard it. Say in a few plain words what it means for the person."}
	}
	return verdict{kind: verdictSay, reply: map[string]any{"role": "assistant", "content": text}}
}

func thought() verdict {
	return verdict{kind: verdictAgain, why: reasonThinking,
		told: "That was your thinking, and nobody heard it. Call the tool that the person's words ask for, or say only the words the person is to hear."}
}

// unsayable: why the text is nothing to say to a person; "" it is an answer.
func (m *TextMind) unsayable(msgs []map[string]any, text, model string) Reason {
	if profileThinking(model, text) {
		return reasonThinking
	}
	if repeats(msgs, text) {
		return reasonRecord
	}
	return ""
}

// calls: a reply with calls: theirs to make, or, a value outside its choices, asked again.
func (m *TextMind) calls(reply map[string]any) verdict {
	slips := m.enumSlips(reply)
	if len(slips) == 0 {
		return verdict{kind: verdictCall, reply: reply}
	}
	var lines []string
	for _, sl := range slips {
		lines = append(lines, sl.line())
		m.note("mind_enum_slip", map[string]any{"tool": sl.tool, "field": sl.field, "asked_again": 1})
	}
	return verdict{kind: verdictAgain, why: reasonEnum, reply: reply, told: strings.Join(lines, "\n")}
}

// note: a row of her log; no words in it.
func (m *TextMind) note(ev string, f map[string]any) {
	if m.Log != nil {
		m.Log(ev, f)
	}
}

// answer: one place of the conversation, asked of the model, and once more in a turn where its reply asks for it
// (asked: it was). It gives a say, a call or a nothing; err: the model could not be reached or refused.
func (m *TextMind) answer(ctx context.Context, msgs []map[string]any, asked *bool) (verdict, error) {
	reply, model, err := m.chat(ctx, msgs)
	if err != nil && !errors.Is(err, errBrokenCall) {
		return verdict{}, err
	}
	v := m.judge(msgs, reply, model, err)
	if v.kind != verdictAgain {
		return v, nil
	}
	if *asked {
		return spent(v), nil
	}
	*asked = true
	more := msgs[:len(msgs):len(msgs)]
	more = append(more, map[string]any{"role": "system", "content": v.told})
	reply, model, err = m.chat(ctx, more)
	if err != nil && !errors.Is(err, errBrokenCall) {
		return verdict{}, err
	}
	w := m.judge(msgs, reply, model, err)
	if v.why == reasonEnum && w.kind != verdictCall && w.why != reasonEnum {
		// asked again, it dropped the call and only spoke ("I've set a reminder…" with nothing set, SITL 2026-12-29):
		// the call goes on as it was, and the tool's own rules judge it
		m.note("mind_enum_dropped", map[string]any{"asked_again": 1})
		return spent(v), nil
	}
	if w.kind == verdictAgain {
		return spent(w), nil
	}
	return w, nil
}

// spent: the verdict where no "again" is left: a call with a wrong value goes on to the tool's own rules; all else is
// nothing.
func spent(v verdict) verdict {
	if v.why == reasonEnum {
		return verdict{kind: verdictCall, reply: v.reply}
	}
	return verdict{kind: verdictNothing, why: v.why}
}

// answerOf: the reply's text without what its channel marks say is reasoning: a think block that opens it, and all
// before the final channel.
func answerOf(text string) string {
	if _, after, ok := strings.Cut(text, "<|channel|>final<|message|>"); ok {
		text = after
		if i := strings.Index(text, "<|"); i >= 0 {
			text = text[:i]
		}
	}
	text = strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(text, "<think>"); ok {
		if _, after, closed := strings.Cut(rest, "</think>"); closed {
			text = strings.TrimSpace(after)
		}
	}
	return text
}

// oneParenthesis: the whole text is one parenthesis ("(quiet)"), a text model's way of saying nothing, which Gemini Live
// does not voice; said, it would be read out (2026-11-28).
func oneParenthesis(s string) bool {
	s = strings.TrimRight(s, ".! ")
	open, shut := '(', ')'
	if strings.HasPrefix(s, "（") {
		open, shut = '（', '）'
	}
	depth := 0
	for i, r := range s {
		switch r {
		case open:
			depth++
		case shut:
			depth--
		}
		if depth == 0 {
			return i > 0 && i+len(string(r)) == len(s) && r == shut
		}
	}
	return false
}

// machineShape: what of a reply may hold a call. shaped: the whole reply is written for a machine (JSON alone, a fence
// alone, a tagged call); marked: it opens with a mark of the model's reasoning. pieces: what a call would be read from.
func machineShape(text string) (pieces []string, shaped, marked bool) {
	switch {
	case strings.HasPrefix(text, "{") || strings.HasPrefix(text, "["):
		if jsonAlone(text) {
			return []string{text}, true, false
		}
	case len(text) > 1 && text[0] == '<' && (text[1] == '|' || text[1] == '/' || isLetter(text[1])) && strings.Contains(text, ">"):
		marked = strings.HasPrefix(text, "<|") || strings.HasPrefix(text, "<think")
		return []string{untagged(text)}, true, marked
	}
	parts := strings.Split(text, "```")
	if len(parts) == 1 {
		return nil, false, false
	}
	alone := true
	for i, p := range parts {
		if i%2 == 0 {
			alone = alone && strings.TrimSpace(p) == ""
			continue
		}
		pieces = append(pieces, strings.TrimSpace(strings.TrimPrefix(p, "json")))
	}
	return pieces, alone, false
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// jsonAlone: the text is objects and lists and nothing else, or begins as one of records and is broken.
func jsonAlone(text string) bool {
	head := strings.Join(strings.Fields(text[:min(len(text), 40)]), "")
	if strings.HasPrefix(head, `{"`) || strings.HasPrefix(head, `[{"`) {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(text))
	for {
		var v any
		if err := dec.Decode(&v); err == io.EOF {
			return true
		} else if err != nil {
			return false
		}
		switch v.(type) {
		case map[string]any, []any:
		default:
			return false
		}
	}
}

// untagged: the text without its tags; a <function=NAME> tag names the call whose arguments follow it.
func untagged(text string) string {
	var out strings.Builder
	name := ""
	for {
		i := strings.IndexByte(text, '<')
		if i < 0 {
			break
		}
		j := strings.IndexByte(text[i:], '>')
		if j < 0 {
			break
		}
		out.WriteString(text[:i])
		if n, ok := strings.CutPrefix(text[i+1:i+j], "function="); ok {
			name = n
		}
		text = text[i+j+1:]
	}
	out.WriteString(text)
	rest := strings.TrimSpace(out.String())
	if name != "" {
		n, _ := json.Marshal(name)
		if rest == "" {
			rest = "{}"
		}
		rest = `{"name":` + string(n) + `,"arguments":` + rest + `}`
	}
	return rest
}

// callsIn: the calls that the pieces are. isCall: they are meant as one; calls: as the server would have given them, nil
// where one cannot be taken (all of them or none: half of what was asked is not what was asked); tool: the first's name.
func (m *TextMind) callsIn(pieces []string) (tool string, calls []any, isCall bool) {
	if len(pieces) == 0 {
		return "", nil, false
	}
	tools := m.declaredTools()
	fit, unread := true, false
	add := func(name string, args map[string]any) {
		if !isCall {
			tool, isCall = name, true
		}
		d, known := tools[name]
		if !known || args == nil || !d.fits(args) {
			fit = false
			return
		}
		b, _ := json.Marshal(args)
		calls = append(calls, map[string]any{"type": "function", "function": map[string]any{"name": name, "arguments": string(b)}})
	}
	names := make([]string, 0, len(tools))
	for n := range tools {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, p := range pieces {
		var v any
		dec := json.NewDecoder(bytes.NewReader([]byte(p)))
		if err := dec.Decode(&v); err != nil || dec.More() {
			// one of her tools, quoted in JSON that cannot be read
			if i := slices.IndexFunc(names, func(n string) bool { return strings.Contains(p, `"`+n+`"`) }); i >= 0 && strings.Contains(p, `"arguments"`) {
				add(names[i], nil)
			}
			unread = unread || strings.HasPrefix(p, "{") || strings.HasPrefix(p, "[")
			continue
		}
		if one, ok := v.(map[string]any); ok {
			if all, several := severalIn(one); several {
				v = all
			} else {
				v = []any{one}
			}
		}
		all, _ := v.([]any)
		if len(all) == 0 || slices.ContainsFunc(all, func(x any) bool { _, _, named := namedCall(x); return !named }) {
			continue
		}
		for _, x := range all {
			name, args, _ := namedCall(x)
			add(name, args)
		}
	}
	if !fit || unread {
		calls = nil
	}
	return tool, calls, isCall
}

// namedCall: {"name" or "tool": …, "arguments": …}. args nil: they are no object.
func namedCall(x any) (name string, args map[string]any, ok bool) {
	one, _ := x.(map[string]any)
	a, has := one["arguments"]
	if name, ok = one["name"].(string); !ok {
		name, ok = one["tool"].(string)
	}
	args, _ = a.(map[string]any)
	return name, args, ok && has && name != ""
}

// severalIn: the calls that an object holds as a list.
func severalIn(one map[string]any) ([]any, bool) {
	for _, k := range []string{"calls", "function_calls", "tool_calls"} {
		if all, is := one[k].([]any); is {
			return all, true
		}
	}
	return nil, false
}

// A TOOL'S RESULT GIVEN AS THE ANSWER. After "Stop the navigation." a model answered with the result it had been given,
// letter by letter ("Done: … (navigation): {"reason": …}", 2 January 2027). It is known by its record: one that stands in
// a result the model was given, for an answer may have a record of its own.

// recordAt: where the first `{"key":` of the text begins; -1: it has none.
func recordAt(text string) int {
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		rest, ok := strings.CutPrefix(strings.TrimLeft(text[i+1:], " \t\r\n"), `"`)
		if !ok {
			continue
		}
		key, after, ok := strings.Cut(rest, `"`)
		if ok && key != "" && !strings.ContainsAny(key, " \n{}") && strings.HasPrefix(strings.TrimLeft(after, " \t\r\n"), ":") {
			return i
		}
	}
	return -1
}

// repeats: the text has the beginning of a record that is in a tool's result among msgs.
func repeats(msgs []map[string]any, text string) bool {
	at := recordAt(text)
	if at < 0 {
		return false
	}
	begins := []rune(text[at:])
	begins = begins[:min(len(begins), 40)]
	for _, m := range msgs {
		if s, _ := m["content"].(string); m["role"] == "tool" && strings.Contains(strings.ReplaceAll(s, `\"`, `"`), string(begins)) {
			return true
		}
	}
	return false
}
