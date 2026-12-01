package dialog

import (
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

func count(xs []string, x string) (n int) {
	for _, y := range xs {
		if y == x {
			n++
		}
	}
	return
}

// A whole reply with words and no sound is asked for once more, with its words; that one silent too, no third.
func TestAReplyWithNoSoundIsAskedForOnce(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, Spoken: true})
	mute := func(said string) {
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	}
	r.utter("Nina, are you there?")
	mute("Da, te ascult.")
	if len(r.mind.turns) != 2 || !strings.Contains(r.mind.turns[1], `"Da, te ascult."`) || !r.has("silent_reply") {
		t.Fatalf("not asked again, or without its words: %q", r.mind.turns)
	}
	if s := r.turnTexts[len(r.turnTexts)-1]; s != "" {
		t.Errorf("her screens would show the request: %q", s)
	}
	mute("Da, te ascult.")
	if len(r.mind.turns) != 2 || count(r.evs, "silent_reply") != 1 {
		t.Fatalf("asked a third time: %q", r.mind.turns)
	}
	r.utter("what time is it") // CONTROL: one with sound, and the next silent one may be asked for again
	r.reply("Seven.")
	if len(r.mind.turns) != 3 {
		t.Fatalf("a reply with sound was asked for again: %q", r.mind.turns)
	}
	r.utter("and now")
	mute("Still seven.")
	if len(r.mind.turns) != 5 {
		t.Fatalf("a later silent reply: %q", r.mind.turns)
	}
}

// Where no sound is as it should be, or the reply was not whole, or it is not the time: nothing is asked again.
func TestAReplyIsNotAskedForAgainWhenItShouldNotBe(t *testing.T) {
	said := func(r *rig) { r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Yes."}) }
	done := func(r *rig, k live.MindKind) { r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: k}) }
	for name, c := range map[string]struct {
		cfg Config
		do  func(r *rig)
	}{
		"a text mind":              {Config{}, func(r *rig) { said(r); done(r, live.MindDone) }},
		"her voice is off":         {Config{Spoken: true, Silent: true}, func(r *rig) { said(r); done(r, live.MindDone) }},
		"no words either":          {Config{Spoken: true}, func(r *rig) { done(r, live.MindDone) }},
		"the session closed":       {Config{Spoken: true}, func(r *rig) { said(r); done(r, live.MindClosed) }},
		"the mind was interrupted": {Config{Spoken: true}, func(r *rig) { said(r); done(r, live.MindInterrupted); done(r, live.MindDone) }},
		"the person is speaking": {Config{Spoken: true}, func(r *rig) {
			said(r)
			r.e.onVad(audio.Event{Kind: audio.Start})
			done(r, live.MindDone)
		}},
		"she went to sleep": {Config{Spoken: true}, func(r *rig) { said(r); r.e.Attn.OnUtterance("nina go to sleep"); done(r, live.MindDone) }},
		"given up on": {Config{Spoken: true, ReplyTimeout: time.Millisecond}, func(r *rig) {
			said(r)
			time.Sleep(5 * time.Millisecond)
			r.e.onTick()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c.cfg.FollowUp = 10 * time.Second
			r := newRig(t, c.cfg)
			r.utter("Nina, are you there?")
			c.do(r)
			if len(r.mind.turns) != 1 || r.has("silent_reply") {
				t.Errorf("asked again: %q", r.mind.turns)
			}
			if r.e.replying {
				t.Error("CONTROL: the reply did not end, so this shows nothing")
			}
		})
	}
}

// Awake, her name alone heard by the wake word, and a transcript with no words: she answers to her name, once.
func TestHerNameWithNoTranscriptIsAnswered(t *testing.T) {
	type sound struct{ voiced, pitched time.Duration }
	name := sound{340 * time.Millisecond, 300 * time.Millisecond} // as it was on 2026-12-01 19:15:13
	for what, c := range map[string]struct {
		pcm  string
		s    sound
		h    live.Heard
		want int
	}{
		"her name":                       {"nina", name, live.Heard{Final: true}, 1},
		"the wake word heard nothing":    {"other", name, live.Heard{Final: true}, 0},
		"too short for a name":           {"nina", sound{100 * time.Millisecond, 80 * time.Millisecond}, live.Heard{Final: true}, 0},
		"a sentence's length":            {"nina", sound{1200 * time.Millisecond, time.Second}, live.Heard{Final: true}, 0},
		"no pitch, and no voice heard":   {"nina", sound{340 * time.Millisecond, 0}, live.Heard{Final: true}, 0},
		"it has words, which are a turn": {"nina", name, live.Heard{Final: true, Text: "Nina, what time is it?"}, 1},
		"late":                           {"nina", name, live.Heard{Final: true, Late: true}, 0},
	} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t, Config{FollowUp: 10 * time.Second, Wake: "local", Spotter: &fakeSpotter{on: map[string]bool{"nina": true}}})
			r.utter("Nina, are you there?")
			r.reply("Yes.")
			n := len(r.mind.turns)
			r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
			r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte(c.pcm)})
			r.e.onVad(audio.Event{Kind: audio.End, Voiced: c.s.voiced, Pitched: c.s.pitched})
			c.h.Seq = r.e.seq
			r.e.onHeard(c.h)
			if got := len(r.mind.turns) - n; got != c.want {
				t.Fatalf("%d turns, want %d: %q", got, c.want, r.mind.turns)
			}
			if answered := c.want == 1 && c.h.Text == ""; r.has("name_unwritten") != answered {
				t.Errorf("name_unwritten %v, want %v", r.has("name_unwritten"), answered)
			}
			if c.want == 1 {
				r.reply("Yes?")
				r.e.onHeard(live.Heard{Seq: c.h.Seq, Final: true})
				if len(r.mind.turns)-n != 1 {
					t.Errorf("answered twice: %q", r.mind.turns)
				}
			}
		})
	}
}
