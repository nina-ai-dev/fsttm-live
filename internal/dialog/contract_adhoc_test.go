package dialog

// Contract tests of the pre-release ad hoc review (s-26f4fca4, 2 January 2027): each expectation in English, German
// and Romanian. A case that holds in English alone is red: her words are never an English list in Go.

import (
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// languages: the same stop said three ways, asleep, with a program playing; the final transcript keeps her name and
// loses the rest.
var stopSaid = []struct{ lang, interim, final string }{
	{"en", "Nina, stop the video", "Nina."},
	{"de", "Nina, stopp das Video", "Nina."},
	{"ro", "Nina, oprește videoclipul", "Nina."},
}

// F3: a stop heard in the interim words and lost in the final goes to her mind as the words that were heard, in their
// language; the host names no player ("radio") the person did not name.
func TestContractALostStopGoesToHerAsTheWordsHeard(t *testing.T) {
	for _, c := range stopSaid {
		t.Run(c.lang, func(t *testing.T) {
			r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
			r.e.Program(true)
			r.e.onVad(audio.Event{Kind: audio.Start})
			s := r.e.seq
			r.e.onHeard(live.Heard{Seq: s, Text: c.interim})
			r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
			r.e.onHeard(live.Heard{Seq: s, Text: c.final, Final: true})
			if len(r.mind.turns) != 1 {
				t.Fatalf("her mind got %d turns, want 1: %q", len(r.mind.turns), r.mind.turns)
			}
			got := r.mind.turns[0]
			if strings.Contains(strings.ToLower(got), "radio") {
				t.Errorf("the host named a player nobody named: %q", got)
			}
			if !strings.Contains(got, strings.TrimPrefix(c.interim, "Nina, ")) {
				t.Errorf("the words heard are not what she got: heard %q, she got %q", c.interim, got)
			}
		})
	}
}

// CONTROL of F3: words that were no stop and came whole in the final go to her as the final said them, in each
// language; nothing of the interim is put back.
func TestContractControlWholeWordsGoAsTheFinalSaidThem(t *testing.T) {
	for _, c := range []struct{ lang, interim, final string }{
		{"en", "Nina, what time", "Nina, what time is it?"},
		{"de", "Nina, wie spät", "Nina, wie spät ist es?"},
		{"ro", "Nina, cât e ceasul", "Nina, cât e ceasul acum?"},
	} {
		t.Run(c.lang, func(t *testing.T) {
			r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
			r.e.Program(true)
			r.e.onVad(audio.Event{Kind: audio.Start})
			s := r.e.seq
			r.e.onHeard(live.Heard{Seq: s, Text: c.interim})
			r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
			r.e.onHeard(live.Heard{Seq: s, Text: c.final, Final: true})
			if len(r.mind.turns) != 1 || r.mind.turns[0] != c.final {
				t.Fatalf("want the final %q alone, she got %q", c.final, r.mind.turns)
			}
		})
	}
}
