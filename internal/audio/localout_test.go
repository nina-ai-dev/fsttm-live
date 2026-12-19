package audio

import (
	"os/exec"
	"slices"
	"testing"
	"time"
)

// A local speaker's first chunk starts its player and Write returns: start reads the device the reply opened with,
// never the speaker's lock that Write holds (2026-12-19: start re-locked it, and her engine's loop hung for good at
// her narrator's first chunk; every later turn waited on it). Its player is pacat at a sink that does not exist, fed
// silence: nothing is heard. CONTROL: the player was started for the speaker's device (or, with no pacat on the
// machine, the reply failed at once: Done false).
func TestALocalSpeakersFirstChunkStartsItsPlayerAndReturns(t *testing.T) {
	const sink = "nina-test-no-such-sink"
	s := NewSpeaker("pulse:"+sink, 24000)
	done := make(chan struct{})
	go func() { s.Write(make([]byte, 4800)); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Write did not return: the player's start waits on the lock Write holds")
	}
	defer s.Cut()
	if _, err := exec.LookPath("pacat"); err != nil {
		select {
		case ok := <-s.Done:
			if ok {
				t.Fatal("no pacat, and the reply did not fail")
			}
		case <-time.After(time.Second):
			t.Fatal("no pacat, and no Done")
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		t.Fatal("no reply open after its first chunk")
	}
	o, ok := s.cur.out.(*localOut)
	if !ok {
		t.Fatalf("not a local player: %T", s.cur.out)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.cmd == nil || !slices.Contains(o.cmd.Args, sink) {
		t.Fatalf("the player not started for the speaker's device: %v", o.cmd)
	}
}
