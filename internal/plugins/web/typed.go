//go:build grpc

// typed.go: her panel's JSON and panel.proto's typed messages, one model in two encodings. Her JSON is read into a
// message with protojson (fields by their json_name: her JSON's keys) after project (her keyed objects as panel.proto's
// lists, from its descriptors) and after dropping what is not typed yet (HTTP only, listed in panel.proto). A typed
// request goes to her panel as JSON by toJSON (the lists her objects again, integers as integers).
package web

import (
	"encoding/json"
	"maps"
	"slices"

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

// project: her JSON as the message md reads it. Her objects keyed by a name are lists in panel.proto (no maps: QML
// reads none): a field that is a list of a keyed message (one with a string field key) takes her object as its
// entries, in key order. An entry of two fields (Arg, Choices) holds the value in its other field, as a string when
// that field is one (a value that is not a string: its JSON text); any other (Guest) is the object, its key added.
func project(v any, md protoreflect.MessageDescriptor) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		fd := md.Fields().ByJSONName(k)
		switch {
		case fd == nil || fd.Message() == nil:
			out[k] = x
		case keyedList(fd):
			if obj, ok := x.(map[string]any); ok {
				out[k] = entries(obj, fd.Message())
			} else {
				out[k] = x
			}
		case fd.IsList():
			if l, ok := x.([]any); ok {
				pl := make([]any, len(l))
				for i := range l {
					pl[i] = project(l[i], fd.Message())
				}
				out[k] = pl
			} else {
				out[k] = x
			}
		default:
			out[k] = project(x, fd.Message())
		}
	}
	return out
}

// keyField: a message's key (nil: not keyed).
func keyField(md protoreflect.MessageDescriptor) protoreflect.FieldDescriptor {
	if f := md.Fields().ByName("key"); f != nil && f.Kind() == protoreflect.StringKind && !f.IsList() {
		return f
	}
	return nil
}

func keyedList(fd protoreflect.FieldDescriptor) bool {
	return fd.IsList() && fd.Message() != nil && keyField(fd.Message()) != nil
}

// valueField: a keyed entry's other field, when it has two (nil: the entry is the object).
func valueField(md protoreflect.MessageDescriptor) protoreflect.FieldDescriptor {
	if md.Fields().Len() != 2 {
		return nil
	}
	for i := range md.Fields().Len() {
		if f := md.Fields().Get(i); f.Name() != "key" {
			return f
		}
	}
	return nil
}

func entries(obj map[string]any, md protoreflect.MessageDescriptor) []any {
	keys := slices.Sorted(maps.Keys(obj))
	kf, vf := keyField(md), valueField(md)
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		x := obj[k]
		switch xm, isObj := x.(map[string]any); {
		case vf != nil:
			if vf.Kind() == protoreflect.StringKind && !vf.IsList() {
				x = textOf(x)
			}
			out = append(out, map[string]any{kf.JSONName(): k, vf.JSONName(): x})
		case isObj:
			e := project(xm, md).(map[string]any)
			e[kf.JSONName()] = k
			out = append(out, e)
		default:
			out = append(out, x)
		}
	}
	return out
}

// textOf: a value as a string: a string as it is, any other value its JSON text.
func textOf(x any) string {
	if s, ok := x.(string); ok {
		return s
	}
	b, _ := json.Marshal(x)
	return string(b)
}

// valueOf: textOf undone: a string that is a value's JSON text (an object, a list, a number, true, false) as that
// value, any other as the string.
func valueOf(s string) any {
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		if _, isStr := v.(string); !isStr && v != nil {
			return v
		}
	}
	return s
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

var (
	screenDesc = (&panelv1.Screen{}).ProtoReflect().Descriptor()
	stateDesc  = (&panelv1.State{}).ProtoReflect().Descriptor()
)

// projScreen: what her screens show, as Screen reads it.
func projScreen(v any) map[string]any {
	m, _ := project(v, screenDesc).(map[string]any)
	return m
}

// projState: her state as State reads it (of the facts, the typed: screen).
func projState(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	m = maps.Clone(m)
	m["prefs"] = projPrefs(m["prefs"])
	facts := map[string]any{}
	if f, ok := m["facts"].(map[string]any); ok {
		if f["screen"] != nil {
			facts["screen"] = f["screen"]
		}
		if f["panel"] != nil {
			facts["panel"] = f["panel"]
		}
		if ps, ok := f["personas"].(map[string]any); ok {
			if l := projPersonas(ps); l != nil {
				facts["personas"] = l
			}
		}
		if su, ok := f["surprises"].(map[string]any); ok { // her sticky "surprises": the event, its two counts
			facts["surprises"] = map[string]any{"unseen": su["unseen"], "open": su["open"]}
		}
		if mo, ok := f["persona"].(map[string]any); ok { // her sticky "persona": the mood she is in and its look
			facts["mood"] = projMood(mo)
		}
		if st, ok := f["settings"].(map[string]any); ok {
			if st["plugins"] != nil {
				facts["plugins"] = projPlugins(st["plugins"])
			}
			if a, ok := st["account"].(string); ok && a != "" {
				facts["account"] = a
			}
		}
	}
	m["facts"] = facts
	return project(m, stateDesc).(map[string]any)
}

// projMood: her "persona" event's body as Mood reads it: its five keys, whatever else a host puts beside them.
func projMood(body map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"artwork", "mood", "since", "moon", "override"} {
		if v, ok := body[k].(string); ok {
			out[k] = v
		}
	}
	return out
}

// projPlugins: her plugins as Plugin reads them: each one's name, title, and its cards.json "data".
func projPlugins(v any) []any {
	l, _ := v.([]any)
	out := make([]any, 0, len(l))
	for _, x := range l {
		p, ok := x.(map[string]any)
		if !ok {
			continue
		}
		e := map[string]any{"name": p["name"], "title": p["title"]}
		if c, ok := p["cards"].(map[string]any); ok && c["data"] != nil {
			e["data"] = c["data"]
		}
		out = append(out, e)
	}
	return out
}

// projPersonas: who can be here as Persona reads them, from her "personas" event's body in either form a host tells
// it: a list "personas" whose entries say "here" and their "face" folder, or "list" with the name "active" (a face
// that is no folder there: a web view's own). nil: neither.
func projPersonas(body map[string]any) []any {
	l, ok := body["personas"].([]any)
	active, named := "", false
	if !ok {
		if l, ok = body["list"].([]any); !ok {
			return nil
		}
		active, _ = body["active"].(string)
		named = true
	}
	out := make([]any, 0, len(l))
	for _, x := range l {
		p, ok := x.(map[string]any)
		if !ok {
			continue
		}
		e := map[string]any{}
		for _, k := range []string{"name", "said", "voice", "credit", "face"} {
			if v, ok := p[k].(string); ok {
				e[k] = v
			}
		}
		for _, k := range []string{"stands_in", "here"} {
			if v, ok := p[k].(bool); ok {
				e[k] = v
			}
		}
		if named {
			e["here"] = e["name"] == active && active != ""
		}
		out = append(out, e)
	}
	return out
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
	case "stop_done":
		// a bare stop that cut her voice, done (dialog.Config.StopDone): no turn to her mind, but the person's line as a
		// turn's is (a view draws it and closes the bubble, and waits for no reply: none follows one that has no
		// thinking of hers; the next words are a line of their own)
		text, _ := body["text"].(string)
		return &panelv1.Event{Kind: &panelv1.Event_Turn{Turn: &panelv1.Turn{Text: text}}}
	case "said":
		x := &panelv1.Said{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Said{Said: x}}
		}
	case "reply_done":
		x := &panelv1.Reply{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_ReplyDone{ReplyDone: x}}
		}
	case "tool":
		x := &panelv1.Tool{}
		if read(project(body, x.ProtoReflect().Descriptor()), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Tool{Tool: x}}
		}
	case "plugin": // a plugin's event: typed when it is its card ("ui_card", step 5), or a code (only qr and text)
		name, _ := e["plugin"].(string)
		if e["event"] != "ui_card" {
			kind, _ := e["event"].(string)
			delete(body, "plugin")
			delete(body, "event")
			for k := range body {
				if k != "qr" && k != "text" {
					return nil
				}
			}
			qr, _ := body["qr"].(string)
			text, _ := body["text"].(string)
			return &panelv1.Event{Kind: &panelv1.Event_Code{Code: &panelv1.PluginCode{Plugin: name, Event: kind, Qr: qr, Text: text}}}
		}
		delete(body, "plugin")
		delete(body, "event")
		x := &panelv1.Card{}
		if read(project(body, x.ProtoReflect().Descriptor()), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_UiCard{UiCard: &panelv1.PluginCard{Plugin: name, Card: x}}}
		}
	case "settings": // her settings: typed, its plugins and account (the rest HTTP only)
		if body["plugins"] == nil {
			return nil
		}
		x := &panelv1.Plugins{}
		typed := map[string]any{"plugins": projPlugins(body["plugins"])}
		if a, ok := body["account"].(string); ok && a != "" {
			typed["account"] = a
		}
		if read(typed, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Plugins{Plugins: x}}
		}
	case "dictated":
		x := &panelv1.Dictated{}
		if read(project(body, x.ProtoReflect().Descriptor()), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Dictated{Dictated: x}}
		}
	case "dictation":
		x := &panelv1.Dictation{}
		if read(project(body, x.ProtoReflect().Descriptor()), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Dictation{Dictation: x}}
		}
	case "personas":
		if l := projPersonas(body); l != nil {
			x := &panelv1.Personas{}
			if read(map[string]any{"personas": l}, x) == nil {
				return &panelv1.Event{Kind: &panelv1.Event_Personas{Personas: x}}
			}
		}
	case "explanation":
		x := &panelv1.Explanation{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Explanation{Explanation: x}}
		}
	case "interim":
		x := &panelv1.Interim{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Interim{Interim: x}}
		}
	case "heard":
		x := &panelv1.Heard{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Heard{Heard: x}}
		}
	case "asleep_ignored":
		x := &panelv1.Ignored{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_AsleepIgnored{AsleepIgnored: x}}
		}
	case "echo":
		x := &panelv1.Echo{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Echo{Echo: x}}
		}
	case "surprises":
		x := &panelv1.Surprises{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Surprises{Surprises: x}}
		}
	case "persona": // her mood and its look
		x := &panelv1.Mood{}
		if read(projMood(body), x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Mood{Mood: x}}
		}
	// the bubble around the words: the keys a view draws by; her measures beside them are not typed
	case "vad_start":
		x := &panelv1.Voice{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_VadStart{VadStart: x}}
		}
	case "vad_end":
		x := &panelv1.VoiceEnd{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_VadEnd{VadEnd: x}}
		}
	case "barge_pause":
		x := &panelv1.BargePause{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_BargePause{BargePause: x}}
		}
	case "barge_in":
		x := &panelv1.BargeIn{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_BargeIn{BargeIn: x}}
		}
	case "phantom_name":
		x := &panelv1.NotWords{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_PhantomName{PhantomName: x}}
		}
	case "asleep_local":
		x := &panelv1.NotWords{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_AsleepLocal{AsleepLocal: x}}
		}
	case "bare_name":
		x := &panelv1.BareName{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_BareName{BareName: x}}
		}
	case "aside":
		x := &panelv1.Aside{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Aside{Aside: x}}
		}
	case "typed":
		x := &panelv1.Typed{}
		if read(body, x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Typed{Typed: x}}
		}
	case "card": // a host's card that asks (a kind the host declares): typed when it has the card
		x := &panelv1.AskedCard{}
		if read(body["card"], x) == nil {
			return &panelv1.Event{Kind: &panelv1.Event_Card{Card: x}}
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
		case keyedList(fd): // her object again (project undone)
			out[fd.JSONName()] = object(v.List(), fd.Message())
		case fd.IsList():
			l, a := v.List(), make([]any, v.List().Len())
			for i := range a {
				a[i] = valueJSON(fd, l.Get(i))
			}
			out[fd.JSONName()] = a
		default:
			out[fd.JSONName()] = valueJSON(fd, v)
		}
		return true
	})
	return out
}

// object: a keyed list as her object: each entry's value (an Arg's a value again: valueOf), or the entry without its key.
func object(l protoreflect.List, md protoreflect.MessageDescriptor) map[string]any {
	kf, vf := keyField(md), valueField(md)
	out := make(map[string]any, l.Len())
	for i := range l.Len() {
		e := l.Get(i).Message()
		k := e.Get(kf).String()
		switch {
		case vf == nil:
			o := toJSON(e)
			delete(o, kf.JSONName())
			out[k] = o
		case vf.Kind() == protoreflect.StringKind && !vf.IsList():
			out[k] = valueOf(e.Get(vf).String())
		default:
			out[k] = toJSON(e)[vf.JSONName()]
		}
	}
	return out
}

func valueJSON(fd protoreflect.FieldDescriptor, v protoreflect.Value) any {
	if fd.Kind() == protoreflect.MessageKind {
		return toJSON(v.Message())
	}
	return v.Interface()
}

// screenBody: a screen write as her panel takes it: "" open as none, a stage with no "what" as none.
func screenBody(w *panelv1.ScreenWrite) map[string]any {
	b := toJSON(w.ProtoReflect())
	if w.OpenGuest != nil && w.GetOpenGuest() == "" {
		b["openGuest"] = nil
	}
	if w.Stg != nil && w.Stg.GetWhat() == "" {
		b["stg"] = nil
	}
	return b
}
