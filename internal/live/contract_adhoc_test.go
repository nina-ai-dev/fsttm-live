package live

// Contract tests of the pre-release ad hoc review (s-26f4fca4, 2 January 2027), each in English, German and Romanian.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// F1: when her mind cannot be reached, that is an event of its own, never words of hers: no MindSaid comes for the
// turn, whatever its language (a reminder's turn counted as delivered by those words was dropped). Who words it is
// the engine's, tested there.
func TestContractAMindErrorIsNoReplyOfHers(t *testing.T) {
	was := DialWait
	DialWait = 200 * time.Millisecond
	defer func() { DialWait = was }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	for _, c := range []struct{ lang, turn string }{
		{"en", "NOTE (urgent): The tea timer is up."},
		{"de", "NOTE (urgent): Der Tee-Timer ist abgelaufen."},
		{"ro", "NOTE (urgent): Cronometrul pentru ceai a expirat."},
	} {
		t.Run(c.lang, func(t *testing.T) {
			out := make(chan MindEvent, 16)
			m := &TextMind{URL: srv.URL, Model: "local", Out: out, dial: blackHole}
			if _, err := m.Turn(context.Background(), c.turn); err != nil {
				return // refused at once: no words of hers either
			}
			deadline := time.After(3 * time.Second)
			for {
				select {
				case e := <-out:
					if e.Kind == MindSaid {
						t.Fatalf("a mind error came as her words: %q", e.Text)
					}
				case <-deadline:
					return
				}
			}
		})
	}
}

// CONTROL of F1: a mind that answers gives her words as MindSaid, in each language: the contract is not met by
// saying nothing.
func TestContractControlAMindThatAnswersIsHerReply(t *testing.T) {
	for _, c := range []struct{ lang, reply string }{
		{"en", "The tea timer is up."}, {"de", "Der Tee-Timer ist abgelaufen."}, {"ro", "Cronometrul pentru ceai a expirat."},
	} {
		t.Run(c.lang, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"` + c.reply + `"},"finish_reason":"stop"}]}`))
			}))
			defer srv.Close()
			out := make(chan MindEvent, 16)
			m := &TextMind{URL: srv.URL, Model: "local", Out: out}
			if err := m.Connect(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Turn(context.Background(), "NOTE (urgent): "+c.reply); err != nil {
				t.Fatal(err)
			}
			deadline := time.After(3 * time.Second)
			for {
				select {
				case e := <-out:
					if e.Kind == MindSaid {
						if e.Text != c.reply {
							t.Fatalf("said %q, want %q", e.Text, c.reply)
						}
						return
					}
				case <-deadline:
					t.Fatal("her answer never came as her words")
				}
			}
		})
	}
}
