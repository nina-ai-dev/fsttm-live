package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The conversation's events are kept for a screen starting (the turns and her replies, 120 at most, oldest first);
// nothing else is.
func TestTheConversationIsKept(t *testing.T) {
	w := &Web{}
	w.keep("turn", map[string]any{"text": "What's the weather like?"})
	w.keep("said", map[string]any{"text": "Minus"}) // a piece of her reply: its reply_done has it whole
	w.keep("tool", map[string]any{"name": "weather"})
	w.keep("reply_done", map[string]any{"said": "Minus four."})
	rec := httptest.NewRecorder()
	w.conversation(rec, httptest.NewRequest("GET", "/api/conversation", nil))
	var got []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["text"] != "What's the weather like?" || got[1]["said"] != "Minus four." || got[0]["at"] == nil {
		t.Fatalf("the conversation: %v", got)
	}
	for i := 0; i < 200; i++ {
		w.keep("turn", map[string]any{"text": "x"})
	}
	if len(w.convo) != 120 || w.convo[119]["text"] != "x" {
		t.Fatalf("kept %d", len(w.convo))
	}
}

// What a screen shows is kept for the next one, dated; a body too large or not JSON changes nothing.
func TestTheScreenIsKept(t *testing.T) {
	w := &Web{}
	rec := httptest.NewRecorder()
	w.setScreen(rec, httptest.NewRequest("POST", "/api/screen", strings.NewReader(`{"open":"weather","glyphs":["weather"]}`)))
	if rec.Code != 200 || w.screen["open"] != "weather" || w.screen["at"] == nil {
		t.Fatalf("%d %v", rec.Code, w.screen)
	}
	for _, body := range []string{"not json", `{"x":"` + strings.Repeat("a", 70<<10) + `"}`} {
		rec = httptest.NewRecorder()
		w.setScreen(rec, httptest.NewRequest("POST", "/api/screen", strings.NewReader(body)))
		if rec.Code == 200 || w.screen["open"] != "weather" {
			t.Errorf("%.20q: %d, kept %v", body, rec.Code, w.screen["open"])
		}
	}
}
