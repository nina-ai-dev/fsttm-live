package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// A turn of a person's that the reply timeout ends with nothing of hers gets the host's words, once, as her "can't
// reach my voice" words go: spoken with a voice, shown with none, one reply. After a tool call the host is told so
// (its deed may be done: words that ask again would do it twice). A note's turn keeps its silence; with no words of
// the host's nothing changes. 2 January 2027: five turns of 46 on a local model ended in silence at 10 s.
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

func TestWithNoWordsOfTheHostsATimedOutTurnStaysSilent(t *testing.T) {
	for name, words := range map[string]func(bool) string{"nil": nil, "empty": func(bool) string { return " " }} {
		r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: words})
		r.e.onTyped("When we drive off, open my window.")
		time.Sleep(5 * time.Millisecond)
		r.e.onTick()
		if !r.has("no_reply") || len(r.dones) != 1 || r.dones[0] != "" {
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
