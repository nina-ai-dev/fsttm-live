package audio

import (
	"bytes"
	"reflect"
	"testing"
	"time"
)

// deafRun: 40 s of a room with a talker and, for a while, something playing, its microphone switched off from frame 110
// (in the middle of an utterance) to frame 1500, through an endpointer, each frame let go where c says. It gives the
// events and the frames that were sent.
func deafRun(t *testing.T, c *Capture) ([]Event, []int) {
	t.Helper()
	const off, on = 110, 1500
	frame := func(i int) Frame {
		f := Frame{PCM: make([]byte, frameByte)}
		switch {
		case i >= 50 && i < 180, i >= 600 && i < 700, i >= 1495 && i < 1600, i >= 1800 && i < 1860:
			f.PCM = buzz(i) // a talker: across the switch off, behind it, across the switch on, and after
		}
		if i >= 400 && i < 450 || i >= 1850 && i < 1950 {
			f.Ref = 6000 // something plays, while she is deaf and after
		}
		return f
	}
	var sent []int
	for i := 0; i < 2000; i++ {
		c.Deaf = func() bool { return i >= off && i < on }
		if !c.unheard(frame(i).Ref) {
			sent = append(sent, i)
		}
	}
	k := 0 // Muted is asked once a frame, in order
	ep := &Endpointer{Mode: 0, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond, MaxUtt: 30 * time.Second, BargeMargin: 12,
		Muted: func() bool { i := sent[k]; k++; return i >= off && i < on }}
	return runLevels(t, ep, len(sent), func(n int) Frame { return frame(sent[n]) }, nil), sent
}

// A microphone that is off: what is heard, when it is on again too, is the same with its silence let go as with all of
// it sent, and while nothing plays nearly none of it is. CONTROL: let go at once, the utterance it was switched off in
// does not end as it did.
func TestTheSilenceOfAMicrophoneThatIsOffChangesNothing(t *testing.T) {
	all, every := deafRun(t, &Capture{DeafAfter: 1 << 30})
	if s, _, e, _, _ := kinds(all); len(every) != 2000 || s < 3 || s != e {
		t.Fatalf("all sent: %d frames, %d utterances, %d ends: the run itself is not what it should be", len(every), s, e)
	}
	n := DeafFrames(700*time.Millisecond, 500*time.Millisecond)
	some, sent := deafRun(t, &Capture{DeafAfter: n})
	if !reflect.DeepEqual(all, some) {
		t.Fatalf("with the silence let go she hears otherwise: %d events, were %d", len(some), len(all))
	}
	if want := 2000 - (1500 - 110) + 2*n + 50; len(sent) > want { // off, and again after what played
		t.Fatalf("%d frames sent, want at most %d", len(sent), want)
	}
	for i, x := range sent {
		if x == 1500 && sent[i-1] != 1499 {
			break
		}
		if x > 1500 {
			t.Fatal("the first frame after the switch was not sent, or none was let go before it")
		}
	}
	if early, _ := deafRun(t, &Capture{DeafAfter: 0}); reflect.DeepEqual(all, early) {
		t.Fatal("CONTROL: let go from the first frame on, nothing changed: the test sees nothing")
	}
}

// The recording itself: two channels read on, and no frame of them sent once she has been deaf for long enough; heard
// again at the frame after the switch.
func TestADeafCaptureReadsOn(t *testing.T) {
	deaf, asked := true, 0
	c := &Capture{Channels: 2, Ref: 1, DeafAfter: 10, Deaf: func() bool { asked++; return deaf && asked <= 90 }}
	out := make(chan Frame, 200)
	if err := c.frames(bytes.NewReader(make([]byte, 100*2*frameByte)), out); err == nil {
		t.Fatal("the recording's end was not said")
	}
	if len(out) != 10+10 || asked != 100 {
		t.Fatalf("%d frames sent of 100 (asked %d times), want the first 10 and the last 10", len(out), asked)
	}
}
