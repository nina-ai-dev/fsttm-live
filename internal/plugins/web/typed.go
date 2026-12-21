//go:build grpc

// typed.go: her panel's JSON and panel.proto's typed messages, one model in two encodings. Her JSON is read into a
// message with protojson (fields by their json_name: her JSON's keys) after a projection of the few shapes protojson
// cannot take as they are (a list as a map's value, a tool's own values) and of what is not typed yet (HTTP only, listed
// in panel.proto). A typed request goes to her panel as JSON by toJSON, integers as integers.
package web

import (
	"encoding/json"
	"maps"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// reading: what a call answers (the keys a message lacks dropped: her panel may send more than is typed); the tests
// read with strict (none dropped: a key her panel sends that the message lacks fails them).
var reading, strict = protojson.UnmarshalOptions{DiscardUnknown: true}, protojson.UnmarshalOptions{}

func read(v any, m proto.Message) error { return readWith(reading, v, m) }

func readWith(o protojson.UnmarshalOptions, v any, m proto.Message) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return o.Unmarshal(b, m)
}

// strMap: a tool's own values, each a string or the JSON text of a value (panel.proto Guest.args, Stage.o).
func strMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		if s, ok := x.(string); ok {
			out[k] = s
		} else {
			b, _ := json.Marshal(x)
			out[k] = string(b)
		}
	}
	return out
}

// valMap: strMap undone (a request's): each string that is a value's JSON text (an object, a list, a number, true,
// false) as that value, any other as the string.
func valMap(m map[string]string) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, s := range m {
		var v any
		if json.Unmarshal([]byte(s), &v) == nil {
			if _, isStr := v.(string); !isStr && v != nil {
				out[k] = v
				continue
			}
		}
		out[k] = s
	}
	return out
}

// projPrefs: her prefs as Prefs reads them (bubble_points, the distance calibration, not typed yet).
func projPrefs(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	m = maps.Clone(m)
	delete(m, "bubble_points")
	return m
}

// projScreen: what her screens show, as Screen reads it (each guest's args, the stage's options: strMap).
func projScreen(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	m = maps.Clone(m)
	if gs, ok := m["guests"].(map[string]any); ok {
		out := make(map[string]any, len(gs))
		for k, g := range gs {
			if gm, ok := g.(map[string]any); ok {
				gm = maps.Clone(gm)
				if a, ok := gm["args"]; ok {
					gm["args"] = strMap(a)
				}
				out[k] = gm
			} else {
				out[k] = g
			}
		}
		m["guests"] = out
	}
	if st, ok := m["stg"].(map[string]any); ok {
		st = maps.Clone(st)
		if o, ok := st["o"]; ok {
			st["o"] = strMap(o)
		}
		m["stg"] = st
	}
	return m
}

// projState: her state as State reads it (choices' lists as Choices; of the facts, the typed: screen).
func projState(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	m = maps.Clone(m)
	m["prefs"] = projPrefs(m["prefs"])
	if cs, ok := m["choices"].(map[string]any); ok {
		out := make(map[string]any, len(cs))
		for k, l := range cs {
			out[k] = map[string]any{"values": l}
		}
		m["choices"] = out
	}
	facts := map[string]any{}
	if f, ok := m["facts"].(map[string]any); ok && f["screen"] != nil {
		facts["screen"] = projScreen(f["screen"])
	}
	m["facts"] = facts
	return m
}

// typedEvent: one of her events as an Event, when its kind is typed (else nil: HTTP only).
func typedEvent(e map[string]any) *panelv1.Event {
	body := maps.Clone(e)
	delete(body, "ev")
	delete(body, "t")
	switch e["ev"] {
	case "screen":
		x := &panelv1.Screen{}
		if read(projScreen(body), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Screen{Screen: x}}
		}
	case "prefs":
		x := &panelv1.Prefs{}
		if read(projPrefs(body["prefs"]), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Prefs{Prefs: x}}
		}
	case "turn":
		x := &panelv1.Turn{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Turn{Turn: x}}
		}
	case "reply_done":
		x := &panelv1.Reply{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_ReplyDone{ReplyDone: x}}
		}
	case "tool":
		if a, ok := body["args"]; ok {
			body["args"] = strMap(a)
		}
		x := &panelv1.Tool{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Tool{Tool: x}}
		}
	case "plugin": // a plugin's event: typed when it is its card ("ui_card", step 5)
		if e["event"] != "ui_card" {
			return nil
		}
		name, _ := e["plugin"].(string)
		delete(body, "plugin")
		delete(body, "event")
		x := &panelv1.Card{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_UiCard{UiCard: &panelv1.PluginCard{Plugin: name, Card: x}}}
		}
	case "explanation":
		x := &panelv1.Explanation{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Explanation{Explanation: x}}
		}
	}
	return nil
}

// toJSON: a typed request as the JSON her panel takes: the fields set, by their json_name; integers as JSON numbers
// (protojson would write an int64 as a string).
func toJSON(m protoreflect.Message) map[string]any {
	out := map[string]any{}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList():
			l, a := v.List(), make([]any, v.List().Len())
			for i := range a {
				a[i] = valueJSON(fd, l.Get(i))
			}
			out[fd.JSONName()] = a
		case fd.IsMap():
			mp := map[string]any{}
			v.Map().Range(func(k protoreflect.MapKey, x protoreflect.Value) bool {
				mp[k.String()] = valueJSON(fd.MapValue(), x)
				return true
			})
			out[fd.JSONName()] = mp
		default:
			out[fd.JSONName()] = valueJSON(fd, v)
		}
		return true
	})
	return out
}

func valueJSON(fd protoreflect.FieldDescriptor, v protoreflect.Value) any {
	if fd.Kind() == protoreflect.MessageKind {
		return toJSON(v.Message())
	}
	return v.Interface()
}

// screenBody: a screen write as her panel takes it: "" open as none, a stage with no "what" as none, the tool's own
// values back as values.
func screenBody(w *panelv1.ScreenWrite) map[string]any {
	b := toJSON(w.ProtoReflect())
	if w.OpenGuest != nil && w.GetOpenGuest() == "" {
		b["openGuest"] = nil
	}
	if w.Stg != nil {
		if w.Stg.GetWhat() == "" {
			b["stg"] = nil
		} else {
			st := b["stg"].(map[string]any)
			st["o"] = valMap(w.Stg.GetO())
		}
	}
	if gs, ok := b["guests"].(map[string]any); ok {
		for k, g := range w.GetGuests() {
			gs[k].(map[string]any)["args"] = valMap(g.GetArgs())
		}
	}
	return b
}
