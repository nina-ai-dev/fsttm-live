package dialog

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// headed: a rig whose host answers each utterance with the next of says (NaN: not known), and where each turn came
// from, as its event says it (nil: nothing said).
type headed struct {
	*rig
	says  []float64
	asks  [][2]time.Time
	turns []any
	slow  chan struct{} // not nil: an answer waits for it
	mu    sync.Mutex    // two answers may be out
}

func headRig(t *testing.T, says ...float64) *headed {
	h := &headed{rig: newRig(t, Config{FollowUp: 10 * time.Second}), says: says}
	log := h.e.Log
	h.e.Log = func(k string, f map[string]any) {
		if deg, has := f[FromField]; k == "turn" {
			h.turns = append(h.turns, deg)
		} else if has {
			t.Errorf("%s has where a voice came from: %v", k, f)
		}
		log(k, f)
	}
	h.e.SetDirection(func(_ context.Context, begins, ends time.Time) (float64, bool) {
		h.mu.Lock()
		h.asks = append(h.asks, [2]time.Time{begins, ends})
		deg := math.NaN()
		if len(h.says) > 0 {
			deg, h.says = h.says[0], h.says[1:]
		}
		h.mu.Unlock()
		if h.slow != nil {
			<-h.slow
		}
		return deg, !math.IsNaN(deg)
	})
	return h
}

// speak: one utterance, its sound alone; answered: the host's answer is there before anything else happens.
func (h *headed) speak(t *testing.T) int {
	h.e.onVad(audio.Event{Kind: audio.Start})
	h.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	if a := h.e.dirs[h.e.seq]; a != nil && h.slow == nil {
		for until := time.Now().Add(2 * time.Second); len(a.answer) == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("the host was not asked")
			}
		}
	}
	return h.e.seq
}

func (h *headed) words(t *testing.T, text string) {
	h.e.onHeard(live.Heard{Seq: h.speak(t), Text: text, Final: true})
}

func near(got any, want float64) bool {
	deg, ok := got.(float64)
	return ok && math.Abs(math.Remainder(deg-want, 360)) < 1e-6
}

// A turn says where its utterance came from, asked with the utterance's own begin and end; one the host does not know
// says nothing. CONTROL: a host that gives no direction: no turn has the field, and nothing is asked or kept.
func TestATurnSaysWhereItsWordsCameFrom(t *testing.T) {
	h := headRig(t, 320, math.NaN())
	before := time.Now()
	h.words(t, "Nina, go a bit slower")
	h.reply("All right.")
	h.words(t, "and now faster")
	if len(h.turns) != 2 || h.turns[0] != 320.0 || h.turns[1] != nil {
		t.Fatalf("turns from %v, want 320 and nothing", h.turns)
	}
	if len(h.asks) != 2 || h.asks[0][0].Before(before) || h.asks[0][1].Before(h.asks[0][0]) || h.asks[0][1].After(time.Now()) {
		t.Errorf("asked %v", h.asks)
	}
	plain := headRig(t)
	plain.e.SetDirection(nil)
	plain.words(t, "Nina, go a bit slower")
	if len(plain.turns) != 1 || plain.turns[0] != nil || plain.e.dirs != nil || len(plain.asks) != 0 {
		t.Errorf("CONTROL: no direction, and turns %v, kept %v", plain.turns, plain.e.dirs)
	}
}

// The host's begin is the voice's, not the detector's word for it.
func TestTheVoiceBeganBeforeItWasConfirmed(t *testing.T) {
	h := headRig(t, 10)
	at := time.Now()
	h.e.onVad(audio.Event{Kind: audio.Start, Confirmed: true})
	h.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Confirmed: true, ConfirmAt: 300 * time.Millisecond})
	<-h.e.dirs[h.e.seq].answer
	if d := at.Sub(h.asks[0][0]); d < 200*time.Millisecond || d > 300*time.Millisecond {
		t.Errorf("begins %v before the detector's word, want 300 ms", d)
	}
}

// Nobody waits for it: a turn whose answer is not there when it is sent says nothing, and the next one is not given it.
func TestAnAnswerThatIsLateIsNone(t *testing.T) {
	h := headRig(t, 320, 320)
	h.slow = make(chan struct{})
	defer close(h.slow)
	h.words(t, "Nina, go a bit slower")
	h.reply("All right.")
	h.words(t, "and now faster")
	if len(h.turns) != 2 || h.turns[0] != nil || h.turns[1] != nil {
		t.Errorf("turns from %v, want nothing", h.turns)
	}
}

// Words said before her reply began, whose transcripts came after it, are queued and are one turn: from one direction when all are (through 0 too), from none
// when two are not, or when one is not known.
func TestAJoinedTurnHasADirectionWhenAllItsWordsHaveOne(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b float64
		want any
	}{
		{"one direction", 320, 330, 325.0},
		{"through 0", 355, 5, 0.0},
		{"two directions", 320, 40, nil},
		{"one not known", 320, math.NaN(), nil},
		{"the other not known", math.NaN(), 320, nil},
	} {
		h := headRig(t, 90, 91, c.a, c.b)
		h.words(t, "Nina, are you there?")
		h.reply("Yes.")
		first, second, third := h.speak(t), h.speak(t), h.speak(t)
		h.e.onHeard(live.Heard{Seq: first, Text: "listen to me", Final: true})
		h.e.onHeard(live.Heard{Seq: second, Text: "go a bit slower", Final: true})
		h.e.onHeard(live.Heard{Seq: third, Text: "and keep right", Final: true})
		if h.e.after != "go a bit slower and keep right" {
			t.Fatalf("%s: queued %q", c.name, h.e.after)
		}
		h.e.onMind(live.MindEvent{Turn: h.e.turnID, Kind: live.MindDone}) // a reply of nothing
		if len(h.turns) != 3 || h.turns[1] != 91.0 || c.want == nil && h.turns[2] != nil || c.want != nil && !near(h.turns[2], c.want.(float64)) {
			t.Errorf("%s: turns from %v, want %v", c.name, h.turns, c.want)
		}
		if h.e.afterFrom != nil || h.e.from.ok {
			t.Errorf("%s: left behind: %v %v", c.name, h.e.afterFrom, h.e.from)
		}
	}
}

// A final that carries the words of the utterances before it (First) is from all of them.
func TestAFinalWithEarlierWordsIsFromAllOfThem(t *testing.T) {
	for _, c := range []struct {
		a, b float64
		want any
	}{{320, 322, 321.0}, {320, 40, nil}, {math.NaN(), 40, nil}} {
		h := headRig(t, c.a, c.b)
		first := h.speak(t)
		h.e.onHeard(live.Heard{Seq: h.speak(t), First: first, Text: "Nina, go slower. And keep right.", Final: true})
		if len(h.turns) != 1 || c.want == nil && h.turns[0] != nil || c.want != nil && !near(h.turns[0], c.want.(float64)) {
			t.Errorf("from %v and %v: %v, want %v", c.a, c.b, h.turns, c.want)
		}
	}
}

// What nobody said in the room is from nowhere: a typed line, a note, a follow-up of hers; also right after a turn that
// had a direction.
func TestATypedLineAndANoteAreFromNowhere(t *testing.T) {
	h := headRig(t, 320)
	h.words(t, "Nina, go a bit slower")
	h.reply("All right.")
	h.e.onTyped("go slower")
	h.reply("All right.")
	h.e.onNote(Note{Level: Urgent, Text: "The kettle boils."})
	h.e.tryNote()
	h.reply("The kettle boils.")
	h.e.cutNote = "(Say it again.)"
	h.e.send("", true)
	if len(h.turns) != 4 || h.turns[0] != 320.0 || h.turns[1] != nil || h.turns[2] != nil || h.turns[3] != nil {
		t.Errorf("turns from %v, want 320 and three from nowhere", h.turns)
	}
	if len(h.asks) != 1 {
		t.Errorf("asked %d times, want once", len(h.asks))
	}
}

// Her own voice in the utterance: the array hears her loudspeaker too, so nothing is asked.
func TestAVoiceOverHersIsFromNowhere(t *testing.T) {
	h := headRig(t, 90, 320)
	h.words(t, "Nina, tell me a story")
	h.e.onMind(live.MindEvent{Turn: h.e.turnID, Kind: live.MindSaid, Text: "Once upon a time there was a fox."})
	h.e.onMind(live.MindEvent{Turn: h.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	h.words(t, "please drive much slower now")
	if len(h.asks) != 1 || len(h.turns) != 2 || h.turns[1] != nil {
		t.Errorf("asked %d times, turns from %v", len(h.asks), h.turns)
	}
}

func TestTogether(t *testing.T) {
	k := func(d float64) heading { return heading{d, true} }
	for _, c := range []struct {
		in   []heading
		want float64
		ok   bool
	}{
		{nil, 0, false}, {[]heading{k(7)}, 7, true}, {[]heading{{}}, 0, false}, {[]heading{k(0), k(20)}, 10, true}, {[]heading{k(0), k(21)}, 0, false},
		{[]heading{k(0), k(15), k(30)}, 0, false}, {[]heading{k(350), k(8)}, 359, true}, {[]heading{k(10), {}}, 0, false},
	} {
		if got := together(c.in...); got.ok != c.ok || c.ok && !near(got.deg, c.want) {
			t.Errorf("%v: %v, want %v %v", c.in, got, c.want, c.ok)
		}
	}
}

// Asleep, the room's talk is not asked for: no name in it, so no words of it come. CONTROL: with her name it is asked.
func TestAsleepTheRoomsTalkIsNotAskedFor(t *testing.T) {
	h := headRig(t, 320)
	h.e.cfg.Wake, h.e.cfg.Spotter = "local", &fakeSpotter{on: map[string]bool{"nina": true}}
	h.e.Attn.OnUtterance("nina go to sleep")
	if h.e.Attn.Awake() {
		t.Fatal("CONTROL: she is awake")
	}
	for i, pcm := range []string{"room", "nina"} {
		h.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte(pcm)})
		h.e.onVad(audio.Event{Kind: audio.End, Voiced: 2 * time.Second, Pitched: time.Second})
		if (h.e.dirs[h.e.seq] != nil) != (i == 1) {
			t.Errorf("%s: asked %v", pcm, h.e.dirs[h.e.seq] != nil)
		}
	}
}
