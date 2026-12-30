package dialog

import (
	"strings"
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// overHerWith: her reply under way, with the engine's config (StopDone or not).
func overHerWith(t *testing.T, cfg Config) *rig {
	t.Helper()
	r := newRig(t, cfg)
	r.utter("Nina, what is the weather tomorrow?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Tomorrow is sunny with a light wind from the west and a high of twelve degrees in the afternoon."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.firstT = time.Now().Add(-time.Second)
	r.spk.pos = [2]time.Duration{time.Second, 4 * time.Second}
	return r
}

// over: words said over her voice, as the transcript's barge-in takes them (the level pauses her, the final decides)
func over(r *rig, text string) {
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.Barge})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 500 * time.Millisecond, Pitched: 400 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
}

// done: the stop did what it was for: cut once, no turn after her first, the floor free, she awake, the event says why
func done(t *testing.T, name string, r *rig) {
	t.Helper()
	if !r.has("stop_done") || len(r.mind.turns) != 1 || r.spk.cuts != 1 || !r.e.isFree() || !r.e.Attn.Awake() {
		t.Errorf("%s: stop_done %v, turns %d %q, cuts %d, floor %s, awake %v", name, r.has("stop_done"), len(r.mind.turns),
			r.mind.turns, r.spk.cuts, r.e.Turn.State, r.e.Attn.Awake())
	}
}

// turned: the words were her turn, as before
func turned(t *testing.T, name string, r *rig, want string) {
	t.Helper()
	if r.has("stop_done") || len(r.mind.turns) != 2 || !strings.Contains(strings.ToLower(r.mind.turns[1]), strings.ToLower(want)) {
		t.Errorf("%s: stop_done %v, turns %q, want a turn with %q", name, r.has("stop_done"), r.mind.turns, want)
	}
}

var stopDoneOn = Config{StopDone: true, FollowUp: 10 * time.Second}

// "STOP." OVER HER VOICE, THAT CUT HER, IS THE STOP BUTTON BY VOICE (the car, 2026-12-30: "stop works. but she tells
// nothing was playing, nothing to stop"): no turn to her mind, no tool, no word; awake and listening. The same for
// "Wait.", "Hold on." and her name or "please" or "now" with them. CONTROLs: off (as before, a persona that answers
// "Okay."), more words, a stop for the radio, something playing or hushed, a stop when she is not speaking.
func TestABareStopThatCutHerIsDone(t *testing.T) {
	for _, w := range []string{"Stop.", "Stop!", "Wait.", "Hold on.", "Nina, stop.", "Stop please.", "Stop now.", "Stop, stop."} {
		r := overHerWith(t, stopDoneOn)
		over(r, w)
		done(t, w, r)
	}
	// CONTROL: off, the word is her turn, as before
	r := overHerWith(t, Config{})
	over(r, "Stop.")
	turned(t, "off", r, "stop")
	// CONTROL: more words: a turn
	for _, w := range []string{"Stop, what about the news?", "Stop the radio.", "Wait, I meant Friday.", "Hold it."} {
		r := overHerWith(t, stopDoneOn)
		over(r, w)
		turned(t, w, r, strings.Fields(strings.Trim(w, ".?"))[0][:3])
	}
	// CONTROL: program audio plays: the stop may be for it, her tool stops it
	// (words over her while a song plays are the song's unless they name her: "Nina, stop.")
	r = overHerWith(t, stopDoneOn)
	r.e.Program(true)
	over(r, "Nina, stop.")
	turned(t, "a program playing", r, "stop")
	// CONTROL: program audio was playing when this talk hushed it (paused, so no longer playing)
	r = newRig(t, stopDoneOn)
	r.e.Program(true)
	r.e.Hush("name")
	r.e.Program(false)
	r.utter("Nina, what is the weather tomorrow?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Tomorrow is sunny with a light wind from the west."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.firstT = time.Now().Add(-time.Second)
	over(r, "Stop.")
	turned(t, "a program hushed for the talk", r, "stop")
	// CONTROL: she is not speaking (her reply over): a turn, as before
	r = newRig(t, stopDoneOn)
	r.utter("Nina, what is the weather tomorrow?")
	r.reply("Sunny.")
	r.utter("Stop.")
	turned(t, "not speaking", r, "stop")
}

// both ways to it: the device's stop word (StopWord) alone, in an utterance that turns out noise, in one whose
// transcript is the same word; and a reading of her narration cut the same way. CONTROL: the device's word with more
// words in the transcript is a turn.
func TestTheDevicesStopWordIsDoneToo(t *testing.T) {
	r := overHerWith(t, stopDoneOn)
	r.e.StopWord("Stop.")
	(<-r.e.Ctl)(r.e) // the hold's time: no utterance joined
	done(t, "the device's word alone", r)

	r = overHerWith(t, stopDoneOn)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.StopWord("Stop.")
	r.e.onVad(audio.Event{Kind: audio.Noise})
	done(t, "the device's word, its utterance noise", r)

	r = overHerWith(t, stopDoneOn)
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.StopWord("Stop.")
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 400 * time.Millisecond, Pitched: 300 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Stop.", Final: true})
	done(t, "the device's word, the transcript the same", r)

	// CONTROL: the transcript says more: one turn with all of it
	r = overHerWith(t, stopDoneOn)
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq = r.e.seq
	r.e.StopWord("Stop.")
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1200 * time.Millisecond, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Stop, what about the news?", Final: true})
	turned(t, "the device's word, more words", r, "news")

	// her narration, cut by a voice: the same
	r = newRig(t, stopDoneOn)
	n := r.narrRig(t)
	r.utter("Nina, why do you play the music")
	r.reply("Let me look.")
	r.e.Narrate("You moved on from jazz quickly, so I chose something calmer.")
	r.e.tryNarrate()
	if len(n.texts) != 1 {
		t.Fatalf("no narration read: %q", n.texts)
	}
	n.out(make([]byte, 4800))
	r.pump()
	r.utter("Stop.")
	if !r.has("narrator_cut") || !r.has("stop_done") || len(r.mind.turns) != 1 {
		t.Errorf("a narration cut by a stop: narrator_cut %v stop_done %v turns %q", r.has("narrator_cut"), r.has("stop_done"), r.mind.turns)
	}
}

// after it her next turn knows how far she was heard, as after the panel's button (with StopDone): "Go on." makes
// sense. CONTROL: off, the button leaves nothing to explain (as before).
func TestAfterAStopHerNextTurnKnowsWhatWasHeard(t *testing.T) {
	r := overHerWith(t, stopDoneOn)
	over(r, "Stop.")
	r.utter("Go on.")
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(You were interrupted") || !strings.HasSuffix(r.mind.turns[1], "Go on.") {
		t.Fatalf("after a stop by voice: %q", r.mind.turns)
	}
	r = overHerWith(t, stopDoneOn)
	r.e.Stop()
	r.utter("Go on.")
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(You were interrupted") {
		t.Fatalf("after the button, StopDone: %q", r.mind.turns)
	}
	if r.e.Turn.State == fsm.User {
		t.Fatal("the floor kept")
	}
	// CONTROL: off, as before: the button leaves no note, and "go on" is for what was playing (she sleeps)
	r = overHerWith(t, Config{})
	r.e.Stop()
	r.utter("Tell me more.")
	if len(r.mind.turns) != 2 || strings.HasPrefix(r.mind.turns[1], "(You were interrupted") {
		t.Fatalf("CONTROL, after the button, off: %q", r.mind.turns)
	}
	r = overHerWith(t, Config{})
	r.e.Stop()
	r.utter("Go on.")
	if len(r.mind.turns) != 1 || !r.has("continue") {
		t.Fatalf("CONTROL, \"go on\" after the button, off: %q", r.mind.turns)
	}
	// CONTROL: StopDone, but program audio was hushed for the talk: "go on" is for it, as before
	r = newRig(t, stopDoneOn)
	r.e.Program(true)
	r.e.Hush("name")
	r.e.Program(false)
	r.utter("Nina, what is the weather tomorrow?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Tomorrow is sunny with a light wind from the west."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.Stop()
	r.utter("Go on.")
	if len(r.mind.turns) != 1 || !r.has("continue") {
		t.Fatalf("CONTROL, \"go on\" with a program hushed: %q", r.mind.turns)
	}
}

// THE WAYS PEOPLE SAY IT (the car, 2026-12-30: "Okay, stop." over her went on as a turn, and her mind called a tool to
// stop a sound): a stop word with her name and the small words around it, and what only her voice does, are done as
// "Stop." is. Each with its CONTROL: the same words and one more, outside the set, are a turn. And CONTROLs that stay
// turns: a stop for something else, a wait with what was meant, "Okay" or "Right" with no stop word.
func TestEverydayFormsOfAStopAreDone(t *testing.T) {
	for _, w := range []string{"Okay, stop.", "Okay stop.", "OK, stop.", "Alright, stop.", "All right, stop.", "Stop it.",
		"That's enough, thanks.", "That’s enough.", "Be quiet.", "No, wait.", "Oh, hold on.", "Just stop, thank you.",
		"Well, stop now.", "Yes, okay, stop.", "Stop talking.", "Stop reading, please.", "Nina, stop speaking.", "Shut up.",
		"Hey, quiet please.", "Right, so, stop."} {
		r := overHerWith(t, stopDoneOn)
		over(r, w)
		done(t, w, r)
		r = overHerWith(t, stopDoneOn) // CONTROL: one word more, outside the set
		over(r, w+" Later.")
		turned(t, "CONTROL "+w+" Later.", r, "later")
	}
	for _, w := range []string{"Okay.", "Right."} { // a backchannel over her, as before: no stop, no turn
		r := overHerWith(t, stopDoneOn)
		over(r, w)
		if r.has("stop_done") || len(r.mind.turns) != 1 {
			t.Errorf("CONTROL %s: stop_done %v, turns %q", w, r.has("stop_done"), r.mind.turns)
		}
	}
	for _, w := range []string{"Stop the radio.", "Stop the timer.", "Stop there and tell me the rest.", "Wait, I meant Friday.",
		"Okay, thanks.", "Stop talking about the weather.", "Shut the window.", "Is it raining?"} {
		r := overHerWith(t, stopDoneOn)
		over(r, w)
		turned(t, "CONTROL "+w, r, strings.Fields(strings.Trim(w, ".?"))[0][:2])
	}
}

// A NET FOR THE FORMS THE SET DOES NOT KNOW (other languages too): words that cut her and go on as a turn, StopDone on,
// tell her mind her voice is already stopped and, if they ask only for that, nothing is left to do (Words.StopCut,
// the host's to say otherwise). By the barge-in's way and the device's word. CONTROLs: off; a bare stop (done, no turn
// at all); a program playing (the stop may be for it); she was not speaking (nothing was cut); a host's own line.
func TestAStopThatGoesOnAsATurnTellsHerHerVoiceIsStopped(t *testing.T) {
	stopped := func(turn string) bool { return strings.Contains(turn, "Your voice is already stopped") }
	r := overHerWith(t, stopDoneOn)
	over(r, "Halt, bitte.")
	if len(r.mind.turns) != 2 || !stopped(r.mind.turns[1]) || !strings.HasPrefix(r.mind.turns[1], "(You were interrupted") ||
		!strings.HasSuffix(r.mind.turns[1], "Halt, bitte.") {
		t.Fatalf("words that cut her, a turn: %q", r.mind.turns)
	}
	r.reply("Okay.")
	r.utter("Play some jazz.") // once: the next turn is a turn as any
	if len(r.mind.turns) != 3 || stopped(r.mind.turns[2]) {
		t.Fatalf("the note again on the next turn: %q", r.mind.turns)
	}
	r = overHerWith(t, stopDoneOn) // the device's word, the transcript more
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.StopWord("Stop.")
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1200 * time.Millisecond, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Stop, what about the news?", Final: true})
	if len(r.mind.turns) != 2 || !stopped(r.mind.turns[1]) {
		t.Fatalf("the device's word, more words: %q", r.mind.turns)
	}
	// CONTROL: off, as before
	r = overHerWith(t, Config{})
	over(r, "Halt, bitte.")
	if len(r.mind.turns) != 2 || stopped(r.mind.turns[1]) || !strings.HasPrefix(r.mind.turns[1], "(You were interrupted") {
		t.Fatalf("CONTROL, off: %q", r.mind.turns)
	}
	// CONTROL: a program plays: the stop may be for it, no such note
	r = overHerWith(t, stopDoneOn)
	r.e.Program(true)
	over(r, "Nina, stop the music.")
	if len(r.mind.turns) != 2 || stopped(r.mind.turns[1]) {
		t.Fatalf("CONTROL, a program playing: %q", r.mind.turns)
	}
	// CONTROL: she was not speaking: nothing was cut
	r = newRig(t, stopDoneOn)
	r.utter("Nina, what is the weather tomorrow?")
	r.reply("Sunny.")
	r.utter("Halt, bitte.")
	if len(r.mind.turns) != 2 || stopped(r.mind.turns[1]) {
		t.Fatalf("CONTROL, not speaking: %q", r.mind.turns)
	}
	// a host's own line
	cfg := stopDoneOn
	cfg.Words.StopCut = "(Stopped by the person.)\n"
	r = overHerWith(t, cfg)
	over(r, "Halt, bitte.")
	if len(r.mind.turns) != 2 || stopped(r.mind.turns[1]) || !strings.Contains(r.mind.turns[1], "(Stopped by the person.)") {
		t.Fatalf("the host's line: %q", r.mind.turns)
	}
}
