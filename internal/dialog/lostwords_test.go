package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// CONTROL of the lost stop: interim and final both her name alone: nothing is put back, in each language.
func TestNameAloneThroughoutStaysTheName(t *testing.T) {
	for _, c := range []struct{ lang, interim, final string }{
		{"en", "Nina", "Nina."}, {"de", "Nina,", "Nina."}, {"ro", "Nina!", "Nina."},
	} {
		t.Run(c.lang, func(t *testing.T) {
			r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
			r.e.Program(true)
			r.e.onVad(audio.Event{Kind: audio.Start})
			s := r.e.seq
			r.e.onHeard(live.Heard{Seq: s, Text: c.interim})
			r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
			r.e.onHeard(live.Heard{Seq: s, Text: c.final, Final: true})
			if len(r.mind.turns) != 1 || r.mind.turns[0] != c.final || r.has("name_alone_final") {
				t.Fatalf("want the final %q alone, she got %q", c.final, r.mind.turns)
			}
		})
	}
}
