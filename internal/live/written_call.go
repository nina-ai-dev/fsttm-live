package live

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A CALL WRITTEN AS TEXT. A local model (gpt-oss:20b) now and then writes the call it means to make as its answer, in place
// of making it: 6 turns of 167 on 2 January 2027. Said, it would be JSON read aloud, and nothing done. Such a reply is never
// said, shown or kept: it is taken as the call where it is one of her tools with arguments that fit its declaration (and
// then judged as any call); else the model is asked once more in a turn; else the host's words for a silent mind
// (MindWordless).
//
// Only the forms that were seen are known here: a whole reply that is JSON, or JSON in ``` after a sentence, and in it
// {"name" or "tool": a tool, "arguments": {…}}, several in a list or under "calls", "function_calls" or "tool_calls"; and a whole reply that is the arguments
// alone. What a sentence before it says ("The fan is off.") was not so when it was written: it goes with it. This is the
// text mind's alone: Gemini's Live voice speaks itself, and there is no text to look at before it is heard.

// writtenCall: what a reply's text was. calls: as the server would have given them; nil: it cannot be taken.
type writtenCall struct {
	tool  string // the tool's name ("" the text has none)
	calls []any
}

var (
	fenced   = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)(?:```|\\z)")
	namedOne = regexp.MustCompile(`"(?:name|tool)"\s*:\s*"([^"]+)"`)
)

// declaredTool: of a tool's declaration, what a call is held against.
type declaredTool struct {
	Properties map[string]struct {
		Type any `json:"type"`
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

// fits: every argument is the tool's and of its type, and none that it needs is missing. A value outside its choices is
// asked again as in any call (enumSlips).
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
		ok := v == nil
		switch p.Type {
		case "string":
			_, is := v.(string)
			ok = ok || is
		case "boolean":
			_, is := v.(bool)
			ok = ok || is
		case "integer":
			n, is := v.(float64)
			ok = ok || is && n == float64(int64(n))
		case "number":
			_, is := v.(float64)
			ok = ok || is
		case "array":
			_, is := v.([]any)
			ok = ok || is
		case "object":
			_, is := v.(map[string]any)
			ok = ok || is
		default: // none said, or several
			ok = true
		}
		if !ok {
			return false
		}
	}
	return true
}

// written: the call or calls that a reply's text is; nil: it is an answer.
func (m *TextMind) written(reply map[string]any) *writtenCall {
	if calls, _ := reply["tool_calls"].([]any); len(calls) > 0 {
		return nil
	}
	text, _ := reply["content"].(string)
	text = strings.TrimSpace(text)
	whole := strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
	if !whole && !strings.Contains(text, "```") { // nearly every reply
		return nil
	}
	tools := m.declaredTools()
	pieces := []string{text}
	if !whole {
		pieces = nil
		for _, p := range fenced.FindAllStringSubmatch(text, -1) {
			pieces = append(pieces, strings.TrimSpace(p[1]))
		}
	}
	var w *writtenCall
	fit, unread := true, false
	add := func(tool string, args map[string]any) { // args nil: they cannot be taken
		if w == nil {
			w = &writtenCall{tool: tool}
		}
		d, known := tools[tool]
		if !known || args == nil || !d.fits(args) {
			fit = false
			return
		}
		b, _ := json.Marshal(args)
		w.calls = append(w.calls, map[string]any{"type": "function", "function": map[string]any{"name": tool, "arguments": string(b)}})
	}
	for _, p := range pieces {
		var v any
		dec := json.NewDecoder(bytes.NewReader([]byte(p)))
		if err := dec.Decode(&v); err != nil || dec.More() {
			if n := namedOne.FindStringSubmatch(p); n != nil && strings.Contains(p, `"arguments"`) {
				if _, known := tools[n[1]]; known { // one of her tools, and JSON that cannot be read
					add(n[1], nil)
				}
			}
			unread = unread || strings.HasPrefix(p, "{") || strings.HasPrefix(p, "[")
			continue
		}
		if one, ok := v.(map[string]any); ok {
			if all, several := severalIn(one); several {
				v = all
			} else if _, _, named := namedCall(one); !named {
				if t, is := argumentsAlone(tools, one); whole && is {
					add(t, nil)
				}
				continue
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
	if w != nil && (!fit || unread) {
		w.calls = nil // all of them or none: half of what was asked is not what was asked
	}
	return w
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

// argumentsAlone: an object that has the arguments of a tool of hers, two at least, and nothing else. tool: that one's name,
// where no other tool has them all ("" several have). It is not guessed: the model is asked.
func argumentsAlone(tools map[string]declaredTool, one map[string]any) (tool string, ok bool) {
	if len(one) < 2 {
		return "", false
	}
	n := 0
	for name, d := range tools {
		if func() bool {
			for k := range one {
				if _, has := d.Properties[k]; !has {
					return false
				}
			}
			return true
		}() {
			n, tool = n+1, name
		}
	}
	if n != 1 {
		tool = ""
	}
	return tool, n > 0
}

// calledIn: the reply with its written call made one. asked: whether the model was asked already in this turn. nil and no
// error: it wrote again what cannot be taken. Each written call is one row of her log: its tool, and no words.
func (m *TextMind) calledIn(ctx context.Context, msgs []map[string]any, reply map[string]any, asked *bool) (map[string]any, error) {
	for {
		w := m.written(reply)
		if w == nil {
			calls, _ := reply["tool_calls"].([]any)
			text, _ := reply["content"].(string)
			why, told := notForAPerson(msgs, text)
			if why == "" {
				return reply, nil
			}
			if m.Log != nil { // no words of it
				m.Log("mind_"+why+"_said", map[string]any{"with_call": len(calls) > 0})
			}
			if len(calls) > 0 { // the calls are as good as any; what stands beside them is kept from the history
				return map[string]any{"role": "assistant", "content": "", "tool_calls": calls}, nil
			}
			if *asked {
				return nil, nil
			}
			*asked = true
			var err error
			if reply, err = m.chat(ctx, append(msgs[:len(msgs):len(msgs)], map[string]any{"role": "system",
				"content": told})); err != nil {
				return nil, err
			}
			continue
		}
		if m.Log != nil {
			m.Log("mind_written_call", map[string]any{"tool": w.tool, "taken": w.calls != nil})
		}
		if w.calls != nil {
			m.mu.Lock()
			m.writtenN++
			n := m.writtenN
			m.mu.Unlock()
			for i, c := range w.calls {
				c.(map[string]any)["id"] = fmt.Sprintf("written_%d_%d", n, i)
			}
			return map[string]any{"role": "assistant", "content": "", "tool_calls": w.calls}, nil
		}
		if *asked {
			return nil, nil
		}
		*asked = true
		of := "a call"
		if w.tool != "" {
			of = "the call of " + w.tool
		}
		var err error
		reply, err = m.chat(ctx, append(msgs[:len(msgs):len(msgs)], map[string]any{"role": "system",
			"content": "You wrote " + of + " as text, and nothing was done. Make the call itself; do not write it."}))
		if err != nil {
			return nil, err
		}
	}
}
