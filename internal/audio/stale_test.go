package audio

import (
	"testing"
	"time"
)

// A stale frame is let go unseen: it starts nothing and is in no pre-roll. CONTROL: the same frames, not stale, do.
func TestTheEndpointerLetsAStaleFrameGo(t *testing.T) {
	run := func(stale func(Frame) bool) []Event {
		ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, Stale: stale}
		return runLevels(t, ep, 200, func(i int) Frame {
			f := Frame{PCM: make([]byte, frameByte)}
			if i < 100 {
				f.PCM, f.Room = buzz(i), 1
			}
			return f
		}, nil)
	}
	if got := run(nil); len(got) == 0 {
		t.Fatal("CONTROL: nothing heard")
	}
	if got := run(func(f Frame) bool { return f.Room == 1 }); len(got) != 0 {
		t.Fatalf("%d events from stale frames", len(got))
	}
}
