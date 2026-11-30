package audio

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// buzz: 20 ms of a voiced-like 16 kHz sound (a 140 Hz fundamental and its harmonics), at about -20 dBFS.
func buzz(i int) []byte {
	b := make([]byte, frameByte)
	for k := 0; k < frameByte/2; k++ {
		tt := float64(i*frameByte/2+k) / Rate
		v := 0.0
		for h := 1; h <= 12; h++ {
			v += math.Sin(2*math.Pi*140*float64(h)*tt) / float64(h)
		}
		binary.LittleEndian.PutUint16(b[2*k:], uint16(int16(v*3000)))
	}
	return b
}

// runConfirm: 1 s of quiet, 1.5 s of buzz, 1.5 s of quiet through an endpointer whose Confirm hears a voice from
// frame `from` of the buzz on (-1: never).
func runConfirm(t *testing.T, from int, shadow bool) []Event {
	t.Helper()
	k := 0 // Confirm is called once per frame, in order: its own count is the frame's index
	ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second,
		Shadow: shadow, Confirm: func([]byte) bool { i := k; k++; return from >= 0 && i >= 50+from && i < 125 }}
	in, out := make(chan Frame, 300), make(chan Event, 300)
	for i := 0; i < 200; i++ {
		pcm := make([]byte, frameByte)
		if i >= 50 && i < 125 {
			pcm = buzz(i)
		}
		in <- Frame{PCM: pcm}
	}
	close(in)
	go func() { _ = ep.Run(in, out); close(out) }()
	var evs []Event
	for e := range out {
		evs = append(evs, e)
	}
	return evs
}

func kinds(evs []Event) (start, noise, end int, s, e Event) {
	for _, ev := range evs {
		switch ev.Kind {
		case Start:
			start++
			s = ev
		case Noise:
			noise++
		case End:
			end++
			e = ev
		}
	}
	return
}

// A keyboard's burst the confirming detector never hears as a voice: nothing starts, nothing is sent, a Noise.
func TestUnconfirmedIsNoise(t *testing.T) {
	evs := runConfirm(t, -1, false)
	start, noise, end, _, _ := kinds(evs)
	if start != 0 || end != 0 || noise != 1 || len(evs) != 1 {
		t.Fatalf("starts %d ends %d noise %d (events %d): want one Noise only", start, end, noise, len(evs))
	}
}

// A voice heard 10 frames in: it starts then, with all its audio from the pre-roll on (nothing lost to the wait).
func TestConfirmedStartsWithAllItsAudio(t *testing.T) {
	evs := runConfirm(t, 10, false)
	start, noise, end, s, e := kinds(evs)
	if start != 1 || end != 1 || noise != 0 {
		t.Fatalf("starts %d ends %d noise %d", start, end, noise)
	}
	if !s.Confirmed || s.ConfirmAt <= 0 || !e.Confirmed {
		t.Fatalf("not marked confirmed: start %+v", s.ConfirmAt)
	}
	if got := len(s.PCM) / frameByte; got < 25+5 { // the pre-roll (25 frames) and the held frames up to the voice
		t.Fatalf("the start carried %d frames: the held audio was lost", got)
	}
	if evs[0].Kind != Start {
		t.Fatalf("audio before the start: %v", evs[0].Kind)
	}
}

// Shadow: it only judges; the utterance starts at once and its End says it was not heard.
func TestShadowStartsAndJudges(t *testing.T) {
	evs := runConfirm(t, -1, true)
	start, noise, end, _, e := kinds(evs)
	if start != 1 || end != 1 || noise != 0 || e.Confirmed {
		t.Fatalf("starts %d ends %d noise %d confirmed %v", start, end, noise, e.Confirmed)
	}
}

// the noise filter switched off (Gate false): every utterance starts at once, and its end still says whether the
// detector heard a voice (her name's check trusts it)
func TestGateOffJudgesWithoutHolding(t *testing.T) {
	k := 0
	ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second,
		Confirm: func([]byte) bool { i := k; k++; return i >= 60 && i < 125 }, Gate: func() bool { return false }}
	in, out := make(chan Frame, 300), make(chan Event, 300)
	for i := 0; i < 200; i++ {
		pcm := make([]byte, frameByte)
		if i >= 50 && i < 125 {
			pcm = buzz(i)
		}
		in <- Frame{PCM: pcm}
	}
	close(in)
	go func() { _ = ep.Run(in, out); close(out) }()
	var evs []Event
	for e := range out {
		evs = append(evs, e)
	}
	start, noise, end, s, e := kinds(evs)
	if start != 1 || end != 1 || noise != 0 || s.Confirmed || !e.Confirmed {
		t.Fatalf("starts %d ends %d noise %d; start confirmed %v, end confirmed %v", start, end, noise, s.Confirmed, e.Confirmed)
	}
}
