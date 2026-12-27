package dialog

// Barge-in as the FSTTM paper has it (Raux and Eskenazi, N09-1071, section 2 and Table 1). The system action is
// written first, the user's second:
//
//	turn transition with overlap: SYSTEM →(K,G) BOTHs →(R,K) USER    the person barges in, she yields
//	failed interruption:          SYSTEM →(K,G) BOTHs →(K,R) SYSTEM  the person withdraws, she goes on
//	backchannel:                  the floor stays SYSTEM             "mm-hm" claims nothing
//
// While she holds the floor the state is SYSTEM, BOTHs or BOTHu; telling them apart is the probability that the person
// claims it, from what is heard. So the model listens while she speaks: a host that silences its microphone then never
// leaves SYSTEM by voice (audio: TestPaperBargeInNeedsHerToHearTheVoice).

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// floorTrace: every transition of her floor from now on, as "SRC -EVENT-> DST", the engine's own hook kept.
func floorTrace(r *rig) *[]string {
	var trace []string
	own := r.e.Turn.OnChange
	r.e.Turn.OnChange = func(ev string, src, dst fsm.State) {
		trace = append(trace, fmt.Sprintf("%s -%s-> %s", src, ev, dst))
		if own != nil {
			own(ev, src, dst)
		}
	}
	return &trace
}

// speaking: her reply to a question is playing, a second into it (past bargeGrace).
func speaking(r *rig) {
	r.utter("Nina, tell me about the moon.")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The moon is reaching perigee today, its closest point to Earth."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.firstT = time.Now().Add(-time.Second)
}

func wantTrace(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("her floor went\n  %s\nwant\n  %s", strings.Join(got, " | "), strings.Join(want, " | "))
	}
}

// The person speaks over her and says something: SYSTEM →(K,G) BOTHs →(R,K) USER. While both speak the floor is
// BOTHs (she keeps it, paused, until the words decide), and the words take it. CONTROL: before the voice, SYSTEM.
func TestPaperBargeInGoesThroughBothSToUser(t *testing.T) {
	r := newRig(t, Config{})
	speaking(r)
	if r.e.Turn.State != fsm.System {
		t.Fatalf("CONTROL: her reply playing, the floor is %s", r.e.Turn.State)
	}
	trace := floorTrace(r)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge}) // a voice over hers
	if r.e.Turn.State != fsm.BothS || !r.spk.paused {
		t.Fatalf("a voice over hers: the floor %s, her voice paused %v; want BOTHs, paused", r.e.Turn.State, r.spk.paused)
	}
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "wait, what about the weather"})
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "wait, what about the weather", Final: true})
	if r.spk.cuts != 1 || len(r.mind.turns) != 2 || !strings.Contains(r.mind.turns[1], "weather") {
		t.Fatalf("the words did not take her turn: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
	if len(*trace) < 2 {
		t.Fatalf("her floor went %q", *trace)
	}
	wantTrace(t, (*trace)[:2], "SYSTEM -K_G-> BOTHs", "BOTHs -R_K-> USER")
}

// The person makes a sound over her and withdraws (no words of theirs): SYSTEM →(K,G) BOTHs →(K,R) SYSTEM, and she
// goes on from where she stopped. Nothing of the reply is cut.
func TestPaperFailedInterruptionReturnsToSystem(t *testing.T) {
	r := newRig(t, Config{})
	speaking(r)
	trace := floorTrace(r)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true}) // a cough: no words
	r.e.unduck(seq, "timeout")                               // the bound after its end
	if r.e.Turn.State != fsm.System || r.spk.paused || r.spk.cuts != 0 || len(r.mind.turns) != 1 {
		t.Fatalf("after a withdrawn interruption: floor %s, paused %v, cuts %d, turns %q", r.e.Turn.State, r.spk.paused, r.spk.cuts, r.mind.turns)
	}
	wantTrace(t, *trace, "SYSTEM -K_G-> BOTHs", "BOTHs -K_R-> SYSTEM")
}

// A backchannel over her ("mm-hm, yes") claims nothing: the floor stays hers and she goes on. Through the overlap
// (BOTHs while it was not yet known) back to SYSTEM; never USER.
func TestPaperBackchannelKeepsHerFloor(t *testing.T) {
	r := newRig(t, Config{})
	speaking(r)
	trace := floorTrace(r)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "mm-hm, yes", Final: true})
	r.e.unduck(seq, "timeout")
	if r.e.Turn.State != fsm.System || r.spk.cuts != 0 || len(r.mind.turns) != 1 {
		t.Fatalf("a backchannel: floor %s, cuts %d, turns %q", r.e.Turn.State, r.spk.cuts, r.mind.turns)
	}
	for _, s := range *trace {
		if strings.HasSuffix(s, "USER") {
			t.Fatalf("a backchannel took her floor: %q", *trace)
		}
	}
}

// Her voice is paused for an overlap no longer than the bound (maxPause): then the floor is hers again, as after a
// withdrawn interruption, though nothing ended the utterance (BOTHs is not a state to stay in: Table 1, C_O(τ) grows).
func TestPaperOverlapIsBounded(t *testing.T) {
	r := newRig(t, Config{})
	speaking(r)
	trace := floorTrace(r)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	r.e.unduck(r.e.seq, "bound")
	if r.e.Turn.State != fsm.System || r.spk.paused {
		t.Fatalf("after the bound: floor %s, paused %v", r.e.Turn.State, r.spk.paused)
	}
	wantTrace(t, *trace, "SYSTEM -K_G-> BOTHs", "BOTHs -K_R-> SYSTEM")
}
