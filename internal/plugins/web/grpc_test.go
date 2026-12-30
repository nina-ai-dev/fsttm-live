//go:build grpc

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// both: her panel served over HTTP and gRPC at once, from one core.
func both(t *testing.T, w *Web) (h *fakeHost, base string, c *panelv1.PanelClient) {
	t.Helper()
	h = newFakeHost()
	w.Addr, w.Grpc = "127.0.0.1:0", "127.0.0.1:0"
	runWeb(t, w, h)
	base = "http://" + h.logged(t, "web", "addr")["addr"].(string)
	cc, err := grpc.NewClient(h.logged(t, "web", "grpc")["grpc"].(string), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return h, base, panelv1.NewPanelClient(cc)
}

// overHTTP: her panel's HTTP answer, as JSON.
func overHTTP(t *testing.T, method, url string, body any) any {
	t.Helper()
	rd := bytes.NewReader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, url, rd)
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v any
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return v
}

// typedStrict: her panel's JSON read into m with no key dropped (a key m lacks fails the test).
func typedStrict(t *testing.T, what string, v any, m proto.Message) {
	t.Helper()
	if err := readWith(strict, v, m); err != nil {
		t.Fatalf("%s: her panel's JSON has what panel.proto lacks: %v", what, err)
	}
}

// aScreen: what her screens show as a page writes it, every field a page uses (nina-card guest, stageOpen).
var aScreen = map[string]any{
	"guests": map[string]any{
		"weather": map[string]any{"kind": "info", "scene": "weather", "title": "Weather", "sub": "", "text": "Sunny.",
			"at": 1797839408024, "asked": false, "graph": true, "tool": "home_weather", "args": map[string]any{"day": "today", "n": 3}},
		"timers": map[string]any{"kind": "timers", "scene": "timers", "title": "Timer", "sub": "tea", "end": 1797839700000, "alarm": false, "at": 1797839408000},
		"music":  map[string]any{"kind": "music", "scene": "music", "title": "Music", "sub": "ask", "station": "Test FM", "at": 1797839408001},
	},
	"openGuest": "weather", "from": "page-a",
	"stg": map[string]any{"what": "videos", "o": map[string]any{"title": "Cats", "videos": []any{map[string]any{"id": "x1"}}}, "min": true},
}

// Her panel's JSON, read with no key dropped: every key of her state (prefs, status, choices, the screen) and of
// the answers is in panel.proto, so neither encoding can drift from the other.
func TestHerPanelsJSONHasNoKeyTheProtoLacks(t *testing.T) {
	_, base, _ := both(t, &Web{})
	overHTTP(t, "POST", base+"/api/screen", aScreen)
	st := overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)
	typedStrict(t, "/api/state", projState(st), &panelv1.State{})
	typedStrict(t, "/api/do", overHTTP(t, "POST", base+"/api/do", map[string]string{"action": "wake"}), &panelv1.Status{})
	typedStrict(t, "/api/prefs", projPrefs(overHTTP(t, "POST", base+"/api/prefs", map[string]any{"voice": false})), &panelv1.Prefs{})
	typedStrict(t, "/api/screen", overHTTP(t, "POST", base+"/api/screen", map[string]any{"openGuest": nil}), &panelv1.ScreenAnswer{})
	stale := overHTTP(t, "POST", base+"/api/screen", map[string]any{"rev": 0}).(map[string]any)
	stale["screen"] = projScreen(stale["screen"])
	typedStrict(t, "a stale /api/screen", stale, &panelv1.ScreenAnswer{})
	// CONTROL: a key panel.proto lacks is seen
	st["prefs"].(map[string]any)["no_such"] = true
	if readWith(strict, projState(st), &panelv1.State{}) == nil {
		t.Fatal("CONTROL: an unknown key passed")
	}
}

func TestEachCallAnswersAlikeOverHTTPAndGRPC(t *testing.T) {
	h, base, c := both(t, &Web{})
	ctx := context.Background()
	overHTTP(t, "POST", base+"/api/screen", aScreen)

	g, err := c.GetState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := &panelv1.State{}
	typedStrict(t, "/api/state", projState(overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)), want)
	if !proto.Equal(g, want) {
		t.Errorf("State:\n grpc %v\n http %v", g, want)
	}
	sc := g.GetFacts().GetScreen()
	if sc.GetRev() != 1 || sc.GetEpoch() < 1e12 || cardOf(sc.GetGuests(), "weather").GetAt() != 1797839408024 || sc.GetOpenGuest() != "weather" {
		t.Errorf("the screen, its integers as integers: %v", sc)
	}
	if a := cardOf(sc.GetGuests(), "weather").GetArgs(); argOf(a, "day") != "today" || argOf(a, "n") != "3" || argOf(sc.GetStg().GetO(), "videos") != `[{"id":"x1"}]` {
		t.Errorf("a tool's own values: %v %v", a, sc.GetStg().GetO())
	}
	if ch := g.GetChoices(); len(ch) != 1 || ch[0].GetKey() != "local" || len(ch[0].GetValues()) != 2 || ch[0].GetValues()[1] != "paradee" {
		t.Errorf("choices: %v", g.GetChoices())
	}

	// an action: done once by each transport, alike; its answer her status
	s, err := c.Do(ctx, &panelv1.Action{Action: "type", Arg: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	ws := &panelv1.Status{}
	typedStrict(t, "/api/do", overHTTP(t, "POST", base+"/api/do", map[string]string{"action": "type", "arg": "hello"}), ws)
	if !proto.Equal(s, ws) || s.GetFloor() != "FREEs" {
		t.Errorf("Do:\n grpc %v\n http %v", s, ws)
	}
	if h.done[0] != h.done[1] || h.done[0] != [2]string{"type", "hello"} {
		t.Errorf("the actions done: %v", h.done)
	}

	// her prefs: a patch of the fields set; the same answer
	p, err := c.SetPrefs(ctx, &panelv1.Prefs{Voice: proto.Bool(false)})
	if err != nil {
		t.Fatal(err)
	}
	if p.GetVoice() || !p.GetMic() || h.Prefs().Voice {
		t.Errorf("SetPrefs: %v, kept %v", p, h.Prefs())
	}

	// a screen's write over gRPC, read over HTTP: the card, the stage's options as values again, the revision a number
	a, err := c.SetScreen(ctx, &panelv1.ScreenWrite{Rev: proto.Int64(1), OpenGuest: proto.String(""),
		Stg: &panelv1.Stage{What: "photos", O: args("album", "Trip", "n", "12", "urls", `["a","b"]`)}})
	if err != nil || !a.GetOk() || a.GetRev() != 2 {
		t.Fatalf("SetScreen: %v %v", a, err)
	}
	rec := overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)["facts"].(map[string]any)["screen"].(map[string]any)
	o := rec["stg"].(map[string]any)["o"].(map[string]any)
	if rec["openGuest"] != nil || rec["rev"] != 2.0 || o["album"] != "Trip" || o["n"] != 12.0 || len(o["urls"].([]any)) != 2 || rec["guests"] == nil {
		t.Errorf("the screen written over gRPC, read over HTTP: %v", rec)
	}
	a, err = c.SetScreen(ctx, &panelv1.ScreenWrite{Rev: proto.Int64(1), OpenGuest: proto.String("music")}) // made before
	if err != nil || a.GetOk() || a.GetError() == "" || a.GetScreen().GetRev() != 2 {
		t.Errorf("a stale write: %v %v", a, err)
	}
	a, err = c.SetScreen(ctx, &panelv1.ScreenWrite{Stg: &panelv1.Stage{}}) // CONTROL: no rev, a stage with no what
	if err != nil || !a.GetOk() || overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)["facts"].(map[string]any)["screen"].(map[string]any)["stg"] != nil {
		t.Errorf("no stage: %v %v", a, err)
	}
}

func TestHerConversationAndRecentComeTypedOverGRPC(t *testing.T) {
	h, _, c := both(t, &Web{})
	h.emit(map[string]any{"ev": "turn", "turn": 4, "text": "hello", "after_end_ms": 120})
	h.emit(map[string]any{"ev": "reply_done", "said": "Hi.", "audio": true, "total_s": 1.5})
	h.emit(map[string]any{"ev": "tool", "name": "web_search", "args": map[string]any{"q": "news", "n": 3}, "result": map[string]any{"status": "ok", "text": "Three."}})
	h.emit(map[string]any{"ev": "presence", "who": "x"}) // recent, but not typed yet: HTTP only
	var conv, recent *panelv1.Events
	for i := 0; i < 100; i++ {
		conv, _ = c.GetConversation(context.Background())
		recent, _ = c.GetRecent(context.Background())
		if len(conv.GetEvents()) == 2 && len(recent.GetEvents()) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ev := conv.GetEvents()
	if len(ev) != 2 || ev[0].GetTurn().GetText() != "hello" || ev[0].GetTurn().GetTurn() != 4 || ev[1].GetReplyDone().GetSaid() != "Hi." {
		t.Fatalf("the conversation: %v", conv)
	}
	if r := recent.GetEvents(); len(r) != 1 || argOf(r[0].GetTool().GetArgs(), "n") != "3" || r[0].GetTool().GetResult().GetText() != "Three." {
		t.Errorf("recent (presence not typed: left out): %v", recent)
	}
}

func TestHerEventsComeTypedOverGRPC(t *testing.T) {
	h, base, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := evs.Recv()
	if err != nil || first.GetStatus().GetFloor() != "FREEs" {
		t.Fatalf("first: %v %v", first, err)
	}
	for h.subscribers() < 2 { // her facts', the gRPC stream's
		time.Sleep(10 * time.Millisecond)
	}
	h.emit(map[string]any{"ev": "kept_back", "x": 1})             // not shown to her pages
	h.emit(map[string]any{"ev": "presence", "who": "x"})          // shown, not typed yet: HTTP only
	h.emit(map[string]any{"ev": "turn", "text": "hi", "turn": 2}) // typed
	got, err := evs.Recv()
	if err != nil || got.GetTurn().GetText() != "hi" || got.GetTurn().GetTurn() != 2 {
		t.Fatalf("the first typed event: %v %v", got, err)
	}
	h.emit(map[string]any{"ev": "said", "text": "Hello, "}) // a piece of her reply as she speaks it
	got, err = evs.Recv()
	if err != nil || got.GetSaid().GetText() != "Hello, " {
		t.Fatalf("a piece of her reply: %v %v", got, err)
	}
	overHTTP(t, "POST", base+"/api/screen", map[string]any{"openGuest": "x", "from": "p"})
	got, err = evs.Recv()
	if err != nil || got.GetScreen().GetOpenGuest() != "x" || got.GetScreen().GetRev() != 1 || got.GetScreen().GetFrom() != "p" {
		t.Errorf("a screen write, told: %v %v", got, err)
	}
}

func TestGRPCAsksForHerPanelsTokenAsHTTPDoes(t *testing.T) {
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	os.WriteFile(tok, []byte("invented-token-0123456789abcdef\n"), 0o600)
	_, _, c := both(t, &Web{TokenFile: tok})
	_, err := c.GetState(context.Background())
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("without her token: %v", err)
	}
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer invented-token-0123456789abcdef")
	if _, err := c.GetState(ctx); err != nil {
		t.Fatalf("CONTROL: with her token: %v", err)
	}
	evs, err := c.Stream(context.Background())
	if err == nil {
		_, err = evs.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("her events without her token: %v", err)
	}
}

// A refusal of her panel's is the call's error: her {"error"} words with a 400 as InvalidArgument.
func TestARefusalIsTheCallsError(t *testing.T) {
	for code, want := range map[int]codes.Code{400: codes.InvalidArgument, 401: codes.Unauthenticated, 403: codes.PermissionDenied,
		404: codes.NotFound, 500: codes.Unavailable} {
		_, err := answer(code, []byte(`{"error":"no preference \"x\""}`))
		if status.Code(err) != want {
			t.Errorf("%d: %v", code, err)
		}
	}
	if _, err := answer(400, []byte(`{"error":"no preference \"x\""}`)); status.Convert(err).Message() != `no preference "x"` {
		t.Errorf("her words: %v", err)
	}
	if v, err := answer(409, []byte(`{"error":"stale","screen":{}}`)); err != nil || v == nil {
		t.Errorf("a stale write is an answer: %v %v", v, err)
	}
}

// A typed request goes to her panel as the JSON it takes: integers as numbers, a tool's values as values.
func TestATypedRequestIsHerPanelsJSON(t *testing.T) {
	b := screenBody(&panelv1.ScreenWrite{Rev: proto.Int64(1797839408024), Guests: []*panelv1.Guest{
		{Key: "w", Kind: "info", At: 1797839408024, Args: args("q", "news", "n", "3", "o", `{"a":1}`)}}})
	j, _ := json.Marshal(b)
	if string(j) != `{"guests":{"w":{"args":{"n":3,"o":{"a":1},"q":"news"},"at":1797839408024,"kind":"info"}},"rev":1797839408024}` {
		t.Errorf("%s", j)
	}
}

// aPluginCard: a plugin's card as data, as the host plugin answers it (nina-host-plugin plugin/testdata/card.golden.json,
// a copy: its settings, its sensors, a phone paired, a pairing open).
const aPluginCard = `{"alert":false,"content":[{"row":{"items":[{"toggle":{"name":"supervise","on":true}},{"text":{"text":"watch its temperature: for a machine with no protection of its own (a Raspberry Pi); a PC or laptop protects itself"}}],"label":"Supervise"}},{"row":{"items":[{"field":{"max":120,"min":30,"name":"limit","step":0.5,"type":"number","value":"75"}},{"text":{"text":"°C: she says so (a Raspberry Pi 4 slows itself down at 80)"}}],"label":"Warn at"}},{"row":{"items":[{"field":{"max":120,"min":30,"name":"stop","step":0.5,"type":"number","value":"85"}},{"text":{"text":"°C: the machine's guard stops her (above the warning)"}}],"label":"Stop at"}},{"row":{"items":[{"field":{"max":86400,"min":5,"name":"every","step":1,"type":"number","value":"30"}},{"text":{"text":"seconds between readings"}}],"label":"Every"}},{"row":{"items":[{"field":{"name":"zone","options":[{"text":"the warmest","value":""},{"text":"coretemp Package id 0","value":"coretemp Package id 0"},{"text":"acpitz","value":"acpitz"},{"text":"nvme Composite","value":"nvme Composite"}],"type":"select","value":""}}],"label":"Sensor"}},{"row":{"items":[{"button":{"act":{"path":"/ui/settings"},"text":"Save"}},{"button":{"act":{"path":"/ui/read"},"ghost":true,"text":"Read now"}}]}},{"heading":{"text":"Its sensors"}},{"list":{"items":[{"mark":"chosen","text":"72.5 °C","what":"coretemp Package id 0"},{"text":"48.0 °C","what":"acpitz"},{"text":"39.9 °C","what":"nvme Composite"}]}},{"heading":{"text":"The owner's phone"}},{"note":{"text":"A phone with Nina Pocket paired here is this place's owner: while it is near, her rules may take its owner's presence as their approval. Pair it here, then scan the code with Nina Pocket."}},{"list":{"items":[{"button":{"act":{"args":{"name":"Ana's phone"},"path":"/ui/unpair"},"ghost":true,"text":"Remove"},"text":"not heard yet","what":"Ana's phone"}]}},{"row":{"items":[{"field":{"max_length":40,"name":"name","placeholder":"whose phone","type":"text"}},{"button":{"act":{"path":"/ui/pair"},"text":"Pair"}}],"label":"Phone"}},{"code":{"event":"host_pairing"}},{"button":{"act":{"path":"/ui/paired"},"text":"Done"}},{"note":{"text":"near: heard at -75 dBm or stronger · this place: nina"}}],"icon":"mdi:thermometer","scene":"weather","sub":"72.5 °C (coretemp Package id 0), warns at 75 °C, stops at 85 °C","title":"This machine"}`

// A plugin's card (step 5) is read with no key dropped: every element and field it uses is in panel.proto's Card; and
// it comes over gRPC as a typed event, its elements typed.
func TestAPluginsCardIsTyped(t *testing.T) {
	var card map[string]any
	if err := json.Unmarshal([]byte(aPluginCard), &card); err != nil {
		t.Fatal(err)
	}
	typedStrict(t, "a plugin's card", project(card, (&panelv1.Card{}).ProtoReflect().Descriptor()), &panelv1.Card{})
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	e := map[string]any{"ev": "plugin", "plugin": "host", "event": "host_state", "celsius": 50}
	h.emit(e) // its state: not a card, not typed
	e = map[string]any{"ev": "plugin", "plugin": "host", "event": "ui_card"}
	for k, v := range card {
		e[k] = v
	}
	h.emit(e)
	got, err := evs.Recv()
	pc := got.GetUiCard()
	if err != nil || pc.GetPlugin() != "host" || pc.GetCard().GetTitle() != "This machine" {
		t.Fatalf("its card: %v %v", got, err)
	}
	var toggle *panelv1.Toggle
	var save *panelv1.Act
	for _, el := range pc.GetCard().GetContent() {
		for _, it := range el.GetRow().GetItems() {
			if x := it.GetToggle(); x != nil {
				toggle = x
			}
			if b := it.GetButton(); b.GetText() == "Save" {
				save = b.GetAct()
			}
		}
	}
	if toggle.GetName() != "supervise" || !toggle.GetOn() || save.GetPath() != "/ui/settings" {
		t.Errorf("its elements, typed: %v %v", toggle, save)
	}
	var remove *panelv1.Act // a list item's own action, its args a list QML reads
	for _, el := range pc.GetCard().GetContent() {
		for _, it := range el.GetList().GetItems() {
			if b := it.GetButton(); b.GetText() == "Remove" {
				remove = b.GetAct()
			}
		}
	}
	if a := remove.GetArgs(); len(a) != 1 || a[0].GetKey() != "name" || a[0].GetValue() != "Ana's phone" {
		t.Errorf("Remove's args: %v", remove)
	}
}

// args: a list of Args from key, value pairs.
func args(kv ...string) []*panelv1.Arg {
	var out []*panelv1.Arg
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, &panelv1.Arg{Key: kv[i], Value: kv[i+1]})
	}
	return out
}

func argOf(a []*panelv1.Arg, k string) string {
	for _, x := range a {
		if x.GetKey() == k {
			return x.GetValue()
		}
	}
	return ""
}

func cardOf(gs []*panelv1.Guest, k string) *panelv1.Guest {
	for _, g := range gs {
		if g.GetKey() == k {
			return g
		}
	}
	return nil
}

// panel.proto has no map (QtGrpc makes one a QHash QML cannot read: a car client's review, 2026-12-21); each keyed message's
// key is a string, and a keyed entry of two fields has one other.
func TestPanelProtoHasNoMap(t *testing.T) {
	msgs := panelv1.File_panel_proto.Messages()
	for i := range msgs.Len() {
		md := msgs.Get(i)
		for j := range md.Fields().Len() {
			if f := md.Fields().Get(j); f.IsMap() {
				t.Errorf("%s.%s is a map", md.Name(), f.Name())
			}
		}
		if k := md.Fields().ByName("key"); k != nil && keyField(md) == nil {
			t.Errorf("%s: its key is not a string", md.Name())
		}
	}
}

// Her keyed objects as lists and back: a page's screen read into Screen and written back is the same JSON (a tool's
// own values as values again).
func TestHerKeyedObjectsAreListsAndBack(t *testing.T) {
	sc := &panelv1.Screen{}
	typedStrict(t, "a screen", projScreen(aScreen), sc)
	if len(sc.GetGuests()) != 3 || sc.GetGuests()[0].GetKey() != "music" || cardOf(sc.GetGuests(), "weather").GetKind() != "info" {
		t.Fatalf("its guests, in key order: %v", sc.GetGuests())
	}
	back, _ := json.Marshal(toJSON(sc.ProtoReflect()))
	want := maps.Clone(aScreen)
	var a, b any
	json.Unmarshal(back, &a)
	w, _ := json.Marshal(want)
	json.Unmarshal(w, &b)
	am, bm := a.(map[string]any), noZero(b).(map[string]any) // proto3 keeps no zero value: false, "" come back unset
	for _, k := range []string{"guests", "stg"} {
		x, _ := json.Marshal(am[k])
		y, _ := json.Marshal(bm[k])
		if string(x) != string(y) {
			t.Errorf("%s back:\n got %s\nwant %s", k, x, y)
		}
	}
}

func noZero(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, y := range x {
			if y != false && y != "" && y != nil {
				out[k] = noZero(y)
			}
		}
		return out
	case []any:
		for i := range x {
			x[i] = noZero(x[i])
		}
	}
	return v
}

// Her plugins come typed (Facts.plugins, the event plugins): each one's name, title and its cards' data slots; the
// rest of her settings stays HTTP only.
func TestHerPluginsComeTyped(t *testing.T) {
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	h.emit(map[string]any{"ev": "settings", "dnd": map[string]any{"on": false}, "plugins": []any{
		map[string]any{"name": "host", "title": "This machine", "web": "/plugins/host/", "cards": map[string]any{"data": []any{"settings"}, "tools": map[string]any{"host_temperature": "home"}}},
		map[string]any{"name": "tuya", "title": "Tuya", "web": "/plugins/tuya/", "cards": map[string]any{"settings": []any{[]any{"nina-x", map[string]any{}}}}}}})
	got, err := evs.Recv()
	pl := got.GetPlugins().GetPlugins()
	if err != nil || len(pl) != 2 || pl[0].GetName() != "host" || len(pl[0].GetData()) != 1 || pl[0].GetData()[0] != "settings" || pl[1].GetTitle() != "Tuya" || len(pl[1].GetData()) != 0 {
		t.Fatalf("her plugins: %v %v", got, err)
	}
	for { // the settings fact kept: in her state too (sticky)
		st, err := c.GetState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if p := st.GetFacts().GetPlugins(); len(p) == 2 && p[0].GetData()[0] == "settings" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// signed in after the client read her state: the account comes with her plugins
	h.emit(map[string]any{"ev": "settings", "account": "someone@example.org", "plugins": []any{map[string]any{"name": "host", "title": "This machine"}}})
	if got, _ := evs.Recv(); got.GetPlugins().GetAccount() != "someone@example.org" || len(got.GetPlugins().GetPlugins()) != 1 {
		t.Errorf("her account with her plugins: %v", got)
	}
	h.emit(map[string]any{"ev": "settings", "dnd": map[string]any{"on": true}}) // no plugins: not typed, nothing sent
	h.emit(map[string]any{"ev": "explanation", "text": "next"})
	if got, _ := evs.Recv(); got.GetExplanation().GetText() != "next" {
		t.Errorf("settings without plugins was typed: %v", got)
	}
}

// Who can be here and who is comes typed, as an event and in her state's facts, in either form a host tells it: each
// one's "here" and its face's folder, or a list with the name of the active one. What Persona has no field for (its
// moods, its names) stays HTTP's. CONTROL: an event with neither form is not typed.
func TestWhoIsHereComesTyped(t *testing.T) {
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	h.emit(map[string]any{"ev": "personas", "personas": []any{
		map[string]any{"name": "host", "said": "Host", "stands_in": false, "here": false},
		map[string]any{"name": "elio", "said": "Elio", "stands_in": true, "here": true, "voice": "Enceladus", "credit": "c", "face": "/p/persona-elio/face-work"}}})
	got, err := evs.Recv()
	ps := got.GetPersonas().GetPersonas()
	if err != nil || len(ps) != 2 || ps[0].GetName() != "host" || ps[0].GetHere() || ps[0].GetStandsIn() || ps[0].GetFace() != "" ||
		ps[1].GetSaid() != "Elio" || !ps[1].GetHere() || !ps[1].GetStandsIn() || ps[1].GetVoice() != "Enceladus" ||
		ps[1].GetCredit() != "c" || ps[1].GetFace() != "/p/persona-elio/face-work" {
		t.Fatalf("who is here: %v %v", got, err)
	}
	for { // the fact kept: in her state too (sticky)
		st, err := c.GetState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if p := st.GetFacts().GetPersonas(); len(p) == 2 && p[1].GetHere() && p[1].GetFace() == "/p/persona-elio/face-work" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// the other form: a list and the active one's name; a face that is no folder (true) is none here
	h.emit(map[string]any{"ev": "personas", "active": "host", "voices": []any{"A"}, "errors": []any{}, "list": []any{
		map[string]any{"name": "host", "said": "Host", "names": []any{"Host"}, "stands_in": false, "face": true, "moods": []any{"calm"}},
		map[string]any{"name": "elio", "said": "Elio", "stands_in": true, "voice": "Enceladus", "face": true}}})
	got, err = evs.Recv()
	ps = got.GetPersonas().GetPersonas()
	if err != nil || len(ps) != 2 || !ps[0].GetHere() || ps[1].GetHere() || ps[0].GetFace() != "" || ps[1].GetVoice() != "Enceladus" {
		t.Fatalf("who is here, by the active one's name: %v %v", got, err)
	}
	h.emit(map[string]any{"ev": "personas", "voices": []any{"A"}}) // neither form: not typed, nothing sent
	h.emit(map[string]any{"ev": "explanation", "text": "next"})
	if got, _ := evs.Recv(); got.GetExplanation().GetText() != "next" {
		t.Errorf("personas with no list was typed: %v", got)
	}
}

// A bridge (cmd/panel-bridge: ServeGRPC in front of a proxy to another panel's HTTP) answers as her panel's own gRPC:
// the same state, a screen write kept there, her events as they come through the proxy.
func TestABridgeServesAnotherPanelsHTTP(t *testing.T) {
	h, base, own := both(t, &Web{})
	u, _ := url.Parse(base)
	px := httputil.NewSingleHostReverseProxy(u)
	px.FlushInterval = -1
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := make(chan string, 1)
	go ServeGRPC(ctx, "127.0.0.1:0", px, func(_ string, f map[string]any) { addr <- f["grpc"].(string) })
	cc, err := grpc.NewClient(<-addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	c := panelv1.NewPanelClient(cc)
	a, _ := c.GetState(ctx)
	b, _ := own.GetState(ctx)
	if a == nil || !proto.Equal(a, b) {
		t.Fatalf("state through the bridge:\n %v\n %v", a, b)
	}
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	if w, err := c.SetScreen(ctx, &panelv1.ScreenWrite{OpenGuest: proto.String("music")}); err != nil || !w.GetOk() {
		t.Fatalf("a write through the bridge: %v %v", w, err)
	}
	for {
		e, err := evs.Recv()
		if err != nil {
			t.Fatalf("its event through the bridge: %v", err)
		}
		if e.GetScreen().GetOpenGuest() == "music" {
			break
		}
	}
	h.emit(map[string]any{"ev": "explanation", "text": "through"})
	for {
		e, err := evs.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if e.GetExplanation().GetText() == "through" {
			break
		}
	}
	if st, _ := own.GetState(ctx); st.GetFacts().GetScreen().GetOpenGuest() != "music" {
		t.Errorf("the write was not kept by the panel behind: %v", st.GetFacts().GetScreen())
	}
}

// A plugin's event with only qr and text (or none: its end) is a code to show; any other field: not typed.
func TestAPluginsCodeIsTyped(t *testing.T) {
	e := typedEvent(map[string]any{"ev": "plugin", "plugin": "host", "event": "host_pairing", "qr": "data:image/png;base64,UVI=", "text": "pair:x", "t": 1})
	if c := e.GetCode(); c.GetPlugin() != "host" || c.GetEvent() != "host_pairing" || c.GetText() != "pair:x" || c.GetQr() == "" {
		t.Errorf("%v", e)
	}
	if c := typedEvent(map[string]any{"ev": "plugin", "plugin": "host", "event": "host_pairing"}).GetCode(); c == nil || c.GetText() != "" {
		t.Errorf("its end: %v", c)
	}
	if e := typedEvent(map[string]any{"ev": "plugin", "plugin": "host", "event": "host_state", "celsius": 50}); e != nil {
		t.Errorf("a state typed as a code: %v", e)
	}
}

// Her JSON's fixtures as panel.v1's protojson (api/panel/v1/testdata, UPDATE=1 writes them): what a client reading
// protojson (a Qt view's port) gets for the same data, through the same projection. Keys sorted, two-space indent.
func TestProtojsonFixtures(t *testing.T) {
	var card map[string]any // its words without a product's name (TestNoProductWords reads the fixtures): the shape is the point
	json.Unmarshal([]byte(strings.NewReplacer("Nina Pocket", "its app", "this place: nina", "this place: home").Replace(aPluginCard)), &card)
	ce := map[string]any{"ev": "plugin", "plugin": "host", "event": "ui_card"}
	maps.Copy(ce, card)
	sc := &panelv1.Screen{}
	typedStrict(t, "a screen", projScreen(aScreen), sc)
	st := &panelv1.State{}
	typedStrict(t, "a state", projState(map[string]any{
		"prefs":   map[string]any{"mic": true, "voice": true, "voice_name": "Zephyr", "local": "", "narration": "important", "bubble_points": []any{}},
		"status":  map[string]any{"floor": "FREEs", "awake": true, "mind": true, "ears": "local"},
		"choices": map[string]any{"local": []any{"", "paradee"}, "narration": []any{"off", "important", "all"}},
		"facts": map[string]any{"screen": aScreen, "settings": map[string]any{"plugins": []any{
			map[string]any{"name": "host", "title": "This machine", "cards": map[string]any{"data": []any{"settings"}}},
			map[string]any{"name": "tuya", "title": "Tuya", "cards": map[string]any{}}}}},
	}), st)
	evs := &panelv1.Events{Events: []*panelv1.Event{
		typedEvent(ce),
		typedEvent(map[string]any{"ev": "plugin", "plugin": "host", "event": "host_pairing", "qr": "data:image/png;base64,UVI=", "text": "pair:x"}),
		typedEvent(map[string]any{"ev": "tool", "name": "web_search", "args": map[string]any{"q": "news", "n": 3}, "result": map[string]any{"status": "ok", "text": "Three."}}),
		typedEvent(map[string]any{"ev": "screen", "guests": map[string]any{"weather": map[string]any{"kind": "info", "scene": "weather", "at": 1797839408024}}, "openGuest": "weather", "rev": 3, "epoch": 1797839400000, "at": 1797839408}),
	}}
	for _, f := range []struct {
		name string
		m    proto.Message
	}{{"host-card", evs.Events[0]}, {"ascreen", sc}, {"state", st}, {"events", evs}} {
		b, err := protojson.Marshal(f.m)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		json.Unmarshal(b, &v)
		got, _ := json.MarshalIndent(v, "", "  ")
		got = append(got, '\n')
		path := filepath.Join("..", "..", "..", "api", "panel", "v1", "testdata", f.name+".protojson.json")
		if os.Getenv("UPDATE") != "" {
			os.MkdirAll(filepath.Dir(path), 0o755)
			os.WriteFile(path, got, 0o644)
		}
		if want, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s changed (UPDATE=1 to keep it):\n%s", f.name, got)
		}
	}
}

// An app's own core: her panel's HTTP on a random port and its gRPC on a Unix socket; both, as bound, in her facts
// (her settings show them), the same over HTTP and gRPC; a gRPC client reaches her by the socket's name.
func TestHerPanelOnARandomPortAndASocketSaysWhere(t *testing.T) {
	h := newFakeHost()
	sock := filepath.Join(sockDir(t), "nina-qt-1.sock")
	w := &Web{Addr: "127.0.0.1:0", Grpc: "unix:" + sock}
	runWeb(t, w, h)
	web := h.logged(t, "web", "addr")["addr"].(string)
	h.logged(t, "web", "grpc")
	st := overHTTP(t, "GET", "http://"+web+"/api/state", nil).(map[string]any)
	panel, _ := st["facts"].(map[string]any)["panel"].(map[string]any)
	if panel["web"] != web || strings.HasSuffix(web, ":0") || panel["grpc"] != "unix://"+sock {
		t.Fatalf("her facts' panel: %v (bound %s)", panel, web)
	}
	cc, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := panelv1.NewPanelClient(cc).GetState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.GetFacts().GetPanel(); p.GetWeb() != web || p.GetGrpc() != "unix://"+sock {
		t.Fatalf("typed: %v", p)
	}
}

// Her account (her settings' account, her Google sign-in's) in her typed facts: none before, the account after; a
// settings event with no account takes it away (signed out).
func TestHerAccountInHerFacts(t *testing.T) {
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for h.subscribers() < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	account := func() string {
		st, err := c.GetState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st.GetFacts().GetAccount()
	}
	if a := account(); a != "" {
		t.Fatalf("an account before any: %q", a)
	}
	h.emit(map[string]any{"ev": "settings", "account": "someone@example.org"})
	for account() != "someone@example.org" {
		if ctx.Err() != nil {
			t.Fatal("her account never in her facts")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.emit(map[string]any{"ev": "settings"})
	for account() != "" {
		if ctx.Err() != nil {
			t.Fatal("her account kept after a settings event without it")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Her events' numbers over gRPC (Event.seq, Event.run; State and Events: through, run): each typed event has the
// number and the run her panel's HTTP says for it; her status has none; her state and her conversation say the last
// number they have. A view applies the events above it.
func TestHerEventsNumbersComeTyped(t *testing.T) {
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := evs.Recv()
	if err != nil || first.GetStatus() == nil || first.GetSeq() != 0 || first.GetRun() != "" {
		t.Fatalf("her status: %v %v, want it with no number", first, err)
	}
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	st, err := c.GetState(ctx)
	if err != nil || st.GetRun() == "" {
		t.Fatalf("her state: %v %v, want a run", st, err)
	}
	was := st.GetThrough()
	h.emit(map[string]any{"ev": "turn", "text": "one", "turn": 1})
	h.emit(map[string]any{"ev": "presence", "who": "x"}) // shown, not typed: a number that no typed event has
	h.emit(map[string]any{"ev": "reply_done", "said": "Two."})
	a, errA := evs.Recv()
	b, errB := evs.Recv()
	if errA != nil || errB != nil || a.GetSeq() != was+1 || b.GetSeq() != was+3 || a.GetRun() != st.GetRun() || b.GetRun() != st.GetRun() {
		t.Fatalf("the two typed events: %v %v (%v %v), want numbers %d and %d of run %s", a, b, errA, errB, was+1, was+3, st.GetRun())
	}
	conv, err := c.GetConversation(ctx)
	if err != nil || conv.GetThrough() != was+3 || conv.GetRun() != st.GetRun() || len(conv.GetEvents()) != 2 {
		t.Errorf("her conversation: %v %v, want two events through %d", conv, err, was+3)
	}
	if recent, err := c.GetRecent(ctx); err != nil || recent.GetThrough() != was+3 || recent.GetRun() != st.GetRun() {
		t.Errorf("what she did lately: %v %v, want through %d", recent, err, was+3)
	}
	if st, err := c.GetState(ctx); err != nil || st.GetThrough() != was+3 {
		t.Errorf("her state after: %v %v, want through %d", st, err, was+3)
	}
	h.takeFloor("HERs") // her status after numbered events: still none of its own, not the last event's
	if s, err := evs.Recv(); err != nil || s.GetStatus().GetFloor() != "HERs" || s.GetSeq() != 0 || s.GetRun() != "" {
		t.Errorf("her status after them: %v %v, want it with no number", s, err)
	}
}

// The person's words as they are heard, and her surprises' count, come typed: the four kinds her web view draws in
// the microphone's bubble, each with every key her dialogue writes (read with none dropped), and her flag's count as
// an event and in her state's facts.
func TestTheHeardWordsAndHerSurprisesComeTyped(t *testing.T) {
	h, base, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	// as internal/dialog/engine.go writes them, and nina-core's surprisesNow
	hers := []map[string]any{
		{"ev": "interim", "seq": 7, "text": "play some"},
		{"ev": "heard", "seq": 7, "text": "play some jazz", "late": false, "after_end_ms": 412, "tentative": true, "interim": false},
		{"ev": "asleep_ignored", "text": "is it raining", "seq": 8},
		{"ev": "asleep_ignored", "text": "nina was there too", "why": "her name, not addressed", "seq": 9},
		{"ev": "echo", "seq": 10, "text": "here is some jazz"},
		{"ev": "echo", "seq": 11, "text": "jazz", "overlap": true},
		{"ev": "surprises", "unseen": 2, "open": 5},
		{"ev": "persona", "artwork": "booth", "mood": "lively", "since": "2026-12-25T03:10:00+02:00", "moon": "full moon", "override": ""},
		{"ev": "persona", "artwork": "slate", "mood": "still", "since": "2026-12-25T03:40:00+02:00", "moon": "full moon", "override": "still"},
	}
	for _, e := range hers {
		body := maps.Clone(e)
		delete(body, "ev")
		var m proto.Message
		switch e["ev"] {
		case "interim":
			m = &panelv1.Interim{}
		case "heard":
			m = &panelv1.Heard{}
		case "asleep_ignored":
			m = &panelv1.Ignored{}
		case "echo":
			m = &panelv1.Echo{}
		case "surprises":
			m = &panelv1.Surprises{}
		case "persona":
			m = &panelv1.Mood{}
		}
		typedStrict(t, e["ev"].(string), body, m)
		h.emit(e)
	}
	var got []*panelv1.Event
	for range hers {
		e, err := evs.Recv()
		if err != nil {
			t.Fatalf("after %d of %d: %v", len(got), len(hers), err)
		}
		got = append(got, e)
	}
	if x := got[0].GetInterim(); x.GetSeq() != 7 || x.GetText() != "play some" {
		t.Errorf("the words so far: %v", got[0])
	}
	if x := got[1].GetHeard(); x.GetSeq() != 7 || x.GetText() != "play some jazz" || !x.GetTentative() || x.GetAfterEndMs() != 412 || x.GetLate() || x.GetInterim() {
		t.Errorf("the words as heard: %v", got[1])
	}
	if x, y := got[2].GetAsleepIgnored(), got[3].GetAsleepIgnored(); x.GetText() != "is it raining" || x.GetWhy() != "" || y.GetWhy() != "her name, not addressed" || y.GetSeq() != 9 {
		t.Errorf("heard while she slept: %v, %v", got[2], got[3])
	}
	if x, y := got[4].GetEcho(), got[5].GetEcho(); x.GetText() != "here is some jazz" || x.GetOverlap() || !y.GetOverlap() || y.GetSeq() != 11 {
		t.Errorf("her own voice heard back: %v, %v", got[4], got[5])
	}
	if x := got[6].GetSurprises(); x.GetUnseen() != 2 || x.GetOpen() != 5 {
		t.Errorf("her surprises' count: %v", got[6])
	}
	// her mood and its look, at each evaluation: the look her temperament chose, then the one a person pinned
	if x, y := got[7].GetMood(), got[8].GetMood(); x.GetArtwork() != "booth" || x.GetMood() != "lively" || x.GetSince() != "2026-12-25T03:10:00+02:00" ||
		x.GetMoon() != "full moon" || x.GetPinned() != "" || y.GetArtwork() != "slate" || y.GetMood() != "still" || y.GetPinned() != "still" {
		t.Errorf("her mood: %v, %v", got[7], got[8])
	}
	for i := 1; i < len(got); i++ { // in the order told, each with its number
		if got[i].GetSeq() <= got[i-1].GetSeq() {
			t.Errorf("event %d has number %d after %d", i, got[i].GetSeq(), got[i-1].GetSeq())
		}
	}
	// her flag in her state, for a view that opens now: typed, and with every key of her state still read strictly
	st, err := c.GetState(ctx)
	if err != nil || st.GetFacts().GetSurprises().GetUnseen() != 2 || st.GetFacts().GetSurprises().GetOpen() != 5 {
		t.Errorf("her state's facts: %v %v, want 2 unseen and 5 open", st.GetFacts(), err)
	}
	// her mood in her state, for a view that opens now: the last one told
	if mo := st.GetFacts().GetMood(); mo.GetArtwork() != "slate" || mo.GetMood() != "still" || mo.GetPinned() != "still" || mo.GetMoon() != "full moon" {
		t.Errorf("her state's mood: %v", mo)
	}
	typedStrict(t, "/api/state", projState(overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)), &panelv1.State{})
	// CONTROL: before any surprises event her state has none; and a host that runs no moods tells none: no mood
	_, _, c2 := both(t, &Web{})
	if st, err := c2.GetState(ctx); err != nil || st.GetFacts().GetSurprises() != nil || st.GetFacts().GetMood() != nil {
		t.Errorf("CONTROL: a panel told of no surprises and no mood: %v %v", st.GetFacts(), err)
	}
}

// The bubble around the person's words comes typed: every kind a web view of hers draws the microphone's bubble by
// (a voice begun and ended, a voice over hers, her name alone, no words, an aside, a typed line), each as her
// dialogue writes it, with its measures, of which the keys a view draws by are typed.
func TestTheBubbleAroundTheWordsComesTyped(t *testing.T) {
	h, _, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	// as internal/dialog/engine.go and pkg/dialogue write them
	hers := []map[string]any{
		{"ev": "vad_start", "seq": 3, "tentative": true, "floor": "HERs", "ref": 0.4, "confirmed": false, "confirm_ms": 0},
		{"ev": "barge_pause", "seq": 3, "ref": 0.4},
		{"ev": "vad_end", "seq": 3, "level_db": -31.5, "dur_s": 1.2, "voiced_s": 0.9, "pitched_s": 0.7, "forced": false, "ref": 0.4, "aec_ref": true, "confirmed": true, "confirm_ms": 180},
		{"ev": "barge_in", "seq": 3, "heard": "no, the other one", "novel": 4, "replying": true},
		{"ev": "phantom_name", "seq": 4, "text": "'Nina'", "interims": 0, "why": "no interim wrote it"},
		{"ev": "asleep_local", "seq": 5, "voiced_s": 0.3, "pitched_s": 0.1},
		{"ev": "bare_name", "seq": 6, "voiced_s": 0.5, "keyword": true},
		{"ev": "aside", "text": "pass me the map", "since_spoke_s": 14.2},
		{"ev": "aside", "on": true},
		{"ev": "typed", "text": "how far is it"},
	}
	for _, e := range hers {
		if !shown[e["ev"].(string)] {
			t.Fatalf("%s is not an event her pages are shown: the test tells nothing", e["ev"])
		}
		h.emit(e)
	}
	var got []*panelv1.Event
	for range hers {
		e, err := evs.Recv()
		if err != nil {
			t.Fatalf("after %d of %d: %v (the next is %v)", len(got), len(hers), err, hers[len(got)]["ev"])
		}
		got = append(got, e)
	}
	if x := got[0].GetVadStart(); x.GetSeq() != 3 || !x.GetTentative() {
		t.Errorf("a voice begins: %v", got[0])
	}
	if x := got[1].GetBargePause(); x.GetSeq() != 3 || got[1].GetBargePause() == nil {
		t.Errorf("a voice over hers: %v", got[1])
	}
	if x := got[2].GetVadEnd(); x.GetSeq() != 3 || got[2].GetVadEnd() == nil {
		t.Errorf("that voice ended: %v", got[2])
	}
	if x := got[3].GetBargeIn(); x.GetSeq() != 3 || x.GetHeard() != "no, the other one" {
		t.Errorf("the person spoke over her: %v", got[3])
	}
	if x, y := got[4].GetPhantomName(), got[5].GetAsleepLocal(); x.GetSeq() != 4 || y.GetSeq() != 5 {
		t.Errorf("no words: %v, %v", got[4], got[5])
	}
	if x := got[6].GetBareName(); x.GetSeq() != 6 {
		t.Errorf("her name alone: %v", got[6])
	}
	if x, y := got[7].GetAside(), got[8].GetAside(); x.GetText() != "pass me the map" || x.GetOn() || !y.GetOn() || y.GetText() != "" {
		t.Errorf("not for her: %v, %v", got[7], got[8])
	}
	if x := got[9].GetTyped(); x.GetText() != "how far is it" {
		t.Errorf("a typed line: %v", got[9])
	}
}

// A HOST'S CARD THAT ASKS COMES TYPED: its own event "card", a kind the host declares (shown, and kept with its
// conversation), with every key of the card as the host writes it: opened, answered by a press, withdrawn and opened
// again with the same card and generation. A view that opens later gets the cards with the conversation. A "card"
// event without a card is not typed (HTTP only), and what follows it still comes; a key of a card that the contract
// lacks is left out, as with every typed event (the host's own test reads its card with unknown keys refused).
// CONTROL: a host that does not declare the kind is told nothing of it.
func TestAHostsAskedCardComesTyped(t *testing.T) {
	h := newFakeHost()
	h.kinds = map[string]plugin.Kind{"card": {Shown: true, Convo: true}}
	w := &Web{Addr: "127.0.0.1:0", Grpc: "127.0.0.1:0"}
	runWeb(t, w, h)
	cc, err := grpc.NewClient(h.logged(t, "web", "grpc")["grpc"].(string), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	c := panelv1.NewPanelClient(cc)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs.Recv() // her status
	for h.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	card := func(state string, more map[string]any) map[string]any {
		v := map[string]any{"card": "confirm:q-7", "generation": "q-7", "kind": "confirm", "question": "Shall I open the window?",
			"options": []any{map[string]any{"id": "yes", "label": "Yes, this once"}, map[string]any{"id": "no", "label": "No"},
				map[string]any{"id": "always", "label": "Always for this", "detail": "the rear window", "ticked": true}},
			"opened": 1798100000.5, "until": 1798100120.5, "state": state}
		for k, x := range more {
			v[k] = x
		}
		return map[string]any{"ev": "card", "card": v}
	}
	hers := []map[string]any{
		card("open", map[string]any{"to": []any{"owner"}, "none": "None of these", "multiple": true, "done": "Done"}),
		card("withdrawn", nil),
		card("open", nil),
		{"ev": "card"}, // no card: not typed
		card("open", map[string]any{"colour": "red"}), // a key the contract lacks: typed without it
		card("answered", map[string]any{"chosen": "yes", "by": "tapped", "chosen_set": []any{"yes", "always"}}),
	}
	for _, e := range hers {
		h.emit(e)
	}
	var got []*panelv1.AskedCard
	for len(got) < 5 {
		e, err := evs.Recv()
		if err != nil {
			t.Fatalf("after %d of 5 cards: %v", len(got), err)
		}
		if e.GetCard() == nil {
			t.Fatalf("an event that is no card: %v", e)
		}
		if e.GetSeq() == 0 || e.GetRun() == "" {
			t.Errorf("a card without its number or run: %v", e)
		}
		got = append(got, e.GetCard())
	}
	a := got[0]
	if a.GetCard() != "confirm:q-7" || a.GetGeneration() != "q-7" || a.GetKind() != "confirm" || a.GetQuestion() != "Shall I open the window?" ||
		a.GetState() != "open" || a.GetOpened() != 1798100000.5 || a.GetUntil() != 1798100120.5 || a.GetNone() != "None of these" ||
		!a.GetMultiple() || a.GetDone() != "Done" || len(a.GetTo()) != 1 || a.GetTo()[0] != "owner" {
		t.Errorf("the card opened: %v", a)
	}
	if o := a.GetOptions(); len(o) != 3 || o[0].GetId() != "yes" || o[0].GetLabel() != "Yes, this once" || o[1].GetId() != "no" ||
		o[2].GetId() != "always" || o[2].GetDetail() != "the rear window" || !o[2].GetTicked() || o[0].GetTicked() {
		t.Errorf("its options: %v", a.GetOptions())
	}
	if got[1].GetState() != "withdrawn" || got[2].GetState() != "open" || got[2].GetCard() != a.GetCard() || got[2].GetGeneration() != a.GetGeneration() {
		t.Errorf("withdrawn and open again: %v, %v", got[1], got[2])
	}
	if x := got[3]; x.GetState() != "open" || x.GetQuestion() != a.GetQuestion() {
		t.Errorf("a card with a key the contract lacks: %v", x)
	}
	if x := got[4]; x.GetState() != "answered" || x.GetChosen() != "yes" || x.GetBy() != "tapped" || len(x.GetChosenSet()) != 2 || x.GetChosenSet()[1] != "always" {
		t.Errorf("answered: %v", x)
	}
	// its keys are the host's JSON keys, also the one of two words (a gRPC view that writes the card as JSON reads
	// chosen_set, as a web view does)
	if b, err := protojson.Marshal(got[4]); err != nil || !strings.Contains(string(b), `"chosen_set"`) || strings.Contains(string(b), "chosenSet") {
		t.Errorf("the card as JSON: %s (%v)", b, err)
	}
	// a view that opens later: the cards with the conversation, the typed ones
	conv, err := c.GetConversation(context.Background())
	if err != nil || len(conv.GetEvents()) != 5 || conv.GetEvents()[4].GetCard().GetState() != "answered" || conv.GetEvents()[0].GetCard().GetState() != "open" {
		t.Errorf("the conversation: %v %v", conv, err)
	}
	// CONTROL: a host that declares no such kind
	bare, _, bc := both(t, &Web{})
	bevs, err := bc.Stream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bevs.Recv()
	for bare.subscribers() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	bare.emit(card("open", nil))
	bare.emit(map[string]any{"ev": "typed", "text": "after it"})
	if e, err := bevs.Recv(); err != nil || e.GetCard() != nil || e.GetTyped().GetText() != "after it" {
		t.Errorf("CONTROL: a host that declares no card kind was told %v (%v)", e, err)
	}
	if conv, _ := bc.GetConversation(context.Background()); len(conv.GetEvents()) != 0 {
		t.Errorf("CONTROL: its conversation: %v", conv)
	}
}

// Words heard for a field (dictation) and the hearing's change of owner are typed, and her status says who hears.
func TestDictationIsTyped(t *testing.T) {
	d := typedEvent(map[string]any{"ev": "dictated", "seq": 7, "text": "Radio Paradise", "final": true, "t": 1}).GetDictated()
	if d.GetSeq() != 7 || d.GetText() != "Radio Paradise" || !d.GetFinal() {
		t.Errorf("dictated: %v", d)
	}
	if p := typedEvent(map[string]any{"ev": "dictated", "seq": 7, "text": "Radio", "final": false}).GetDictated(); p == nil || p.GetFinal() || p.GetText() != "Radio" {
		t.Errorf("a partial: %v", p)
	}
	c := typedEvent(map[string]any{"ev": "dictation", "on": false, "to": "nobody", "why": "asked"}).GetDictation()
	if c == nil || c.GetOn() || c.GetTo() != "nobody" || c.GetWhy() != "asked" {
		t.Errorf("dictation: %v", c)
	}
	typed := func(st plugin.Status) *panelv1.Status { // as her panel's stream and its Do answer do: her JSON, read
		b, _ := json.Marshal(st)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		out := &panelv1.Status{}
		if err := read(m, out); err != nil {
			t.Fatalf("her status %s is not read: %v", b, err)
		}
		return out
	}
	if s := typed(plugin.Status{Dictating: true}); !s.GetDictating() || s.GetHeardNone() {
		t.Errorf("her status while a field is dictated to: %v", s)
	}
	if s := typed(plugin.Status{HeardNone: true}); s.GetDictating() || !s.GetHeardNone() {
		t.Errorf("her status while nobody hears: %v", s)
	}
	// why she does not hear, in the host's words; absent when the host says nothing of it
	if s := typed(plugin.Status{Deaf: "The device has taken the microphone."}); s.GetDeaf() != "The device has taken the microphone." || s.GetEars() != "" {
		t.Errorf("her status while the host says why she does not hear: %v", s)
	}
	if b, _ := json.Marshal(plugin.Status{}); strings.Contains(string(b), "deaf") {
		t.Errorf("a status with nothing said of it carries the key: %s", b)
	}
}

// A bare stop done (dialog.Config.StopDone: no turn to her mind) is the person's line as a turn's is: typed as Turn with
// its words, not a note, on the stream and in the conversation a view starting takes; no reply of hers follows it.
// CONTROL: its why and seq are not the line.
func TestAStopDoneIsThePersonsLine(t *testing.T) {
	ev := typedEvent(map[string]any{"ev": "stop_done", "seq": 3, "text": "Stop.", "why": "it cut her voice"})
	if tn := ev.GetTurn(); tn == nil || tn.GetText() != "Stop." || tn.GetNote() || tn.GetContext() != "" {
		t.Fatalf("stop_done typed: %v", ev)
	}
	h, _, c := both(t, &Web{})
	h.emit(map[string]any{"ev": "turn", "turn": 1, "text": "Nina, what is the weather tomorrow?"})
	h.emit(map[string]any{"ev": "stop_done", "seq": 3, "text": "Stop.", "why": "it cut her voice"})
	var conv *panelv1.Events
	for i := 0; i < 100; i++ {
		if conv, _ = c.GetConversation(context.Background()); len(conv.GetEvents()) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e := conv.GetEvents(); len(e) != 2 || e[1].GetTurn().GetText() != "Stop." {
		t.Fatalf("the conversation: %v", conv)
	}
}
