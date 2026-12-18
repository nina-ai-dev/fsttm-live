package dialog

import (
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// The host's words are what the model is told (fsttm-live-generic phase A2); a field it leaves empty keeps the
// default. CONTROL: with none, the defaults, as before.
func TestTheHostsWordsAreToldTheModel(t *testing.T) {
	unclear := func(w config.Words) string {
		r := newRig(t, Config{FollowUp: 10 * time.Second, Words: w})
		r.utter("Nina, hi")
		r.reply("Hi!")
		r.e.onVad(audio.Event{Kind: audio.Start})
		r.e.onVad(audio.Event{Kind: audio.End})
		r.e.onHeard(live.Heard{Seq: r.e.seq, Final: true, Refused: true})
		if len(r.mind.turns) != 2 {
			t.Fatalf("turns: %q", r.mind.turns)
		}
		return r.mind.turns[1]
	}
	if got := unclear(config.Words{Unclear: "(Ask them to repeat.)\n"}); got != "(Ask them to repeat.)\n" {
		t.Fatalf("the host's words: %q", got)
	}
	if got := unclear(config.Words{}); got != config.DefaultWords.Unclear {
		t.Fatalf("CONTROL, the default: %q", got)
	}
	// a field left empty keeps its default beside one that is set
	w := config.Words{StopTail: ", stop the music."}.Or(config.DefaultWords)
	if w.StopTail != ", stop the music." || w.Woken != config.DefaultWords.Woken {
		t.Fatalf("Or: %+v", w)
	}
	// why it was cut, in words (config.Words.CutWhy), never the engine's name for it
	if got := (config.Words{ReadCut: "cut ({why}): "}).Cut("barge_in"); got != "cut ("+config.DefaultWords.CutWhy["barge_in"]+"): " {
		t.Fatalf("Cut: %q", got)
	}
}

// The host's names wake her and stand for a bare name (a stop for what plays is "NAME" + StopTail); the default name
// does not wake her then. CONTROL: with no names, the defaults of before ("Nina").
func TestTheHostsNamesWakeHer(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, Names: []string{"Ada"}})
	if named, _ := r.e.Attn.MatchWake("Nina, what time is it?"); named {
		t.Fatal("the default name still wakes her beside the host's")
	}
	if named, _ := r.e.Attn.MatchWake("hey Ada, what time is it?"); !named {
		t.Fatal("the host's name does not wake her")
	}
	if r.e.nameWord() != "Ada" {
		t.Fatalf("a bare name stands for %q", r.e.nameWord())
	}
	if r.e.Attn.Awake() {
		t.Fatal("start_asleep lost with the names")
	}
	c := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	if named, _ := c.e.Attn.MatchWake("Nina, what time is it?"); !named || c.e.nameWord() != "Nina" {
		t.Fatalf("CONTROL: no names, not the defaults (%v, %q)", named, c.e.nameWord())
	}
}

// Her name the transcriber invents in her echo is filler, whatever the host calls her. CONTROL: another word in its
// place is the person's.
func TestTheHostsNameIsNoBargeIn(t *testing.T) {
	r := newRig(t, Config{Names: []string{"Ada"}})
	if r.e.bargeIn(Novel("the lab unit for Ada please", "The lab unit is a fan")) {
		t.Fatal("her name in her echo took the floor")
	}
	if !r.e.bargeIn(Novel("the lab unit for Bob please", "The lab unit is a fan")) {
		t.Fatal("CONTROL: two words of the person's did not")
	}
	if strings.Contains(strings.Join(r.e.cfg.Names, " "), "Nina") {
		t.Fatal("names")
	}
}
