package dialog

import (
	"errors"
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// the switch's calls, in order: "on", "off"
type echoLog struct {
	calls []string
	fail  bool
}

func (l *echoLog) set(on bool) error {
	if l.fail {
		return errors.New("no canceller")
	}
	l.calls = append(l.calls, map[bool]string{true: "on", false: "off"}[on])
	return nil
}

func (l *echoLog) want(t *testing.T, what string, calls ...string) {
	t.Helper()
	if len(l.calls) != len(calls) {
		t.Fatalf("%s: echo canceller %v, want %v", what, l.calls, calls)
	}
	for i := range calls {
		if l.calls[i] != calls[i] {
			t.Fatalf("%s: echo canceller %v, want %v", what, l.calls, calls)
		}
	}
}

// The user, 2026-12-08: every voice of hers goes through the floor: her explanation takes SYSTEM while it is read and
// releases it at its end, and takes it only when it is free (after the person or after her): never from the person
// speaking. A person speaking over it takes the floor the way a barge-in on a reply does; her note waits for it (one
// voice at a time). CONTROL: before, the floor stayed free while she read.
func TestHerExplanationTakesTheFloor(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	n := r.narrRig(t)
	r.e.onVad(audio.Event{Kind: audio.Start}) // the person speaks: the floor is theirs
	r.e.Narrate("The night scene turned the light off.")
	r.e.tryNarrate()
	if len(n.texts) != 0 || r.e.Turn.State != fsm.User {
		t.Fatalf("her explanation took the person's floor: %q floor %s", n.texts, r.e.Turn.State)
	}
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.tryNarrate() // the floor free after the person (FREEu): read now
	if len(n.texts) != 1 || r.e.Turn.State != fsm.System {
		t.Fatalf("read without the floor: %q floor %s", n.texts, r.e.Turn.State)
	}
	r.e.onNote(Note{Level: Urgent, Text: "The door is open."})
	r.e.tryNote()
	if len(r.mind.turns) != 0 {
		t.Fatalf("a note spoken over her explanation: %q", r.mind.turns)
	}
	n.out(make([]byte, 4800))
	n.done(nil)
	r.pump()
	r.e.onSpkDone(true)
	if r.e.Turn.State != fsm.FreeS || !r.has("narrator_said") {
		t.Fatalf("read out: floor %s %v", r.e.Turn.State, r.evs)
	}
	r.e.tryNote()
	if len(r.mind.turns) != 1 {
		t.Fatalf("the note not said once the floor was free: %q", r.mind.turns)
	}
	r.reply("The door is open.")
	// a person over her explanation: the floor is theirs
	r.e.Narrate("A second explanation.")
	n.out(make([]byte, 4800))
	r.pump()
	r.e.onVad(audio.Event{Kind: audio.Start})
	if r.e.Turn.State != fsm.User || !r.has("narrator_cut") {
		t.Fatalf("barge-in on her explanation: floor %s", r.e.Turn.State)
	}
}

// The user, 2026-12-08: her echo canceller is loaded when she takes the floor and stays while she is awake; it is
// unloaded once she is asleep and the floor is not hers. Her wake word hears the raw microphone till then.
func TestEchoCancellerFollowsTheFloor(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	ec := &echoLog{}
	r.e.SetEcho(ec.set)
	n := r.narrRig(t)

	r.utter("turn on the lab ventilation") // asleep, not for her: no floor
	ec.want(t, "asleep, words not for her")
	r.utter("Hey Nina, are you there?")
	ec.want(t, "her reply takes the floor", "on")
	r.reply("Yes, I'm here.")
	r.utter("turn on the lab ventilation") // awake: a follow-up, the person's floor, then hers
	r.reply("Done.")
	ec.want(t, "awake, between turns: kept", "on")
	r.e.Sleep()
	ec.want(t, "asleep, the floor free", "on", "off")

	// she speaks first, asleep: her note takes the floor, and its end (asleep) unloads it
	r.e.onNote(Note{Level: Urgent, Text: "The door is open."})
	r.e.tryNote()
	ec.want(t, "her note, asleep", "on", "off", "on")
	r.reply("The door is open.")
	ec.want(t, "her note said, asleep", "on", "off", "on", "off")

	// her explanation, asleep
	r.e.Narrate("The night scene turned the light off.")
	ec.want(t, "her explanation", "on", "off", "on", "off", "on")
	n.out(make([]byte, 4800))
	n.done(nil)
	r.pump()
	r.e.onSpkDone(true)
	ec.want(t, "her explanation read, asleep", "on", "off", "on", "off", "on", "off")

	// a goodbye: asleep while her reply plays: unloaded only at its end
	r.utter("Hey Nina, are you there?")
	r.reply("Yes.")
	r.utter("Nina, go to sleep")
	r.e.Sleep()
	if r.e.ecOn {
		t.Fatal("not unloaded after Sleep with the floor free")
	}
}

// A canceller that cannot be loaded is said in the log and tried again at the next change; she speaks anyway.
func TestEchoCancellerFailureIsTriedAgain(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	ec := &echoLog{fail: true}
	r.e.SetEcho(ec.set)
	r.utter("Hey Nina, are you there?")
	if r.e.ecOn || !r.has("echo_cancel") || len(r.mind.turns) != 1 {
		t.Fatalf("failure: on %v %v turns %q", r.e.ecOn, r.evs, r.mind.turns)
	}
	ec.fail = false
	r.reply("Yes, I'm here.") // the floor changes: tried again (awake: kept only if loaded; it was not)
	r.utter("what time is it")
	ec.want(t, "the next turn", "on")
}

// Words she ignores asleep carry their utterance's number: her screens drop its bubble (the user, 2026-12-08: asleep,
// a dictation with her name in it was drawn on her screen).
func TestAsleepIgnoredSaysItsUtterance(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.utter("turn on the lab ventilation")
	if len(r.ignored) != 1 || r.ignored[0] != r.e.seq || r.e.seq == 0 {
		t.Fatalf("asleep_ignored seq %v, the utterance %d", r.ignored, r.e.seq)
	}
}

// The owner, 31 December 2026, of the car's sound bubble: "completely unusable". A car has no echo canceller: the first
// words of the bubble's question, heard by her own microphone, cut it after a second. A line that is read whole goes on
// over the sound, and what was heard of it is no turn of the person's; their own words over it are. A newer one, sleep and
// her reply end it. CONTROL: an explanation is cut by the same sound, as before.
func TestALineReadWholeGoesOnOverItsOwnEcho(t *testing.T) {
	const line = "This is how loud I am from here. Is it comfortable?"
	begin := func(read bool) (*rig, *fakeNarrator) {
		r := newRig(t, Config{FollowUp: 10 * time.Second})
		n := r.narrRig(t)
		if read {
			if !r.e.Read(line) {
				t.Fatal("not read with the floor free")
			}
		} else {
			r.e.Narrate(line)
		}
		n.out(make([]byte, 4800))
		r.pump()
		r.e.onVad(audio.Event{Kind: audio.Start})
		return r, n
	}
	if r, n := begin(false); n.stops != 1 || !r.has("narrator_cut") {
		t.Fatalf("CONTROL: an explanation goes on over a voice: %v", r.evs)
	}
	for _, c := range []struct {
		heard string
		turns int
	}{{"how loud.", 0}, {"This is how loud I am from here. Is it comfortable?", 0}, {"Yes, that is perfect for me.", 1}} {
		r, n := begin(true)
		if n.stops != 0 || r.spk.cuts != 0 || r.has("narrator_cut") {
			t.Fatalf("cut by its own echo: %v", r.evs)
		}
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
		n.done(nil)
		r.pump()
		r.e.onSpkDone(true)
		if !r.has("narrator_said") {
			t.Fatalf("not read to its end: %v", r.evs)
		}
		r.e.onHeard(live.Heard{Seq: r.e.seq, Text: c.heard, Final: true})
		if len(r.mind.turns) != c.turns {
			t.Errorf("heard %q: turns %q, want %d", c.heard, r.mind.turns, c.turns)
		}
	}
	r, n := begin(true)
	if !r.e.Read(line) || n.stops != 1 || len(n.texts) != 2 {
		t.Errorf("pressed again: stops %d, read %q", n.stops, n.texts)
	}
	r.e.Sleep()
	if n.stops != 2 {
		t.Errorf("asleep, still read: stops %d", n.stops)
	}
}
