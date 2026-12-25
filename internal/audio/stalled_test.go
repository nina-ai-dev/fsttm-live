package audio

import (
	"testing"
	"time"
)

// A REPLY THAT IS NEVER FINISHED IS HEARD TO ITS END ALL THE SAME: her mind sent some sound and then nothing, not
// even the end (no Finish). Once her speaker has played what it was given, Position says so: what is heard is what
// was written, to within a piece. The dialogue's bound on silence within a reply (internal/dialog stalled) counts
// from that moment: if this did not hold, a stalled reply would count as still playing for ever.
// (Pieces of a length that is no whole number of milliseconds: the count of what was played rounds each down.)
func TestAReplyNeverFinishedIsHeardToItsEnd(t *testing.T) {
	s := NewSpeaker("", 24000)
	s.SetRemote(func([]byte) {})
	for i := 0; i < 3; i++ {
		s.Write(make([]byte, 4802)) // 2401 samples: 100.04 ms
	}
	if heard, written := s.Position(); written < 300*time.Millisecond || heard >= written {
		t.Fatalf("CONTROL: just written: heard %v of %v", heard, written)
	}
	time.Sleep(700 * time.Millisecond)
	heard, written := s.Position()
	if written < 300*time.Millisecond || written-heard > 50*time.Millisecond {
		t.Errorf("0.3 s of a reply, never finished, 0.7 s later: heard %v of %v", heard, written)
	}
	t.Logf("heard %v of %v (%v short)", heard, written, written-heard)
	s.Cut()
}
