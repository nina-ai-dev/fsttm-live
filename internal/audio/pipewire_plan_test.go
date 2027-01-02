//go:build pipewire

package audio

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// Her voice's cycles as PipeWire asks for them (1024 bytes each here, 2880 gathered first): she sounds only once
// 60 ms are there, every cycle while she sounds is whole, and a pipe that ran dry is gathered again in silence, as
// pacat's prebuf does; the reply's end plays at once.
func TestPipeWireHerVoiceGathersBeforeItSoundsAndAfterItRanDry(t *testing.T) {
	const want, prebuf = 1024, 2880
	buffering := true
	step := func(avail int, hup bool, read int, still bool) {
		t.Helper()
		got := pwPlan(&buffering, avail, hup, want, prebuf)
		if got != read || buffering != still {
			t.Fatalf("avail %d hup %v: read %d gathering %v, want %d %v", avail, hup, got, buffering, read, still)
		}
	}
	step(0, false, 0, true)        // her start: nothing yet
	step(2000, false, 0, true)     // less than 60 ms: still silence
	step(2880, false, want, false) // 60 ms: she sounds, a whole cycle
	step(1856, false, want, false)
	step(832, false, 832, true) // ran dry: what is there, padded, and she gathers again
	step(1500, false, 0, true)  // not yet 60 ms again
	step(4096, false, want, false)
	step(600, true, 600, false) // her writer is done: the rest at once, never gathered for
	buffering = true
	step(400, true, 400, false) // a reply shorter than 60 ms plays too
}

// Her microphone's pipe is read through Go's poller, and its writer never waits: a read end that blocks held a thread
// between two cycles, and the runtime's monitor woke 60 times in each. CONTROL: a pipe made as it was takes no deadline.
func TestHerMicrophonesPipeIsPolled(t *testing.T) {
	r, w, err := micPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatalf("her reader blocks a thread: %v", err)
	}
	if _, err := r.Read(make([]byte, 2)); !os.IsTimeout(err) {
		t.Fatalf("an empty pipe's read: %v, want the deadline", err)
	}
	r.SetReadDeadline(time.Time{})
	syscall.Write(w, []byte{1, 2})
	if n, err := r.Read(make([]byte, 8)); n != 2 || err != nil {
		t.Fatalf("read %d, %v", n, err)
	}
	syscall.Close(w)
	if n, err := r.Read(make([]byte, 8)); n != 0 || err == nil {
		t.Fatalf("the stream's end: read %d, %v", n, err)
	}
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	old := os.NewFile(uintptr(fds[0]), "blocking")
	defer old.Close()
	defer syscall.Close(fds[1])
	if old.SetReadDeadline(time.Now()) == nil {
		t.Fatal("CONTROL: a blocking pipe is polled too: the test sees nothing")
	}
}
