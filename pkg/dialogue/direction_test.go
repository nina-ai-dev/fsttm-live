package dialogue

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// syncBuilder: lines written from the dialogue's goroutines.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuilder) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Where a voice came from, through the whole dialogue (no microphone, no sound; the utterance is put in as its
// detector would): a turn's event has it for SubscribePrivate alone. It is in no line, in no ordinary subscriber's event
// of any kind (her panel is one), and in nothing her mind is sent. CONTROL: with no Direction nobody has it.
func TestWhereAVoiceCameFromGoesToOneSubscriberAlone(t *testing.T) {
	for _, known := range []bool{true, false} {
		var sent syncBuilder
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			sent.Write(b)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"All right."},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()
		dir := t.TempDir()
		charter, conf := filepath.Join(dir, "charter.md"), filepath.Join(dir, "nina.yaml")
		if err := os.WriteFile(charter, []byte("You are Nina."), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(conf, []byte("charter: "+charter+"\nmodels:\n  mind: openai:fake\n  mind_url: "+srv.URL+"/v1/chat/completions\naudio:\n  device: none\nprefs:\n  voice: false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(conf)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		var lines syncBuilder
		log := NewEvents(&lines)
		n, err := New(ctx, cfg, log, Tools{})
		if err != nil {
			t.Fatal(err)
		}
		answered := make(chan bool, 1)
		if known {
			n.Direction = func(context.Context, time.Time, time.Time) (float64, bool) {
				defer func() { answered <- true }()
				return 217.25, true
			}
		}
		plain, done := n.Subscribe()
		defer done()
		private, donePrivate := n.SubscribePrivate()
		defer donePrivate()
		go n.Run(ctx)
		n.Engine.Vad <- audio.Event{Kind: audio.Start}
		n.Engine.Vad <- audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond}
		if known {
			select {
			case <-answered:
				time.Sleep(50 * time.Millisecond)
			case <-time.After(5 * time.Second):
				t.Fatal("the host was not asked")
			}
		} else {
			time.Sleep(100 * time.Millisecond)
		}
		n.Engine.Heard <- live.Heard{Seq: 1, Text: "Nina, go a bit slower", Final: true}
		until := func(c <-chan map[string]any, kind string, all *[]map[string]any) map[string]any {
			for {
				select {
				case e := <-c:
					*all = append(*all, e)
					if e["ev"] == kind {
						return e
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("no %s: %s", kind, lines.String())
				}
			}
		}
		var seen, whole []map[string]any
		until(plain, "reply_done", &seen)
		turn := until(private, "turn", &whole)
		if deg := turn[FromField]; known && deg != 217.25 || !known && deg != nil || turn["text"] != "Nina, go a bit slower" {
			t.Errorf("known %v: the private turn: %v", known, turn)
		}
		b, _ := json.Marshal(seen)
		for where, text := range map[string]string{"the lines": lines.String(), "an ordinary subscriber": string(b), "her mind": sent.String()} {
			if !strings.Contains(text, "go a bit slower") {
				t.Errorf("CONTROL: %s has no turn: %.300s", where, text)
			}
			if strings.Contains(text, FromField) || strings.Contains(text, "217.25") {
				t.Errorf("%s has where the voice came from: %s", where, text)
			}
		}
		stop()
	}
}
