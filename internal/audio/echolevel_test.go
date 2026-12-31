package audio

import (
	"encoding/binary"
	"io"
	"math"
	"os"
	"testing"
	"time"
)

func barges(evs []Event) (n int) {
	for _, e := range evs {
		if e.Kind == Barge {
			n++
		}
	}
	return n
}

// With no reference her echo is over the fixed barge level (-38). Once its level is learned, a voice as loud is no
// barge-in, and one clearly louder still is. CONTROL: before it is learned, her echo is taken for a person.
func TestALearnedEchoIsNoVoiceOverHers(t *testing.T) {
	run := func(learned bool, gain float64) (int, bool) {
		lv := NewLevels(0, 0)
		lv.NoMargin()
		if learned {
			for _, db := range []float64{-30, -29.8, -32.3, -31.6} { // as measured on the car's VM
				lv.HeardEcho(Loudest{Voice: db, Word: db})
			}
		}
		ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, BargeLevel: -38, Levels: lv}
		evs := runLevels(t, ep, 200, func(i int) Frame {
			if i >= 50 && i < 125 {
				return Frame{PCM: quietBuzz(i, gain)}
			}
			return Frame{PCM: make([]byte, frameByte)}
		}, nil)
		return barges(evs), lv.OnlyEcho(3 * time.Second)
	}
	// buzz is about -20 dBFS: 0.32 is -30, her echo; 0.8 is -22, the person
	if n, _ := run(false, 0.32); n != 1 {
		t.Fatalf("CONTROL: not learned, her echo: %d barges", n)
	}
	if n, only := run(true, 0.32); n != 0 || !only {
		t.Fatalf("her echo: %d barges, only echo %v", n, only)
	}
	if n, only := run(true, 0.8); n != 1 || only {
		t.Fatalf("the person: %d barges, only echo %v", n, only)
	}
}

func TestTheLearnedEchoFollowsHerLoudness(t *testing.T) {
	lv := NewLevels(0, 0)
	if _, ok := lv.Echo(); ok || lv.OnlyEcho(0) {
		t.Fatal("known before it was heard")
	}
	lv.HeardEcho(Loudest{}) // not measured: no level
	lv.HeardEcho(Loudest{Voice: -120, Word: -120})
	for _, db := range []float64{-30, -30, -30, -30, -20, -20, -20, -20} {
		lv.HeardEcho(Loudest{Voice: db, Word: db})
	}
	for range 4 {
		lv.HeardEcho(Loudest{Voice: -26, Word: -25})
	}
	if e, _ := lv.Echo(); e.Voice != -26 || e.Word != -25 {
		t.Fatalf("her echo now: %v", e)
	}
	if lv.OnlyEcho(0) {
		t.Fatal("with a reference the margin tells, not this")
	}
}

// By hand, with her recorded voice (HER_VOICE: 48 kHz mono S16, some sentences): each sentence played after the others
// were learned. How often she would pause for herself, and how often a person this much louder is still heard.
func TestHerRecordedVoice(t *testing.T) {
	f, err := os.Open(os.Getenv("HER_VOICE"))
	if err != nil {
		t.Skip("HER_VOICE: no recording")
	}
	defer f.Close()
	raw, _ := io.ReadAll(f)
	var pcm []float64
	for i := 0; i+6 <= len(raw); i += 6 {
		s := 0.0
		for k := 0; k < 3; k++ {
			s += float64(int16(binary.LittleEndian.Uint16(raw[i+2*k:])))
		}
		pcm = append(pcm, s/3)
	}
	run := func(gain float64, echo []Loudest) (ends []Event, barge []bool) {
		lv := NewLevels(0, 0)
		lv.NoMargin()
		for _, e := range echo {
			lv.HeardEcho(e)
		}
		ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, BargeLevel: -38, Levels: lv}
		b := false
		for _, e := range runLevels(t, ep, len(pcm)/320, func(i int) Frame {
			b := make([]byte, frameByte)
			for k := 0; k < 320; k++ {
				binary.LittleEndian.PutUint16(b[2*k:], uint16(int16(math.Max(-32768, math.Min(32767, pcm[i*320+k]*gain)))))
			}
			return Frame{PCM: b}
		}, nil) {
			switch e.Kind {
			case Barge:
				b = true
			case End:
				ends, barge, b = append(ends, e), append(barge, b), false
			}
		}
		return ends, barge
	}
	base, _ := run(1, nil)
	at := math.Pow(10, (-30-base[0].Level)/20) // her echo at -30 dBFS
	echo, _ := run(at, nil)
	for _, over := range []float64{0, 2, 4, 6, 8} {
		n := 0
		for i := range echo {
			var others []Loudest
			for k, e := range echo {
				if k != i {
					others = append(others, e.Loudest)
				}
			}
			if _, b := run(at*math.Pow(10, over/20), others); i < len(b) && b[i] {
				n++
			}
		}
		t.Logf("%+v dB: %d of %d sentences are a voice over hers", over, n, len(echo))
	}
	for _, e := range echo {
		t.Logf("mean %v, held 160 ms %.1f, 80 ms %.1f", e.Level, e.Loudest.Voice, e.Loudest.Word)
	}
}
