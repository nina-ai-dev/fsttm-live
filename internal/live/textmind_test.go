package live

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
