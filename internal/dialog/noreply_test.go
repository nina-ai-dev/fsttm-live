package dialog

import (
	"testing"
	"time"
)

// A turn of a person's that the reply timeout ends with nothing of hers gets the host's words, once; a note's turn
// keeps its silence; with no words of the host's nothing changes (Nina Live). SITL, 2 January 2027: five turns of a
// local model ended in silence at 10 s. CONTROL: without engine.noReply in the timeout's branch the first fails.
const sorry = "Sorry, I lost that. Say it again, please."

func TestATimedOutTurnOfAPersonsGetsTheHostsWordsOnce(t *testing.T) {
	asked := 0
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: func() string { asked++; return sorry }})
	r.e.onTyped("When we drive off, open my window.")
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	r.e.onTick()
	if !r.has("no_reply") || len(r.dones) != 1 || r.dones[0] != sorry || asked != 1 {
		t.Fatalf("a person's turn given up: replies %q, words asked %d times, events %v", r.dones, asked, r.evs)
	}
}

func TestATimedOutNoteKeepsItsSilence(t *testing.T) {
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: func() string { return sorry }})
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.tryNote()
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	for _, d := range r.dones {
		if d == sorry {
			t.Fatalf("a note's turn got the host's words: %q", r.dones)
		}
	}
	if !r.has("no_reply") {
		t.Fatalf("the note's turn did not time out: %v", r.evs)
	}
}

func TestWithNoWordsOfTheHostsATimedOutTurnStaysSilent(t *testing.T) {
	for name, words := range map[string]func() string{"nil": nil, "empty": func() string { return " " }} {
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
	r := newRig(t, Config{ReplyTimeout: time.Millisecond, NoReply: func() string { return sorry }})
	r.e.onTyped("Open the roof.")
	r.e.said.WriteString("Opening the roof")
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	if len(r.dones) != 1 || r.dones[0] != "Opening the roof" {
		t.Fatalf("a begun reply got the host's words: %q", r.dones)
	}
}
