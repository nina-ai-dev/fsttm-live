package dialogue

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// alive: the recorders started so far whose process is still there.
func (s *standIn) alive() []string {
	b, _ := os.ReadFile(filepath.Join(s.dir, "starts"))
	var out []string
	for _, p := range strings.Fields(string(b)) {
		if _, err := os.Stat("/proc/" + p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// claudia's unseen cases (micgate review, 2 Jan): the gate flapping fast, from any goroutine, leaves at most one
// recorder, and none once it ends shut; a shut-and-open in one breath ends the old recorder all the same.
func TestClaudiaTheGateFlappingLeavesOneRecorderAtMost(t *testing.T) {
	for _, endOpen := range []bool{true, false} {
		t.Run(map[bool]string{true: "ends open", false: "ends shut"}[endOpen], func(t *testing.T) {
			s := dialogueOnStandIn(t, false, func(n *Dialogue) { n.RoomGate(false) })
			r := rand.New(rand.NewSource(7))
			done := make(chan struct{})
			go func() { // a second host goroutine flapping too, with a random source of its own
				defer close(done)
				r := rand.New(rand.NewSource(11))
				for i := 0; i < 40; i++ {
					s.n.RoomGate(i%2 == 0)
					time.Sleep(time.Duration(r.Intn(15)) * time.Millisecond)
				}
			}()
			for i := 0; i < 60; i++ {
				s.n.RoomGate(i%2 == 0)
				time.Sleep(time.Duration(r.Intn(30)) * time.Millisecond)
			}
			<-done
			s.n.RoomGate(endOpen)
			time.Sleep(1500 * time.Millisecond)
			a := s.alive()
			switch {
			case endOpen && len(a) != 1:
				t.Fatalf("open at the end: %d recorders alive, want 1 (%d started)\n%s", len(a), s.starts(), s.lines.String())
			case !endOpen && len(a) != 0:
				t.Fatalf("shut at the end: %d recorders alive, want none (%d started)", len(a), s.starts())
			}
			heard := s.count("vad_start")
			time.Sleep(6 * time.Second) // more than one of the stand-in's cycles (its utterance and 1.5 s of pause)
			if endOpen && s.count("vad_start") == heard {
				t.Fatalf("open at the end, and nothing more heard in 6 s\n%s", s.lines.String())
			}
			if !endOpen && (s.count("vad_start") != heard || s.n.Status().Ears != "") {
				t.Fatalf("shut at the end: heard on (%d -> %d), ears %q", heard, s.count("vad_start"), s.n.Status().Ears)
			}
			if s.count("capture_error") != 0 {
				t.Fatalf("the gate told as an error\n%s", s.lines.String())
			}
		})
	}
}

func TestClaudiaAShutAndOpenInOneBreathEndsTheOldRecorder(t *testing.T) {
	s := dialogueOnStandIn(t, false, nil)
	s.until("started", 2*time.Second, func() bool { return s.starts() == 1 })
	old := s.alive()
	s.n.RoomGate(false)
	s.n.RoomGate(true) // before the shutting's StopShut has run
	s.until("a new recorder", 3*time.Second, func() bool { return s.starts() == 2 })
	time.Sleep(500 * time.Millisecond)
	a := s.alive()
	if len(old) != 1 || len(a) != 1 || a[0] == old[0] {
		t.Fatalf("old %v, alive now %v: the recorder of the old opening goes on, or two run", old, a)
	}
	heard := s.count("vad_start")
	s.until("heard after", 5*time.Second, func() bool { return s.count("vad_start") > heard })
}
