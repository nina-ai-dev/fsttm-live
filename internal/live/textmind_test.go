package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genai"
)

// The model busy (429, Gemini's "high demand"): the turn goes to the next model, and the answer is said.
// A model that is wrong (400) is not passed over: its error is hers.
func TestTheTextMindFallsBackWhenItsModelIsBusy(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		asked = append(asked, b.Model)
		mu.Unlock()
		switch b.Model {
		case "busy":
			w.WriteHeader(http.StatusTooManyRequests) // Gemini's own shape: a list, not an object
			_, _ = w.Write([]byte(`[{"error":{"code":429,"message":"RESOURCE_EXHAUSTED"}}]`))
		case "hangs":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		case "wrong":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad request"}}`))
		default:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello from ` + b.Model + `"}}]}`))
		}
	}))
	defer srv.Close()
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("GEMINI_API_KEY=test\n"), 0o600)
	var logged []string
	m := &TextMind{URL: srv.URL, Model: "busy", Fallbacks: []string{"ok"}, KeyFile: key,
		Log: func(k string, _ map[string]any) { logged = append(logged, k) }}
	_ = m.Connect(context.Background())
	out, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}})
	if err != nil || out["content"] != "hello from ok" {
		t.Fatalf("busy → next: %v %v", out, err)
	}
	if len(asked) != 2 || asked[0] != "busy" || asked[1] != "ok" || logged[len(logged)-1] != "mind_fallback" {
		t.Fatalf("asked %v, logged %v", asked, logged)
	}
	asked = nil // a model that hangs is left for the next one, while there is a next one
	TryWait = 100 * time.Millisecond
	m.Model = "hangs"
	if out, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err != nil || out["content"] != "hello from ok" {
		t.Fatalf("hangs → next: %v %v (asked %v)", out, err, asked)
	}
	asked = nil
	m.Model = "wrong"
	if _, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err == nil || len(asked) != 1 {
		t.Fatalf("a wrong request is not passed over: %v, asked %v", err, asked)
	}
}

func TestAStageDirectionIsNotSaid(t *testing.T) {
	for s, want := range map[string]bool{"(The narration speaks for itself.)": true, "(quiet)": true,
		"Done (the lamp).": false, "It is off (you asked) and stays off (for now).": false} {
		if stageDirection(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

func TestTextMindExpiresAToolAndDropsTheIncompleteExchange(t *testing.T) {
	const oldQuestion = "the unfinished question"
	const nextQuestion = "the next question"
	const previousAnswer = "the previous answer"
	requests := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		message, _ := body.Messages[len(body.Messages)-1]["content"].(string)
		if strings.Contains(message, oldQuestion) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"stalled","function":{"name":"lookup","arguments":"{}"}}]}}]}`))
			return
		}
		all, _ := json.Marshal(body.Messages)
		requests <- string(all)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"fresh answer"}}]}`))
	}))
	defer server.Close()
	start := time.Now()
	var elapsed atomic.Int64
	clock := Now
	Now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	t.Cleanup(func() { Now = clock })
	begun := make(chan struct{})
	cancelled := make(chan struct{})
	out := make(chan MindEvent, 8)
	m := &TextMind{
		URL: server.URL, Model: "test", connected: true, key: "test", Out: out, cancelled: make(map[int]bool),
		history: []map[string]any{{"role": "user", "content": "previous question"}, {"role": "assistant", "content": previousAnswer}},
		Funcs: map[string]ToolFunc{"lookup": func(ctx context.Context, _ map[string]any) map[string]any {
			close(begun)
			<-ctx.Done()
			close(cancelled)
			return map[string]any{"result": "late result"}
		}},
	}
	id, err := m.Turn(context.Background(), oldQuestion)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-begun:
	case <-time.After(time.Second):
		t.Fatal("tool did not start")
	}
	elapsed.Store(int64(45 * time.Second))
	if _, expired := m.Expire(id, start, 0); !expired {
		t.Fatal("the stalled tool survived its deadline")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("tool context was not cancelled")
	}
	succeeding, err := m.Turn(context.Background(), nextQuestion)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-requests:
		if strings.Contains(request, oldQuestion) || strings.Contains(request, "late result") ||
			strings.Contains(request, "tool_calls") || !strings.Contains(request, previousAnswer) ||
			!strings.Contains(request, nextQuestion) {
			t.Fatalf("the next request has the wrong history: %s", request)
		}
	case <-time.After(time.Second):
		t.Fatal("the next turn did not reach the model")
	}
	for _, kind := range []MindKind{MindTool, MindSaid, MindDone} {
		select {
		case e := <-out:
			if e.Kind != kind || (kind != MindTool && e.Turn != succeeding) {
				t.Fatalf("unexpected event after timeout: %+v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("the next reply did not complete")
		}
	}
}

// A text mind with no key file (a server that asks for none: models.mind_url) connects, and sends no Authorization.
func TestATextMindWithoutAKeySendsNone(t *testing.T) {
	var auth atomic.Value
	auth.Store("unset")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	m := &TextMind{URL: srv.URL, Model: "local"}
	if err := m.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if out, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err != nil || out["content"] != "hello" {
		t.Fatalf("got %v %v", out, err)
	}
	if a := auth.Load(); a != "" {
		t.Fatalf("Authorization %q sent without a key", a)
	}
}

// reasoning_effort goes to the model only when it is set (models.mind_effort): a server that does not know it is
// asked as before.
func TestTheTextMindSendsItsEffortOnlyWhenSet(t *testing.T) {
	var mu sync.Mutex
	var sent []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		sent = append(sent, b)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	}))
	defer srv.Close()
	for _, effort := range []string{"", "low"} {
		m := &TextMind{URL: srv.URL, Model: "m", Effort: effort}
		_ = m.Connect(context.Background())
		if _, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if _, has := sent[0]["reasoning_effort"]; has || sent[1]["reasoning_effort"] != "low" {
		t.Fatalf("sent %v", sent)
	}
}

// enumMind: a text mind with one tool, "move", whose "kind" is declared as one of up or down, and a server that answers
// each request with answers[i] (the last one again after), and records each request's messages.
func enumMind(t *testing.T, answers ...string) (*TextMind, *[]string, *[]map[string]any, *[]string, chan MindEvent) {
	t.Helper()
	var mu sync.Mutex
	requests, called, logged := &[]string{}, &[]map[string]any{}, &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Messages []map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&b)
		all, _ := json.Marshal(b.Messages)
		mu.Lock()
		*requests = append(*requests, string(all))
		i := len(*requests) - 1
		mu.Unlock()
		if i >= len(answers) {
			i = len(answers) - 1
		}
		if strings.HasPrefix(answers[i], "500 ") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(strings.TrimPrefix(answers[i], "500 ")))
			return
		}
		_, _ = w.Write([]byte(answers[i]))
	}))
	t.Cleanup(srv.Close)
	out := make(chan MindEvent, 16)
	decl := &genai.FunctionDeclaration{Name: "move", ParametersJsonSchema: map[string]any{"type": "object",
		"properties": map[string]any{"kind": map[string]any{"type": "string", "enum": []any{"up", "down"}}, "how": map[string]any{"type": "string"}}}}
	m := &TextMind{URL: srv.URL, Model: "test", connected: true, Out: out, cancelled: map[int]bool{},
		Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{decl}}},
		Funcs: map[string]ToolFunc{"move": func(_ context.Context, args map[string]any) map[string]any {
			mu.Lock()
			*called = append(*called, args)
			mu.Unlock()
			return map[string]any{"status": "done"}
		}},
		Log: func(k string, f map[string]any) {
			mu.Lock()
			*logged = append(*logged, fmt.Sprintf("%v %v %v", k, f["field"], f["asked_again"]))
			mu.Unlock()
		}}
	return m, requests, called, logged, out
}

func callOf(kind string) string {
	return `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"move","arguments":"{\"kind\":\"` + kind + `\",\"how\":\"slowly\"}"}}]}}]}`
}

const saidOK = `{"choices":[{"message":{"role":"assistant","content":"moved"}}]}`

func waitDone(t *testing.T, out chan MindEvent) (said string) {
	t.Helper()
	for {
		select {
		case e := <-out:
			if e.Kind == MindSaid {
				said = e.Text
			}
			if e.Kind == MindDone {
				return said
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the turn did not end")
		}
	}
}

// A call with a value outside its declared enum goes neither to the tool nor into the history: the same place is asked
// again with one line naming the allowed values, for that round only, and the call put right is the one made.
func TestTheTextMindAsksAgainForAValueOutsideItsEnum(t *testing.T) {
	m, requests, called, logged, out := enumMind(t, callOf("lift"), callOf("up"), saidOK)
	if _, err := m.Turn(context.Background(), "raise it"); err != nil {
		t.Fatal(err)
	}
	if said := waitDone(t, out); said != "moved" {
		t.Fatalf("said %q", said)
	}
	if len(*called) != 1 || (*called)[0]["kind"] != "up" {
		t.Fatalf("the tool got %v", *called)
	}
	line := "In your call of move, kind must be exactly one of: up, down."
	if len(*requests) != 3 || !strings.Contains((*requests)[1], line) || strings.Contains((*requests)[2], line) ||
		strings.Contains((*requests)[2], `lift`) {
		t.Fatalf("requests %q", *requests)
	}
	if !strings.Contains(strings.Join(*logged, ";"), "mind_enum_slip kind 1") {
		t.Fatalf("logged %v", *logged)
	}
}

// Still outside it after EnumAsks: the call goes on as before, and the tool (its rules) judges it.
func TestTheTextMindLetsAStillWrongValueThroughAfterTwoAsks(t *testing.T) {
	m, requests, called, logged, out := enumMind(t, callOf("lift"), callOf("lift"), callOf("lift"), saidOK)
	if _, err := m.Turn(context.Background(), "raise it"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, out)
	if len(*called) != 1 || (*called)[0]["kind"] != "lift" || len(*requests) != 4 {
		t.Fatalf("the tool got %v after %d requests", *called, len(*requests))
	}
	if j := strings.Join(*logged, ";"); !strings.Contains(j, "mind_enum_slip kind 2") || strings.Contains(j, "mind_enum_slip kind 3") {
		t.Fatalf("logged %v", *logged)
	}
}

// Asked again, the model dropped the call and only spoke as if it were done ("I've set a reminder…" with nothing set,
// SITL 2026-12-29): that answer is not taken; the call goes on as it was and the tool's own rules judge it. CONTROL:
// a call put right on the ask is the one carried.
func TestTheTextMindKeepsTheCallWhenAskedAgainItOnlySpeaks(t *testing.T) {
	const claims = `{"choices":[{"message":{"role":"assistant","content":"I've done it."}}]}`
	m, requests, called, logged, out := enumMind(t, callOf("lift"), claims, saidOK)
	if _, err := m.Turn(context.Background(), "raise it"); err != nil {
		t.Fatal(err)
	}
	if said := waitDone(t, out); said != "moved" || len(*called) != 1 || (*called)[0]["kind"] != "lift" || len(*requests) != 3 {
		t.Fatalf("said %q; the tool got %v after %d requests", said, *called, len(*requests))
	}
	if j := strings.Join(*logged, ";"); !strings.Contains(j, "mind_enum_dropped") {
		t.Fatalf("logged %v", *logged)
	}
	m, _, called, _, out = enumMind(t, callOf("lift"), callOf("up"), saidOK)
	if _, err := m.Turn(context.Background(), "raise it"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, out)
	if len(*called) != 1 || (*called)[0]["kind"] != "up" {
		t.Fatalf("CONTROL: the call put right: the tool got %v", *called)
	}
}

// The server could not read the call its model wrote (ollama's 500): the same model is asked once more; broken again,
// the turn ends as before.
func TestTheTextMindAsksOnceMoreAfterABrokenToolCall(t *testing.T) {
	broken := `500 {"error":{"message":"error parsing tool call: raw='{\"kind\":\"up\",\"how\":[]\"}', err=invalid character","type":"api_error"}}`
	m, requests, _, _, out := enumMind(t, broken, saidOK)
	if _, err := m.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if said := waitDone(t, out); said != "moved" || len(*requests) != 2 {
		t.Fatalf("said %q after %d requests", said, len(*requests))
	}
	m, requests, _, _, out = enumMind(t, broken, broken, saidOK)
	if _, err := m.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if said := waitDone(t, out); said != "Sorry, I can't think right now." || len(*requests) != 2 {
		t.Fatalf("broken twice: said %q after %d requests", said, len(*requests))
	}
}

// blackHole: a network whose packets vanish (a tunnel, a modem with no signal): a dial waits until it is given up.
func blackHole(ctx context.Context, network, addr string) (net.Conn, error) {
	<-ctx.Done()
	return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()}
}

// With the network gone her "I can't think" comes within her reply's time, she is not connected (her status says why),
// and she is tried again until a dial goes through (2 January 2027: a test guest with its way out dropped answered
// nothing; her bar said "here").
func TestATextMindWithTheNetworkGoneSaysSoInTimeAndComesBack(t *testing.T) {
	was := DialWait
	DialWait = 200 * time.Millisecond
	defer func() { DialWait = was }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	out := make(chan MindEvent, 16)
	m := &TextMind{URL: srv.URL, Model: "local", Out: out, dial: blackHole}
	if err := m.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if _, err := m.Turn(context.Background(), "How warm is it?"); err != nil {
		t.Fatal(err)
	}
	said := ""
	for said == "" {
		select {
		case e := <-out:
			if e.Kind == MindSaid {
				said = e.Text
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing said within 5 s with the network gone")
		}
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("said after %v: her reply has ended long before", took)
	}
	if said != "Sorry, I can't think right now." { // no words of the host's: her own
		t.Fatalf("said %q", said)
	}
	if m.Connected() {
		t.Fatal("connected with its server not dialled: her status would say she is here")
	}
	if err := m.Connect(context.Background()); err == nil || m.Connected() {
		t.Fatalf("Connect with the network still gone: %v, connected %v", err, m.Connected())
	}
	m.mu.Lock()
	m.dial = nil // the network is back
	m.mu.Unlock()
	if err := m.Connect(context.Background()); err != nil || !m.Connected() {
		t.Fatalf("Connect with the network back: %v, connected %v", err, m.Connected())
	}
	if o, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err != nil || o["content"] != "hello" {
		t.Fatalf("after: %v %v", o, err)
	}
}

// A server that answers with an error is reached: she stays connected (a key refused is not "no internet").
func TestATextMindWhoseServerRefusesStaysConnected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	m := &TextMind{URL: srv.URL, Model: "local"}
	if err := m.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.chat(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}); err == nil {
		t.Fatal("a refusal came back as an answer")
	}
	if !m.Connected() {
		t.Fatal("not connected after a refusal: her bar would say no internet")
	}
}

// The host's words for it, in the first turn too: the car's "I can't reach the internet…" (2 January 2027: the first
// turn with the network gone said "Sorry, I can't think right now."). CONTROL: a server that refuses is reached: her own.
func TestATextMindSaysTheHostsWordsWhenItsServerIsNotDialled(t *testing.T) {
	was := DialWait
	DialWait = 200 * time.Millisecond
	defer func() { DialWait = was }()
	host := func(error) string { return "No internet here." }
	say := func(m *TextMind, out chan MindEvent) string {
		if err := m.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Turn(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case e := <-out:
				if e.Kind == MindSaid {
					return e.Text
				}
			case <-time.After(5 * time.Second):
				t.Fatal("nothing said")
			}
		}
	}
	out := make(chan MindEvent, 16)
	if got := say(&TextMind{URL: "http://192.0.2.1:9/v1", Model: "local", Out: out, dial: blackHole, Unreached: host}, out); got != "No internet here." {
		t.Fatalf("not dialled: %q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	out2 := make(chan MindEvent, 16)
	if got := say(&TextMind{URL: srv.URL, Model: "local", Out: out2, Unreached: host}, out2); got != "Sorry, I can't think right now." {
		t.Fatalf("CONTROL, refused: %q", got)
	}
}
