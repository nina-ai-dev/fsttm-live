package audio

import (
	"encoding/binary"
	"reflect"
	"testing"
	"time"
)

// quietBuzz: buzz at a gain (1: about -20 dBFS).
func quietBuzz(i int, gain float64) []byte {
	b := buzz(i)
	for k := 0; k < len(b); k += 2 {
		binary.LittleEndian.PutUint16(b[k:], uint16(int16(float64(int16(binary.LittleEndian.Uint16(b[k:])))*gain)))
	}
	return b
}

// runLevels: frames through an endpointer, at(i) called before frame i is sent (in order, one at a time).
func runLevels(t *testing.T, ep *Endpointer, n int, frame func(i int) Frame, at func(i int)) []Event {
	t.Helper()
	in, out := make(chan Frame), make(chan Event, 400)
	done := make(chan struct{})
	go func() { _ = ep.Run(in, out); close(out); close(done) }()
	for i := 0; i < n; i++ {
		if at != nil {
			at(i)
		}
		in <- frame(i)
	}
	close(in)
	<-done
	var evs []Event
	for e := range out {
		evs = append(evs, e)
	}
	return evs
}

func quietUtterances(i int) Frame { // two utterances of a quiet voice (≈ -46 dBFS): frames 50-124 and 250-324
	if (i >= 50 && i < 125) || (i >= 250 && i < 325) {
		return Frame{PCM: quietBuzz(i, 0.05)}
	}
	return Frame{PCM: make([]byte, frameByte)}
}

// The floor changes between utterances: under a floor of -30 the quiet voice is no voice; the floor lowered in the
// quiet between, the second is one. CONTROL: no change, neither.
func TestLevelsTakenBetweenUtterances(t *testing.T) {
	for _, change := range []bool{true, false} {
		lv := NewLevels(-30, 0)
		ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, MinLevel: -30, Levels: lv}
		evs := runLevels(t, ep, 450, quietUtterances, func(i int) {
			if change && i == 200 {
				lv.Set(-60, 0)
			}
		})
		start, _, end, s, _ := kinds(evs)
		if change && (start != 1 || end != 1 || len(s.PCM) == 0) {
			t.Fatalf("the floor lowered between: %d starts, %d ends, want the second utterance alone", start, end)
		}
		if !change && start != 0 {
			t.Fatalf("CONTROL: the floor kept at -30, the quiet voice started %d utterances", start)
		}
	}
}

// An utterance that is open when the floor rises keeps the floor it opened with: it is not cut, it ends when the
// voice ends, as long as without the change.
func TestLevelsKeptInAnOpenUtterance(t *testing.T) {
	durs := map[bool]time.Duration{}
	for _, change := range []bool{false, true} {
		lv := NewLevels(-60, 0)
		ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, MinLevel: -60, Levels: lv}
		evs := runLevels(t, ep, 450, quietUtterances, func(i int) {
			if change && i == 280 { // in the middle of the second (the first: WebRTC's detector still settling)
				lv.Set(-30, 0)
			}
		})
		start, _, end, _, e := kinds(evs)
		if start < 1 || start != end {
			t.Fatalf("change %v: %d starts, %d ends", change, start, end)
		}
		durs[change] = e.Dur
	}
	if durs[true] != durs[false] {
		t.Fatalf("the floor raised in the middle cut the utterance: %v, %v without the change", durs[true], durs[false])
	}
}

// The margin too: a voice near the reference is a barge-in under a margin of 12 dB, none under 0 (no Barge events);
// set between two utterances, the second has none.
func TestLevelsMarginBetweenUtterances(t *testing.T) {
	lv := NewLevels(0, 12)
	ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, BargeMargin: 12, Levels: lv}
	loud := func(i int) Frame { // a voice at the reference's level, as a person over her
		f := Frame{PCM: make([]byte, frameByte), Ref: 3000}
		if (i >= 50 && i < 125) || (i >= 250 && i < 325) {
			f.PCM = buzz(i)
		}
		return f
	}
	evs := runLevels(t, ep, 450, loud, func(i int) {
		if i == 200 {
			lv.Set(0, 0)
		}
	})
	var barges []int
	utt := 0
	for _, e := range evs {
		switch e.Kind {
		case Start:
			utt++
		case Barge:
			barges = append(barges, utt)
		}
	}
	if !reflect.DeepEqual(barges, []int{1}) {
		t.Fatalf("barge-ins in utterances %v, want in the first alone", barges)
	}
}

// One pair: a reader never sees a floor of one Set with the margin of another (under -race, Set in a loop).
func TestLevelsOnePair(t *testing.T) {
	lv := NewLevels(-1, 1)
	stop := make(chan struct{})
	go func() {
		for k := 1.0; ; k++ {
			select {
			case <-stop:
				return
			default:
				lv.Set(-k, k)
			}
		}
	}()
	for i := 0; i < 200000; i++ {
		if f, m := lv.Get(); f != -m {
			close(stop)
			t.Fatalf("a mixed pair: floor %v, margin %v", f, m)
		}
	}
	close(stop)
}

// No reference: a margin set later is not taken, the floor is; barge-in stays by level (BargeLevel).
func TestLevelsNoReferenceKeepsBargeByLevel(t *testing.T) {
	lv := NewLevels(-60, 0)
	lv.NoMargin()
	lv.Set(-43, 0.5)
	if f, m := lv.Get(); f != -43 || m != 0 {
		t.Fatalf("no reference: floor %v, margin %v; want -43, 0", f, m)
	}
	ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, MinLevel: -60, BargeLevel: -30, Levels: lv}
	person := func(i int) Frame { // a loud voice and no reference at all
		if i >= 250 && i < 325 {
			return Frame{PCM: buzz(i)}
		}
		return Frame{PCM: make([]byte, frameByte)}
	}
	var barge int
	for _, e := range runLevels(t, ep, 450, person, nil) {
		if e.Kind == Barge {
			barge++
		}
	}
	if barge != 1 {
		t.Fatalf("no reference, margin 0.5 set: %d barge-ins by level, want 1", barge)
	}
}

// Nobody sets them: the same events as without Levels (Nina Live, every host that never calls SetLevels).
func TestLevelsUnsetChangeNothing(t *testing.T) {
	frame := func(i int) Frame { // voices, loud and quiet, some near the reference
		f := Frame{PCM: make([]byte, frameByte), Ref: 300 + 40*(i%50)}
		switch {
		case i >= 50 && i < 125:
			f.PCM = buzz(i)
		case i >= 250 && i < 325:
			f.PCM = quietBuzz(i, 0.05)
		case i >= 360 && i < 420:
			f.PCM = quietBuzz(i, 0.3)
		}
		return f
	}
	mk := func(lv *Levels) *Endpointer {
		return &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, MinLevel: -50, BargeMargin: 12, Levels: lv}
	}
	without := runLevels(t, mk(nil), 450, frame, nil)
	with := runLevels(t, mk(NewLevels(-50, 12)), 450, frame, nil)
	if len(without) == 0 || !reflect.DeepEqual(without, with) {
		t.Fatalf("Levels of the same values changed the events: %d events without, %d with", len(without), len(with))
	}
}
