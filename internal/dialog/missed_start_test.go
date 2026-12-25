package dialog

import (
	"context"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// missRig: a rig that keeps, for each turn sent, whether its event said that its beginning was not heard.
func missRig(t *testing.T) (*rig, *[]bool) {
	r := &rig{ears: &fakeEars{}, mind: &fakeMind{}, spk: &fakeSpk{}}
	var missed []bool
	r.e = New(Config{FollowUp: 10 * time.Second}, r.ears, r.mind, r.spk, nil, func(k string, f map[string]any) {
		if k == "turn" {
			m, said := f["missed_start"]
			if said && m != true {
				t.Errorf("missed_start is said only when it is so: %v", f)
			}
			missed = append(missed, m == true)
		}
		t.Logf("%s %v", k, f)
	})
	r.e.ctx = context.Background()
	return r, &missed
}

func sameBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A DEVICE'S MICROPHONE OPENED IN THE MIDDLE OF A SOUND (MissedStart: it was shut for her own voice): the utterance
// that begins at once is that sound, and the turn its words become says that its beginning was not heard. Only that
// turn: the next one is whole. CONTROL: a device that never says it: no turn ever carries the word.
func TestTheTurnThatBeganBeforeTheMicrophoneOpenedSaysSo(t *testing.T) {
	r, missed := missRig(t)
	r.utter("Nina, are you there?")
	r.reply("Yes.")
	r.e.MissedStart()
	r.utter("side to 18 degrees please")
	r.reply("Which side?")
	r.utter("the passenger side")
	r.reply("Done.")
	if want := []bool{false, true, false}; !sameBools(*missed, want) {
		t.Fatalf("turns that said their beginning was not heard: %v, want %v", *missed, want)
	}
}

// An utterance that is open when the device says it (the detector had heard a voice in what came through before
// the microphone was shut, and it has not ended): its middle is missing, and its turn says so too.
func TestAnUtteranceOpenThenSaysSoToo(t *testing.T) {
	r, missed := missRig(t)
	r.utter("Nina, are you there?")
	r.reply("Yes.")
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.MissedStart()
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "to 18 degrees please", Final: true})
	if want := []bool{false, true}; !sameBools(*missed, want) {
		t.Fatalf("turns that said their beginning was not heard: %v, want %v", *missed, want)
	}
}

// THE SOUND WAS NO SPEECH: no utterance begins within the time the detector needs, and the word lapses: a sentence
// that begins later is heard whole. And a turn that is typed has no beginning to miss.
func TestASoundThatBringsNoUtteranceMarksNothing(t *testing.T) {
	was := missedStartWithin
	missedStartWithin = 30 * time.Millisecond
	defer func() { missedStartWithin = was }()
	r, missed := missRig(t)
	r.utter("Nina, are you there?")
	r.reply("Yes.")
	r.e.MissedStart()
	time.Sleep(60 * time.Millisecond)
	r.utter("passenger side to 18 degrees please")
	r.reply("Done.")
	r.utter("and the fan lower") // the lapsed word is not kept for a later one either
	r.reply("Done.")
	r.e.MissedStart()
	r.e.onTyped("driver side to 20")
	if want := []bool{false, false, false, false}; !sameBools(*missed, want) {
		t.Fatalf("turns that said their beginning was not heard: %v, want none", *missed)
	}
}

// An utterance that began under it and brought no words is no turn, and its word goes with it: the next turn does
// not carry it.
func TestAMarkedUtteranceWithNoWordsLeavesNothingBehind(t *testing.T) {
	r, missed := missRig(t)
	r.utter("Nina, are you there?")
	r.reply("Yes.")
	r.e.MissedStart()
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 100 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	r.utter("passenger side to 18 degrees please")
	if want := []bool{false, false}; !sameBools(*missed, want) {
		t.Fatalf("turns that said their beginning was not heard: %v, want %v", *missed, want)
	}
}
