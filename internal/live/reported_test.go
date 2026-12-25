package live

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// seenSession: a voice session that keeps what a turn sent.
type seenSession struct {
	testVoiceSession
	turns [][]string
}

func (s *seenSession) SendClientContent(in genai.LiveClientContentInput) error {
	var texts []string
	for _, c := range in.Turns {
		for _, p := range c.Parts {
			texts = append(texts, p.Text)
		}
	}
	s.turns = append(s.turns, texts)
	return nil
}

const carsHeading = "CAR (reported by the car's systems since your last turn; for you, not to announce):"

// THE HEADING OVER WHAT WAS REPORTED IS THE HOST'S TO SAY (a car is no home: its model was told "HOME (reported by the
// home's systems ...)" over the car's own state). A voice given a heading tells what was reported under it, and the
// default's words are nowhere in the turn; given none, under the default, as before. CONTROL: with nothing reported
// there is no heading at all.
func TestAVoiceTellsWhatWasReportedUnderItsHostsHeading(t *testing.T) {
	for given, want := range map[string]string{carsHeading: carsHeading, "": Reported, "  ": Reported} {
		s := &seenSession{}
		v := &Voice{sess: s, gen: 1, Reported: given, Out: make(chan MindEvent, 4), Log: func(string, map[string]any) {}}
		v.Context("the cabin is at 21 degrees")
		if _, err := v.Turn(context.Background(), "Is it warm?"); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Turn(context.Background(), "And now?"); err != nil { // CONTROL: nothing reported since
			t.Fatal(err)
		}
		if len(s.turns) != 2 || len(s.turns[0]) != 2 {
			t.Fatalf("given %q: sent %q", given, s.turns)
		}
		first := s.turns[0][0]
		if !strings.Contains(first, "\n"+want+"\nthe cabin is at 21 degrees") {
			t.Errorf("given %q: the turn's context is %q; want what was reported under %q", given, first, want)
		}
		if want != Reported && (strings.Contains(first, "HOME") || strings.Contains(first, "home's")) {
			t.Errorf("given %q: the default's words are in the turn: %q", given, first)
		}
		if again := strings.Join(s.turns[1], "\n"); strings.Contains(again, "reported by") {
			t.Errorf("CONTROL, nothing reported: a heading all the same: %q", again)
		}
	}
}

// The same for a mind without a voice (a text model): what was reported goes with the person's words, under the host's
// heading or the default.
func TestATextMindTellsWhatWasReportedUnderItsHostsHeading(t *testing.T) {
	for given, want := range map[string]string{carsHeading: carsHeading, "": Reported} {
		asked := make(chan string, 4)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			json.Unmarshal(b, &req)
			for i := len(req.Messages) - 1; i >= 0; i-- {
				if req.Messages[i].Role == "user" {
					s, _ := req.Messages[i].Content.(string)
					asked <- s
					break
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"yes"},"finish_reason":"stop"}]}`))
		}))
		m := &TextMind{URL: srv.URL, Model: "local", Reported: given, Out: make(chan MindEvent, 16), Log: func(string, map[string]any) {}}
		m.Context("the cabin is at 21 degrees")
		if _, err := m.Turn(context.Background(), "Is it warm?"); err != nil {
			t.Fatal(err)
		}
		select {
		case user := <-asked:
			if !strings.Contains(user, "\n"+want+"\nthe cabin is at 21 degrees") || !strings.HasSuffix(user, "Is it warm?") {
				t.Errorf("given %q: the model was told %q; want what was reported under %q, then the person's words", given, user, want)
			}
			if want != Reported && strings.Contains(user, "HOME") {
				t.Errorf("given %q: the default's words are in it: %q", given, user)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("given %q: the model was not asked", given)
		}
		srv.Close()
	}
}

// The config's default line is the engine's own, and a host's line is kept (dialog.words.reported).
func TestTheConfigsHeadingIsTheEnginesUnlessTheHostSaysItsOwn(t *testing.T) {
	if got := (config.Words{}).Or(config.DefaultWords).Reported; got != Reported {
		t.Errorf("the config's default heading %q is not the engine's %q", got, Reported)
	}
	if got := (config.Words{Reported: carsHeading}).Or(config.DefaultWords).Reported; got != carsHeading {
		t.Errorf("a host's heading became %q", got)
	}
}
