package dialog

import (
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// overHer: a rig with her reply under way (no "wait" and no "news" in it).
func overHer(t *testing.T) *rig {
	r := newRig(t, Config{})
	r.utter("Nina, what is the weather tomorrow?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Tomorrow is sunny with a light wind from the west and a high of twelve degrees in the afternoon."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.firstT = time.Now().Add(-time.Second)
	r.spk.pos = [2]time.Duration{time.Second, 4 * time.Second}
	return r
}

// "WAIT, WHAT ABOUT THE NEWS?" OVER HER IS ONE TURN WITH ALL ITS WORDS, whichever hears it first: the level's barge-in
// (an utterance, her voice paused) or the device's spotter (StopWord), and when the spotter hears "Wait" before the
// endpointer opens (on the words after it, her voice cut). CONTROLs: the word alone, nothing opening, is the turn
// after the hold; an utterance that turns out noise leaves the word the turn.
func TestAStopWordAndTheLevelsBargeInMakeOneTurn(t *testing.T) {
	const sentence = "Wait, what about the news?"
	one := func(name string, r *rig) {
		t.Helper()
		if n := len(r.mind.turns); n != 2 {
			t.Fatalf("%s: %d turns %q, want her first and one", name, n, r.mind.turns)
		}
		last := strings.ToLower(r.mind.turns[1])
		if !strings.Contains(last, "wait") || !strings.Contains(last, "what about the news") {
			t.Fatalf("%s: the turn %q lacks words", name, r.mind.turns[1])
		}
		if r.spk.cuts != 1 {
			t.Fatalf("%s: cuts %d", name, r.spk.cuts)
		}
	}
	// the level first: an utterance, her voice paused, then the spotter
	r := overHer(t)
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.Barge})
	r.e.StopWord("Wait.")
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1500 * time.Millisecond, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: sentence, Final: true})
	one("level first", r)
	// the spotter first, in the utterance, then the level
	r = overHer(t)
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq = r.e.seq
	r.e.StopWord("Wait.")
	r.e.onVad(audio.Event{Kind: audio.Barge})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1500 * time.Millisecond, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: seq, Text: sentence, Final: true})
	one("spotter first", r)
	// the spotter before any utterance: the endpointer opens on the rest; its transcript lacks the word
	r = overHer(t)
	r.e.StopWord("Wait.")
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq = r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: 800 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "What about the news?", Final: true})
	one("spotter before the utterance", r)
	if !r.has("stop_word_joins") || !r.has("stop_word_lead") {
		t.Fatal("spotter before the utterance: not joined")
	}
	(<-r.e.Ctl)(r.e) // the hold's timer: nothing more
	one("spotter before the utterance, after the hold", r)
	// CONTROL: the word alone, no utterance: the turn after the hold
	r = overHer(t)
	r.e.StopWord("Wait.")
	(<-r.e.Ctl)(r.e)
	if len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "\nWait.") {
		t.Fatalf("CONTROL, the word alone: %q", r.mind.turns)
	}
	// CONTROL: the utterance it joined was noise: the word is the turn
	r = overHer(t)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.StopWord("Wait.")
	r.e.onVad(audio.Event{Kind: audio.Noise, Dur: 300 * time.Millisecond})
	if len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "\nWait.") {
		t.Fatalf("CONTROL, noise: %q", r.mind.turns)
	}
}

// A STOP WORD FROM THE TAIL OF THE SPOTTER'S QUEUE, HER VOICE ALREADY ENDED, IS NOT A STOP: stop_word_idle, nothing
// cut, no turn, no turn held. CONTROL: the same word while her voice plays cuts it.
func TestAStopWordAfterHerVoiceEndedIsIdle(t *testing.T) {
	r := newRig(t, Config{})
	r.utter("Nina, what is the weather tomorrow?")
	r.reply("Tomorrow is sunny with a light wind from the west.")
	r.e.StopWord("Stop.")
	if r.spk.cuts != 0 || len(r.mind.turns) != 1 || !r.has("stop_word_idle") || r.e.stopHold != "" {
		t.Fatalf("after her voice: cuts %d, turns %q, held %q", r.spk.cuts, r.mind.turns, r.e.stopHold)
	}
	r = overHer(t)
	r.e.StopWord("Stop.")
	if r.spk.cuts != 1 {
		t.Fatalf("CONTROL, over her voice: cuts %d", r.spk.cuts)
	}
}
