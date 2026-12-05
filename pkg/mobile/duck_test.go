package mobile

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

// The radio goes down for the person (the maintainer, 2026-12-05): her name heard asleep, and awake an utterance open,
// her reply or her voice, until the floor is free; it comes back after a short hold, not between her name and the
// words. CONTROL: asleep, a sound alone (the radio's own words: an utterance open) ducks nothing; awake and free with
// nobody speaking, nothing.
func TestTheRadioDucksForThePerson(t *testing.T) {
	cases := []struct {
		s    plugin.Status
		want bool
	}{
		{plugin.Status{Heeding: true, Hearing: true, Floor: "FREEs"}, true},             // her name heard, asleep
		{plugin.Status{Awake: true, Heeding: true, Hearing: true, Floor: "USER"}, true}, // awake, the person speaks
		{plugin.Status{Awake: true, Heeding: true, Replying: true, Floor: "SYSTEM"}, true},
		{plugin.Status{Awake: true, Heeding: true, Floor: "FREEu"}, false}, // CONTROL: awake, nobody speaks
		{plugin.Status{Hearing: true, Floor: "FREEs"}, false},              // CONTROL: asleep, the radio's own words
	}
	for i, c := range cases {
		if got := duckFor(c.s); got != c.want {
			t.Errorf("%d %+v: %v", i, c.s, got)
		}
	}
	var k ducker
	t0 := time.Now()
	if on, ch := k.step(t0, true); !on || !ch {
		t.Fatal("not ducked")
	}
	if on, ch := k.step(t0.Add(300*time.Millisecond), false); !on || ch {
		t.Fatal("up between her name and the words")
	}
	if on, ch := k.step(t0.Add(time.Second), false); on || !ch {
		t.Fatal("not back")
	}
}

func tone(db float64, n int) []byte {
	a := math.Pow(10, db/20) * math.Sqrt2 * 32767
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(a*math.Sin(float64(i)/5))))
	}
	return b
}

// The mic's level is measured while nobody speaks and she is silent, the radio on or off (the radio's leak past the
// echo canceller). CONTROL: a window with speech in it gives no level.
func TestTheMicLevelWithAndWithoutTheRadio(t *testing.T) {
	var m meter
	t0 := time.Now()
	m.add(t0, tone(-30, 1600), true, true, "media")
	f, ok := m.add(t0.Add(levelWindow), tone(-30, 1600), true, true, "media")
	if !ok || math.Abs(f["rms_db"].(float64)+30) > 0.5 || f["radio"] != true || f["usage"] != "media" {
		t.Fatalf("radio on: %v %v", f, ok)
	}
	m.add(t0.Add(levelWindow+time.Millisecond), tone(-30, 1600), false, true, "media")
	if f, ok := m.add(t0.Add(2*levelWindow+time.Millisecond), tone(-30, 1600), true, true, "media"); ok {
		t.Fatalf("CONTROL: speech counted: %v", f)
	}
	m.add(t0.Add(3*levelWindow), tone(-60, 1600), true, false, "media") // the radio off: a new window
	f, ok = m.add(t0.Add(4*levelWindow), tone(-60, 1600), true, false, "media")
	if !ok || math.Abs(f["rms_db"].(float64)+60) > 0.5 || f["radio"] != false {
		t.Fatalf("radio off: %v %v", f, ok)
	}
}
