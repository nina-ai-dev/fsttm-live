package dialog

import (
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/attention"
)

// 2026-12-19: her question ("do you want it for a while?") then the person's yes 30 s later: an
// aside, unheard. An open question of hers (the host's card and hold book) holds her attention until it is answered
// or lapses. CONTROL: with none open, past FollowUp the person's words are an aside, as before.
func TestAnOpenQuestionOfHersTakesThePersonsWordsPastFollowUp(t *testing.T) {
	open := true
	r := newRig(t, Config{FollowUp: time.Second, Asking: func() bool { return open }})
	r.utter("Nina, set a timer for 25 minutes")
	r.reply("Do you want it for 25 minutes, and then leave it?")
	r.e.lastSpoke = time.Now().Add(-40 * time.Second)
	r.utter("Yes, set it and leave it")
	if len(r.mind.turns) != 2 || r.has("aside") {
		t.Fatalf("her question open, the answer was not hers: %v %v", r.mind.turns, r.evs)
	}
	r.reply("Set.")
	open = false // answered, or lapsed
	r.e.lastSpoke = time.Now().Add(-40 * time.Second)
	r.utter("I told him the meeting moved to Thursday")
	if len(r.mind.turns) != 2 || !r.has("aside") {
		t.Fatalf("CONTROL: no question open, past FollowUp, not an aside: %v", r.mind.turns)
	}
}

// Awake with her question open, she does not fall asleep for want of a turn. CONTROL: once it closes, she does.
func TestAnOpenQuestionKeepsHerAwake(t *testing.T) {
	open := true
	r := newRig(t, Config{FollowUp: time.Second, AwakeFor: 50 * time.Millisecond, Asking: func() bool { return open }})
	r.utter("Nina, set a timer for 25 minutes")
	r.reply("Do you want it for 25 minutes, and then leave it?")
	for i := 0; i < 4; i++ {
		time.Sleep(30 * time.Millisecond)
		r.e.onTick()
	}
	if !r.e.Attn.Awake() {
		t.Fatal("asleep while her question was open")
	}
	open = false
	time.Sleep(80 * time.Millisecond)
	r.e.onTick()
	if r.e.Attn.Awake() {
		t.Fatal("CONTROL: still awake after her question closed")
	}
}

// Asleep (a hush, do-not-disturb, quiet hours, her sleep), an open question changes nothing: words without her name
// are not taken, and she is not woken.
func TestAsleepAnOpenQuestionChangesNothing(t *testing.T) {
	r := newRig(t, Config{FollowUp: time.Second, Asking: func() bool { return true }})
	r.utter("Nina, set a timer for 25 minutes")
	r.reply("Do you want it for 25 minutes, and then leave it?")
	r.e.Attn.State = attention.Asleep
	r.e.onTick()
	r.utter("Yes, set it and leave it")
	if len(r.mind.turns) != 1 || r.e.Attn.Awake() {
		t.Fatalf("asleep, her open question took the words or woke her: %v", r.mind.turns)
	}
}
