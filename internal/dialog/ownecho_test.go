package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// inHerReply: her answer plays, two seconds into it, on a device with no canceller; learned is what it learns of her echo.
func inHerReply(t *testing.T, said string, onlyEcho bool) (r *rig, learned *[]audio.Loudest) {
	t.Helper()
	learned = &[]audio.Loudest{}
	r = newRig(t, Config{HeardEcho: func(e audio.Loudest) { *learned = append(*learned, e) }, OnlyEcho: func() bool { return onlyEcho }})
	r.utter("Nina, bring the driver chair closer.")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.firstT = time.Now().Add(-2 * time.Second)
	r.spk.pos = [2]time.Duration{2 * time.Second, 4 * time.Second}
	return r, learned
}

// Her own words heard back pause her no longer than until they are read, and tell how loud her echo is (the car,
// 2026-12-31: 3.4 s of silence twice in one short answer).
func TestHerOwnWordsDoNotHoldHerPaused(t *testing.T) {
	r, learned := inHerReply(t, "I cannot adjust the seats from here, that is done by hand.", false)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	if !r.spk.paused {
		t.Fatal("not paused on a voice over hers")
	}
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 300 * time.Millisecond, Loudest: audio.Loudest{Voice: -29, Word: -27}})
	r.e.onHeard(live.Heard{Seq: seq, Text: "I cannot adjust", Final: true})
	if r.spk.paused || r.has("barge_hold") || !r.has("barge_resume") || r.spk.cuts != 0 {
		t.Fatalf("still paused for her own words (cuts %d)", r.spk.cuts)
	}
	if len(*learned) != 1 || (*learned)[0].Voice != -29 {
		t.Fatalf("her echo's level: %v", *learned)
	}
	// the person's words, late, for the same sound: theirs all the same
	r.e.onHeard(live.Heard{Seq: seq, Text: "I cannot adjust stop please", Final: true, Late: true})
	if r.spk.cuts != 1 {
		t.Fatal("the person's late words were lost")
	}
}

// CONTROL: a transcript with no words yet says nothing: she waits for a late one, and learns no level.
func TestAnEmptyTranscriptStillHoldsHer(t *testing.T) {
	r, learned := inHerReply(t, "I cannot adjust the seats from here, that is done by hand.", false)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 300 * time.Millisecond, Loudest: audio.Loudest{Voice: -20, Word: -18}})
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	if !r.spk.paused || !r.has("barge_hold") || len(*learned) != 0 {
		t.Fatalf("resumed on an empty transcript, or learned from it (%v)", *learned)
	}
}

// "part way" in her own voice was heard as "wait" and cut her (the car, 2026-12-31). No louder than her echo, a stop
// word waits for the utterance's words: hers, and she goes on; the person's, and it stops her.
func TestAStopWordNoLouderThanHerEchoWaitsForTheWords(t *testing.T) {
	said := "I cannot open windows part way, only all the way. Shall I open it fully for you?"
	for _, c := range []struct {
		name, heard string
		only        bool
		cuts        int
	}{
		{"her own words", "I cannot open windows partway, only all the way. Shall I", true, 0},
		{"the person's, as quiet as her echo", "I cannot open windows wait", true, 1},
		{"CONTROL: louder than her echo", "", false, 1},
	} {
		r, _ := inHerReply(t, said, c.only)
		r.e.onVad(audio.Event{Kind: audio.Start})
		seq := r.e.seq
		r.e.StopWord("Wait.")
		if now := r.spk.cuts; now != 0 && c.only || now != 1 && !c.only {
			t.Fatalf("%s: cuts at the stop word %d", c.name, now)
		}
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Loudest: audio.Loudest{Voice: -29, Word: -27}})
		if c.heard != "" {
			r.e.onHeard(live.Heard{Seq: seq, Text: c.heard, Final: true})
		}
		if r.spk.cuts != c.cuts {
			t.Fatalf("%s: cuts %d, want %d", c.name, r.spk.cuts, c.cuts)
		}
	}
}
