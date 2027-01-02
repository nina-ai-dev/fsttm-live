package dialog

import (
	"strings"
	"testing"
)

// The follow-up is chosen from the reply's record alone.
func TestWhatFollowsAReply(t *testing.T) {
	free := floorNow{canResay: true, free: true}
	for name, c := range map[string]struct {
		r    replyRecord
		now  floorNow
		want followUp
	}{
		"words, no sound":           {replyRecord{said: "Yes?", whole: true}, free, followSayAgain},
		"words, no sound, twice":    {replyRecord{said: "Yes?", whole: true}, floorNow{canResay: true, nudged: true, free: true}, followNothing},
		"words heard":               {replyRecord{said: "Yes?", whole: true, heard: true}, free, followNothing},
		"a call, silent":            {replyRecord{calls: 1}, free, followWhatBecame},
		"a call, silent, over them": {replyRecord{calls: 1}, floorNow{}, followNothing},
		"quiet calls":               {replyRecord{calls: 2, quiet: 2}, floorNow{}, followSilentByRight},
		"given up after a call":     {replyRecord{calls: 1, gaveUp: true}, free, followNothing},
		"a note's call":             {replyRecord{calls: 1, note: true}, free, followNothing},
		"nothing called, nothing":   {replyRecord{}, free, followNothing},
	} {
		if got := c.r.next(c.now); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// A line for her mind never overwrites another.
func TestALineForHerMindIsAddedNotOverwritten(t *testing.T) {
	r := newRig(t, Config{})
	r.e.tell("(cut)\n")
	r.e.tell("(woken)\n")
	r.e.tell("(cut)\n")
	r.e.onTyped("hello")
	if len(r.mind.turns) != 1 || !strings.HasPrefix(r.mind.turns[0], "(cut)\n(woken)\nhello") {
		t.Fatalf("turns %q", r.mind.turns)
	}
}
