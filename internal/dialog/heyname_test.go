package dialog

import (
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// labelSpotter: a keyword's label for a frame of PCM, and one at the utterance's end (the second spotter's flush).
type labelSpotter struct {
	on  map[string]string
	end string
	fed bool
}

func (f *labelSpotter) Begin() { f.fed = false }
func (f *labelSpotter) Feed(p []byte) string {
	f.fed = true
	return f.on[string(p)]
}
func (f *labelSpotter) End() string {
	if !f.fed {
		return ""
	}
	return f.end
}

// a call alone, asleep: the first spotter knows only the name, the second the greeting before it too (sherpa's
// HEY_NINA for 39 of the 48 "Hey Nina" clips it heard, NINA for 70 of the 72 "Nina" ones, never HEY_NINA there). Her
// turn says what she was called, the way her name is written (the car, 2026-12-30: called with "Hey" before her
// name, the chat showed the name alone). Woken the same either way. After the first hit nothing more is fed (no more
// load): the second spotter's flush at the utterance's end says the rest.
func TestHerTurnSaysWhatSheWasCalled(t *testing.T) {
	call := func(first, second Spotter, frames ...string) *rig {
		t.Helper()
		r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: Spotters{first, second}})
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
		for _, f := range frames {
			r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte(f)})
		}
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 500 * time.Millisecond, Pitched: 400 * time.Millisecond})
		if !r.has("bare_name") || !r.e.Attn.Awake() || len(r.mind.turns) != 1 {
			t.Fatalf("not woken by her name alone: turns %v", r.mind.turns)
		}
		return r
	}
	oww := func() *labelSpotter { return &labelSpotter{on: map[string]string{"na": "NINA"}} }
	cases := []struct {
		name   string
		second *labelSpotter
		frames []string
		want   string
		fuller bool
	}{
		{"hey, the second at its end", &labelSpotter{end: "HEY_NINA"}, []string{"hey", "ni", "na"}, "Hey Nina", true},
		{"hey, both in one frame", &labelSpotter{on: map[string]string{"na": "HEY_NINA"}}, []string{"hey", "ni", "na"}, "Hey Nina", false},
		{"the name, both", &labelSpotter{end: "NINA"}, []string{"ni", "na"}, "Nina", false},
		{"hey, only the first", &labelSpotter{}, []string{"hey", "ni", "na"}, "Nina", false},
		{"hey, only the second", &labelSpotter{end: "HEY_NINA"}, []string{"hey", "ni", "nah"}, "Hey Nina", false},
	}
	for _, c := range cases {
		r := call(oww(), c.second, c.frames...)
		if said(r.mind.turns[0]) != c.want {
			t.Errorf("%s: her turn %q, want %q", c.name, said(r.mind.turns[0]), c.want)
		}
		if r.has("kws_fuller") != c.fuller {
			t.Errorf("%s: kws_fuller logged %v, want %v", c.name, r.has("kws_fuller"), c.fuller)
		}
		if n := countEv(r, "kws"); n != 1 {
			t.Errorf("%s: %d kws events, want the one that woke her", c.name, n)
		}
	}
}

// awake, a call alone the transcriber wrote nothing of (name_unwritten) is what she was called too
func TestAnUnwrittenCallSaysWhatSheWasCalled(t *testing.T) {
	r := newRig(t, Config{Wake: "local", Spotter: Spotters{&labelSpotter{on: map[string]string{"na": "NINA"}}, &labelSpotter{end: "HEY_NINA"}}})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("na")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 500 * time.Millisecond, Pitched: 400 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	if !r.has("name_unwritten") || len(r.mind.turns) != 1 || said(r.mind.turns[0]) != "Hey Nina" {
		t.Fatalf("awake, an unwritten call: turns %v", r.mind.turns)
	}
}

// what a keyword says she was called: only a keyword of more words that ends in her name keeps the words before it
func TestCalledBy(t *testing.T) {
	r := newRig(t, Config{})
	for hit, want := range map[string]string{
		"NINA": "Nina", "HEY_NINA": "Hey Nina", "OK_NINA": "Ok Nina", "HEY__NINA": "Hey Nina",
		"STOP": "Nina", "HEY_YOU": "Nina", "": "Nina",
	} {
		if got := r.e.calledBy(hit); got != want {
			t.Errorf("calledBy(%q) = %q, want %q", hit, got, want)
		}
	}
	if !fuller("HEY_NINA", "NINA") || fuller("NINA", "HEY_NINA") || fuller("NINA", "NINA") || fuller("", "") || !fuller("NINA", "") {
		t.Error("fuller: a keyword of more words is fuller, and only that")
	}
}

func countEv(r *rig, ev string) int {
	n := 0
	for _, e := range r.evs {
		if e == ev {
			n++
		}
	}
	return n
}

// said: a turn's words, without the context put before them
func said(turn string) string { return turn[strings.LastIndex(turn, "\n")+1:] }
