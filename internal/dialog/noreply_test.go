package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// A turn of a person's that the reply timeout ends with nothing of hers gets the host's words, once, as her "can't
// reach my voice" words go: spoken with a voice, shown with none, one reply. After a tool call the host is told so
// (its deed may be done: words that ask again would do it twice). A note's turn keeps its silence; with no words of
// the host's she has her own. 2 January 2027: five turns of 46 on a local model ended in silence at 10 s.
// CONTROL: without engine.noReply in the timeout's branch the first fails.
const (
	sorry  = "Sorry, I lost that. Say it again, please."
	unsure = "Sorry, I can't tell you how that went. Please have a look."
)

func hostWords(asked *[]bool) func(bool) string {
	return func(called bool) string {
		*asked = append(*asked, called)
		if called {
			return unsure
		}
		return sorry
	}
}

func TestATimedOutTurnOfAPersonsGetsTheHostsWordsOnce(t *testing.T) {
	var asked []bool
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: hostWords(&asked)})
	r.e.onTyped("When we drive off, open my window.")
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	r.e.onTick()
	if !r.has("no_reply") || len(r.dones) != 1 || r.dones[0] != sorry || len(asked) != 1 || asked[0] {
		t.Fatalf("a person's turn given up, no voice: replies %q, asked %v, events %v", r.dones, asked, r.evs)
	}
	if len(r.chunks) != 1 || r.chunks[0] != sorry {
		t.Fatalf("not shown: %q", r.chunks)
	}
}

func TestWithAVoiceTheHostsWordsAreSpokenOnce(t *testing.T) {
	var asked []bool
	tts := &fakeTTS{}
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, Fallback: tts, NoReply: hostWords(&asked)})
	r.e.onTyped("When we drive off, open my window.")
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	r.e.onTick()
	if len(tts.said) != 1 || tts.said[0] != sorry || r.spk.written == 0 || len(asked) != 1 {
		t.Fatalf("spoken %q, written %d, asked %v", tts.said, r.spk.written, asked)
	}
	r.e.onSpkDone(true)
	if len(r.dones) != 1 || r.dones[0] != sorry {
		t.Fatalf("one reply, the host's words: %q", r.dones)
	}
}

func TestAfterAToolCallTheHostIsToldSo(t *testing.T) {
	var asked []bool
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: hostWords(&asked)})
	r.e.onTyped("Open my window.")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "cabin_open"})
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	if len(asked) != 1 || !asked[0] || len(r.dones) != 1 || r.dones[0] != unsure {
		t.Fatalf("a call, then the timeout: asked %v, replies %q", asked, r.dones)
	}
}

func TestATimedOutNoteKeepsItsSilence(t *testing.T) {
	var asked []bool
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: hostWords(&asked)})
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.tryNote()
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	if !r.has("no_reply") || len(asked) != 0 {
		t.Fatalf("a note's turn: timed out %v, host asked %v, replies %q", r.has("no_reply"), asked, r.dones)
	}
}

func TestWithNoWordsOfTheHostsATimedOutTurnGetsHerOwn(t *testing.T) {
	for name, words := range map[string]func(bool) string{"nil": nil, "empty": func(bool) string { return " " }} {
		r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: words})
		r.e.onTyped("When we drive off, open my window.")
		time.Sleep(5 * time.Millisecond)
		r.e.onTick()
		if !r.has("no_reply") || len(r.dones) != 1 || r.dones[0] != NoReplyWords {
			t.Fatalf("%s: %q", name, r.dones)
		}
	}
}

func TestAReplyBegunBeforeTheTimeoutIsNotAddedTo(t *testing.T) {
	var asked []bool
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: hostWords(&asked)})
	r.e.onTyped("Open the roof.")
	r.e.said.WriteString("Opening the roof")
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	if len(r.dones) != 1 || r.dones[0] != "Opening the roof" || len(asked) != 0 {
		t.Fatalf("a begun reply: %q, asked %v", r.dones, asked)
	}
}

// A mind that ended a turn with nothing that can be said (a call written as text, twice: live.MindWordless) leaves it to the
// host's words too, at once, not at the timeout; after a tool's call it is told so. CONTROL: a turn that ended with no such
// word stays as it was; so does a note's, and a reply that began.
func TestATurnWithNothingToSayGetsTheHostsWords(t *testing.T) {
	for _, c := range []struct {
		before   live.MindKind
		wordless bool
		want     string
		asked    int
	}{{live.MindWordless, true, sorry, 1}, {live.MindTool, true, unsure, 1}, {live.MindDone, false, "", 0}} {
		var asked []bool
		tts := &fakeTTS{}
		for _, voice := range []TTS{nil, tts} {
			asked = nil
			r := newRig(t, Config{NoReply: hostWords(&asked), Fallback: voice})
			r.e.onTyped("Warmer, please.")
			id := r.e.turnID
			if c.before == live.MindTool {
				r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindTool, Text: "x"})
			}
			if c.wordless {
				r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindWordless})
			}
			r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
			if voice != nil && c.wordless {
				r.e.onSpkDone(true)
			}
			if len(asked) != c.asked || len(r.dones) != 1 || r.dones[0] != c.want || r.e.replying {
				t.Errorf("%+v, a voice %v: asked %v, replies %q", c, voice != nil, asked, r.dones)
			}
		}
		if n := len(tts.said); n != c.asked {
			t.Errorf("%+v: spoken %q", c, tts.said)
		}
	}
	var asked []bool
	r := newRig(t, Config{NoReply: hostWords(&asked)})
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.tryNote()
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindWordless})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	if len(asked) != 0 {
		t.Errorf("a note's turn: asked %v, replies %q", asked, r.dones)
	}
}
