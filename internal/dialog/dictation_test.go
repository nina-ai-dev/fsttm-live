package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// dictRig: a rig that keeps what was dictated: each event's seq, text and final.
type dictated struct {
	seq   int
	text  string
	final bool
}

func newDictRig(t *testing.T, cfg Config) (*rig, *[]dictated, *[]string) {
	r := newRig(t, cfg)
	var got []dictated
	var why []string
	log := r.e.Log
	r.e.Log = func(k string, f map[string]any) {
		switch k {
		case "dictated":
			got = append(got, dictated{f["seq"].(int), f["text"].(string), f["final"].(bool)})
		case "dictation":
			if f["to"] == "her" { // the hearing is hers again: why
				why = append(why, f["why"].(string))
			}
		}
		log(k, f)
	}
	return r, &got, &why
}

// While dictation is on, what is heard is text for a field: told as "dictated" (the words so far, then the final),
// and nothing of it reaches her mind or her conversation, her name in it included. CONTROL: the same words with
// dictation off are her turn.
func TestDictatedWordsAreAFieldsAndNotHers(t *testing.T) {
	r, got, _ := newDictRig(t, Config{})
	r.e.Dictate(true, "asked")
	if !r.e.Dictating() || !r.has("dictation") {
		t.Fatal("dictation is not on, or was not told")
	}
	r.utter("Nina, turn on the lab.")
	if len(r.mind.turns) != 0 || r.has("turn") || r.has("heard") || r.has("interim") {
		t.Fatalf("dictated words reached her: turns %v, events %v", r.mind.turns, r.evs)
	}
	want := []dictated{{r.e.seq, "Nina, turn on the lab.", false}, {r.e.seq, "Nina, turn on the lab.", true}}
	if len(*got) != 2 || (*got)[0] != want[0] || (*got)[1] != want[1] {
		t.Fatalf("dictated: %v, want %v", *got, want)
	}
	if !r.e.isFree() {
		t.Fatalf("the floor after a dictated utterance: %s", r.e.Turn.State)
	}
	r.e.Dictate(false, "asked")
	r.utter("Nina, turn on the lab.") // the control
	if len(r.mind.turns) != 1 || len(*got) != 2 {
		t.Fatalf("with dictation off: turns %v, dictated %v", r.mind.turns, *got)
	}
}

// Asleep, with the wake word on the device, an utterance without her name never leaves the machine. Dictation needs
// no name: all of it goes to the transcriber, and she does not wake on a name in it. CONTROL: the same sound with
// dictation off is held back.
func TestDictationNeedsNoWakeWord(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r, got, _ := newDictRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("room")})
	r.e.onVad(audio.Event{Kind: audio.End})
	if len(r.ears.begun) != 0 {
		t.Fatalf("the control: room talk sent while she sleeps: %v", r.ears.begun)
	}
	r.e.Dictate(true, "asked")
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("radio")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")}) // her name's sound in it: a word like any other
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	if len(r.ears.begun) != 1 || r.ears.audio != 2 || r.has("kws") {
		t.Fatalf("dictated sound: begun %v audio %d, kws %v", r.ears.begun, r.ears.audio, r.has("kws"))
	}
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Radio Nina", Final: true})
	if len(*got) != 1 || !(*got)[0].final || len(r.mind.turns) != 0 || r.e.Attn.Awake() {
		t.Fatalf("dictated %v, turns %v, awake %v", *got, r.mind.turns, r.e.Attn.Awake())
	}
}

// A sentence belongs whole to whoever owned the hearing when it began. Begun for the field, dictation ending in its
// middle: the rest is dropped, no interim and no final, and it is never her turn ("... and turn it off" would be an
// order to her). Turned on again before its end, it stays dropped: nothing is half-written.
func TestASentenceBegunForTheFieldIsNeverHers(t *testing.T) {
	r, got, _ := newDictRig(t, Config{})
	r.e.Dictate(true, "asked")
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "Radio Paradise"})
	r.e.Dictate(false, "left") // the field is left while the person still speaks
	r.e.onHeard(live.Heard{Seq: seq, Text: "Radio Paradise and turn it off"})
	r.e.Dictate(true, "asked") // and on again, for another field
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Radio Paradise and turn it off.", Final: true})
	if len(*got) != 1 || (*got)[0].final {
		t.Fatalf("dictated after it ended: %v", *got)
	}
	if len(r.mind.turns) != 0 || r.has("turn") || !r.has("dictation_dropped") {
		t.Fatalf("the rest of the sentence: turns %v, events %v", r.mind.turns, r.evs)
	}
	r.utter("jazz") // the next one is the new field's
	if len(*got) != 3 || (*got)[2] != (dictated{r.e.seq, "jazz", true}) {
		t.Fatalf("the next utterance: %v", *got)
	}
}

// Begun to her, dictation turned on in its middle does not take it: it is her turn, whole; dictation starts with the
// next utterance.
func TestASentenceBegunToHerStaysHers(t *testing.T) {
	r, got, _ := newDictRig(t, Config{})
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "Nina, what time"})
	r.e.Dictate(true, "asked")
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Nina, what time is it?", Final: true})
	if len(r.mind.turns) != 1 || len(*got) != 0 {
		t.Fatalf("begun to her: turns %v, dictated %v", r.mind.turns, *got)
	}
	r.reply("Ten past four.")
	r.utter("Vienna")
	if len(r.mind.turns) != 1 || len(*got) != 2 || (*got)[1] != (dictated{r.e.seq, "Vienna", true}) {
		t.Fatalf("the next utterance: turns %v, dictated %v", r.mind.turns, *got)
	}
}

// Her own voice is never written into a field: an utterance begun while she speaks is her sound until words say
// otherwise, and under dictation it is dropped whole, with whatever was heard in it; it does not cut her either.
func TestHerOwnVoiceIsNotDictated(t *testing.T) {
	r, got, _ := newDictRig(t, Config{})
	r.utter("Nina, tell me about the road.")
	if !r.e.replying {
		t.Fatal("she is not replying")
	}
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The road is clear all the way."})
	r.e.Dictate(true, "asked")
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "the road is clear"})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "The road is clear all the way and something else entirely.", Final: true})
	if len(*got) != 0 || !r.has("dictation_own_voice") {
		t.Fatalf("her own voice dictated: %v (events %v)", *got, r.evs)
	}
	if len(r.mind.turns) != 1 || r.has("barge_in") || r.mind.cancelled != 0 {
		t.Fatalf("it cut her or became a turn: turns %v, cancelled %d", r.mind.turns, r.mind.cancelled)
	}
}

// Dictation goes off by itself after the silence, counted from its start or from the last final words, and not
// while somebody is speaking.
func TestDictationEndsAfterSilence(t *testing.T) {
	r, got, why := newDictRig(t, Config{DictationSilence: 8 * time.Second})
	r.e.Dictate(true, "asked")
	r.e.dictAt = time.Now().Add(-7 * time.Second)
	r.e.onTick()
	if !r.e.Dictating() {
		t.Fatal("off before the silence was over")
	}
	r.e.dictAt = time.Now().Add(-9 * time.Second)
	r.e.onVad(audio.Event{Kind: audio.Start}) // somebody speaks: not now
	r.e.onTick()
	if !r.e.Dictating() {
		t.Fatal("off while somebody speaks")
	}
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Vienna", Final: true}) // final words: the count begins again
	r.e.onTick()
	if !r.e.Dictating() || len(*got) != 1 {
		t.Fatalf("off just after final words (dictated %v)", *got)
	}
	r.e.dictAt = time.Now().Add(-9 * time.Second)
	r.e.onTick()
	if r.e.Dictating() || len(*why) != 1 || (*why)[0] != "silence" || r.e.Hearer() != HearHer {
		t.Fatalf("still on after the silence, or not told why: %v", *why)
	}
}

// A sentence begun for the field within the silence is the field's, whole, though its words come after the silence
// would have ended: the person was not silent. The silence counts again from the end of their voice. Seen by ear in
// Nina Qt with nina-car-core (2026-12-24): a sentence begun 7.3 s after the last final words, its voice over at
// 10.2 s and its words at 10.6 s, was dropped by the silence at 10.2 s: neither the field's nor hers.
func TestASentenceBegunWithinTheSilenceIsWrittenWhole(t *testing.T) {
	r, got, why := newDictRig(t, Config{DictationSilence: 8 * time.Second})
	r.e.Dictate(true, "asked")
	r.e.dictAt = time.Now().Add(-7 * time.Second)
	r.e.onVad(audio.Event{Kind: audio.Start})     // within the silence: the field's
	r.e.dictAt = time.Now().Add(-9 * time.Second) // the voice lasts past the silence's end
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 2 * time.Second, Pitched: 2 * time.Second})
	r.e.onTick() // its words are not here yet
	if !r.e.Dictating() {
		t.Fatalf("off between the end of the voice and its words (why %v)", *why)
	}
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "and two lemons", Final: true})
	if n := len(*got); n != 1 || !(*got)[0].final || (*got)[0].text != "and two lemons" {
		t.Fatalf("the sentence is not the field's: %v", *got)
	}
	r.e.dictAt = time.Now().Add(-9 * time.Second) // CONTROL: silence after it ends dictation as before
	r.e.onTick()
	if r.e.Dictating() || len(*why) != 1 || (*why)[0] != "silence" {
		t.Fatalf("still on after the silence: %v", *why)
	}
}

// A SOUND WITH NO WORDS IN IT IS NOT THE PERSON SPEAKING: it holds dictation only until its (empty) words come; then
// the silence counts from where it did before, or a place with a noise every few seconds would never end dictation.
// CONTROL: while another sentence for the field still waits for its words, the count stays at the end of its voice.
func TestASoundWithoutWordsDoesNotKeepDictationOn(t *testing.T) {
	r, got, why := newDictRig(t, Config{DictationSilence: 8 * time.Second})
	r.e.Dictate(true, "asked")
	said := time.Now().Add(-7 * time.Second)
	r.e.dictAt, r.e.dictSaid = said, said
	r.e.onVad(audio.Event{Kind: audio.Start}) // a door, within the silence
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 300 * time.Millisecond})
	noise := r.e.seq
	r.e.onTick()
	if !r.e.Dictating() {
		t.Fatalf("off before the sound's words came (why %v)", *why)
	}
	r.e.onVad(audio.Event{Kind: audio.Start}) // CONTROL: a sentence right after it, its words still to come
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 2 * time.Second, Pitched: 2 * time.Second})
	spoken := r.e.seq
	r.e.onHeard(live.Heard{Seq: noise, Text: " ", Final: true})
	if r.e.dictAt.Equal(said) {
		t.Fatal("CONTROL: the count went back while a sentence for the field waits for its words")
	}
	r.e.onHeard(live.Heard{Seq: spoken, Text: "", Final: true}) // that one was no words either
	if !r.e.dictAt.Equal(said) || len(*got) != 0 {
		t.Fatalf("the silence does not count from the last words again: %v (said %v), dictated %v", r.e.dictAt, said, *got)
	}
	r.e.dictAt, r.e.dictSaid = time.Now().Add(-9*time.Second), time.Now().Add(-9*time.Second)
	r.e.onTick()
	if r.e.Dictating() || len(*why) != 1 || (*why)[0] != "silence" {
		t.Fatalf("still on after the silence: %v", *why)
	}
}

// A note of hers that comes while the person dictates waits, and is said when dictation is over.
func TestANoteWaitsWhileThePersonDictates(t *testing.T) {
	r, _, _ := newDictRig(t, Config{Knob: Important})
	r.e.Dictate(true, "asked")
	r.e.onNote(Note{Level: Urgent, Text: "the timer is up"})
	r.e.tryNote()
	if len(r.mind.turns) != 0 {
		t.Fatalf("a note spoken into the dictation: %v", r.mind.turns)
	}
	r.e.Dictate(false, "asked")
	r.e.tryNote()
	if len(r.mind.turns) != 1 {
		t.Fatalf("the note after dictation: %v", r.mind.turns)
	}
}

// Nobody hears (a field that holds a secret is before the person): an utterance begun then is dropped whole and its
// sound goes nowhere, the transcriber and the spotter included; she does not wake, and nothing is dictated. It ends
// by itself when it is not asked for again in time, and asking again holds it. CONTROL: the same sound after it is
// hers again.
func TestNobodyHearsWhileASecretIsBeforeThePerson(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r, got, why := newDictRig(t, Config{Spotter: sp})
	r.e.Hear(HearNobody, "asked")
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("nina")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	if len(r.ears.begun) != 0 || r.ears.audio != 0 || r.ears.ended != 0 || r.has("kws") {
		t.Fatalf("sound left the microphone: begun %v audio %d ended %d kws %v", r.ears.begun, r.ears.audio, r.ears.ended, r.has("kws"))
	}
	if len(*got) != 0 || len(r.mind.turns) != 0 || !r.e.isFree() {
		t.Fatalf("dictated %v, turns %v, floor %s", *got, r.mind.turns, r.e.Turn.State)
	}
	r.e.tellStatus()
	if st := r.e.Status(); !st.HeardNone || st.Dictating {
		t.Fatalf("her status: %+v", st)
	}
	// asked again: it holds from now, and is told once
	r.e.nobodyUntil = time.Now().Add(time.Second)
	r.e.Hear(HearNobody, "asked")
	if time.Until(r.e.nobodyUntil) < NobodyHold-time.Second {
		t.Fatal("asked again, and it does not hold longer")
	}
	r.e.onTick()
	if r.e.Hearer() != HearNobody {
		t.Fatal("hers again while it is still asked for")
	}
	// an utterance begun while nobody hears stays nobody's when the hearing is hers again in its middle
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("secret")})
	r.e.nobodyUntil = time.Now().Add(-time.Second) // nobody asks any more (the screen is gone)
	r.e.onTick()
	if r.e.Hearer() != HearHer || len(*why) != 1 || (*why)[0] != "gone" {
		t.Fatalf("not hers again by itself, or not told why: %v %v", r.e.Hearer(), *why)
	}
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("the rest of the secret")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	if len(r.ears.begun) != 0 || r.ears.audio != 0 {
		t.Fatalf("the rest of a secret was sent: begun %v audio %d", r.ears.begun, r.ears.audio)
	}
	r.utter("Nina, what time is it?") // the control: hers again
	if len(r.mind.turns) != 1 || len(r.ears.begun) != 1 {
		t.Fatalf("hers again: turns %v, begun %v", r.mind.turns, r.ears.begun)
	}
}

// A field that turns secret while the person dictates into it: from then the sound goes nowhere, the transcriber is
// told the utterance ended, and what it still writes of it is dropped.
func TestAFieldThatTurnsSecretStopsTheSound(t *testing.T) {
	r, got, _ := newDictRig(t, Config{})
	r.e.Dictate(true, "asked")
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("my")})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "my"})
	r.e.Hear(HearNobody, "asked")
	if r.ears.ended != 1 {
		t.Fatalf("the transcriber was not told the utterance ended: %d", r.ears.ended)
	}
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("password")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "my", Final: true})
	if r.ears.audio != 1 || r.ears.ended != 1 || len(*got) != 1 || (*got)[0].final || len(r.mind.turns) != 0 {
		t.Fatalf("audio %d ended %d dictated %v turns %v", r.ears.audio, r.ears.ended, *got, r.mind.turns)
	}
}
