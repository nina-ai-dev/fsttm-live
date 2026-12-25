package audio

import (
	"sync"
	"testing"
	"time"
)

// heard: a remote listener that keeps what came to it, in order: the bytes of her voice, each cut, each word that a
// reply is all out.
type heard struct {
	mu    sync.Mutex
	bytes int
	cuts  int
	overs []int // the bytes that had come when each word came
}

func (h *heard) to(s *Speaker) {
	s.SetRemote(func(p []byte) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if p == nil {
			h.cuts++
			return
		}
		h.bytes += len(p)
	})
	s.SetRemoteOver(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.overs = append(h.overs, h.bytes)
	})
}

func (h *heard) told() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int(nil), h.overs...)
}

func done(t *testing.T, s *Speaker, played bool) time.Time {
	t.Helper()
	select {
	case ok := <-s.Done:
		if ok != played {
			t.Fatalf("the reply ended played=%v, want %v", ok, played)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reply never ended")
	}
	return time.Now()
}

// A remote listener is told when the last piece of a reply has gone to it (SetRemoteOver): once, after every byte of
// the reply and of the silence that ends it, and before the reply is done here (it is done when it has been heard; the
// listener holds up to a quarter of a second of it then). So the listener knows the end without guessing it from a
// pause. CONTROLS: a reply that is cut is never told; a listener that asked for no word plays as before.
func TestTheListenerIsToldWhenAReplyIsAllOut(t *testing.T) {
	s := NewSpeaker("", 24000)
	var h heard
	h.to(s)
	const reply = 24000 // 0.5 s
	all := reply + int(Tail.Seconds()*float64(s.Rate))*2
	s.Write(make([]byte, reply))
	if len(h.told()) != 0 {
		t.Fatal("told before the reply was finished")
	}
	s.Finish()
	var at time.Time
	for wait := time.Now().Add(3 * time.Second); len(h.told()) == 0 && time.Now().Before(wait); {
		time.Sleep(5 * time.Millisecond)
	}
	at = time.Now()
	end := done(t, s, true)
	if o := h.told(); len(o) != 1 || o[0] != all {
		t.Fatalf("told %v (the bytes that had come at each word), want once at %d", o, all)
	}
	if early := end.Sub(at); early < 100*time.Millisecond {
		t.Fatalf("told %v before the reply was done here: the word is of the last piece gone out, not of the reply heard", early)
	}

	// CONTROL: a cut
	s.Write(make([]byte, 240000)) // 5 s
	time.Sleep(100 * time.Millisecond)
	s.Cut()
	done(t, s, false)
	time.Sleep(300 * time.Millisecond)
	if o := h.told(); len(o) != 1 {
		t.Fatalf("a cut reply was told as all out: %v", o)
	}
	h.mu.Lock()
	cuts := h.cuts
	h.mu.Unlock()
	if cuts != 1 {
		t.Fatalf("the listener was told %d cuts", cuts)
	}

	// CONTROL: nobody to tell
	s.SetRemoteOver(nil)
	s.Write(make([]byte, reply))
	s.Finish()
	done(t, s, true)
	if o := h.told(); len(o) != 1 {
		t.Fatalf("told after the word was taken back: %v", o)
	}
}

// Who is told is the one that was there when the reply began (as its sink is): a word asked for in the middle of a
// reply is for the next one.
func TestTheWordIsForTheReplyThatBeganWithIt(t *testing.T) {
	s := NewSpeaker("", 24000)
	var h heard
	s.SetRemote(func([]byte) {})
	s.Write(make([]byte, 24000))
	h.to(s) // in the middle
	s.Finish()
	done(t, s, true)
	if o := h.told(); len(o) != 0 {
		t.Fatalf("told for a reply that began without the word: %v", o)
	}
	s.Write(make([]byte, 4800))
	s.Finish()
	done(t, s, true)
	if o := h.told(); len(o) != 1 {
		t.Fatalf("the next reply: told %v, want once", o)
	}
}

// A pause after the last piece had gone out: the listener dropped what it held, so the rest goes to it again when
// the pause ends, and it is told once more, after that rest: a word is never the last thing before more of her voice.
func TestAReplyPausedAfterItsLastPieceIsToldAgainAfterItsRest(t *testing.T) {
	s := NewSpeaker("", 24000)
	var h heard
	h.to(s)
	s.Write(make([]byte, 14400)) // 0.3 s
	s.Finish()
	for wait := time.Now().Add(3 * time.Second); len(h.told()) == 0 && time.Now().Before(wait); {
		time.Sleep(2 * time.Millisecond)
	}
	if len(h.told()) != 1 {
		t.Fatal("never told")
	}
	s.Pause(true) // while what the listener holds is still to be heard
	time.Sleep(300 * time.Millisecond)
	if o := h.told(); len(o) != 1 {
		t.Fatalf("told while paused: %v", o)
	}
	s.Pause(false)
	done(t, s, true)
	o := h.told()
	if len(o) != 2 {
		t.Fatalf("told %v, want a second time after the rest", o)
	}
	if o[1] <= o[0] {
		t.Fatalf("the second word came with no more of her voice before it: %v", o)
	}
}
