//go:build pipewire

package audio

// Against a running PipeWire, on two nodes of the tester's (FSTTM_PW_SINK: an Audio/Sink, FSTTM_PW_SOURCE: an
// Audio/Source/Virtual; e.g. support.null-audio-sink made with pw-cli create-node): her voice plays and ends, a cut
// ends it now, her microphone gives frames at its rate through Capture, and a node that is not there is refused. Not
// given: skipped (no PipeWire where it is built).

import (
	"encoding/binary"
	"math"
	"os"
	"testing"
	"time"
)

func pwNodes(t *testing.T) (sink, source string) {
	sink, source = os.Getenv("FSTTM_PW_SINK"), os.Getenv("FSTTM_PW_SOURCE")
	if sink == "" || source == "" {
		t.Skip("no PipeWire nodes given (FSTTM_PW_SINK, FSTTM_PW_SOURCE)")
	}
	return sink, source
}

func tone24k(d time.Duration) []byte {
	n := int(d.Seconds() * 24000)
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(8000*math.Sin(2*math.Pi*440*float64(i)/24000))))
	}
	return b
}

// Her voice as a reply comes: 20 ms pieces, faster than they play (her voice is made faster than it is spoken), 2 s
// of it: once gathered the pipe never runs dry, not once, until her writer ends (the Pi, 27 December: her voice in
// underflow), and nothing is put between its pieces: 2 s play in about 2 s. CONTROLS: Underruns counts a pipe that
// ran dry (TestPipeWireHerVoiceRunsDryGathersAgainAndPlaysOut); cycles of the whole buffer, mostly silence, take 8 s.
func TestPipeWireHerVoiceAsAReplyComesNeverRunsDry(t *testing.T) {
	sink, _ := pwNodes(t)
	p, err := pwPlay(sink, 24000)
	if err != nil {
		t.Fatal(err)
	}
	all := tone24k(2 * time.Second)
	t0 := time.Now()
	for i := 0; i < len(all); i += 960 {
		if _, err := p.Write(all[i:min(i+960, len(all))]); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if n := p.Underruns(); n != 0 {
		t.Fatalf("2 s of her voice ran dry %d times", n)
	}
	if took := time.Since(t0); took < 1800*time.Millisecond || took > 2800*time.Millisecond { // no silence between
		t.Fatalf("2 s of her voice played in %v", took)
	}
}

// Her voice: what is written plays (Close waits for it, about as long as it is), then the stream ends. CONTROL: a cut
// (Kill) of a longer reply ends it at once, also while Close waits for it to play out.
func TestPipeWireHerVoicePlaysOutAndACutEndsIt(t *testing.T) {
	sink, _ := pwNodes(t)
	p, err := pwPlay(sink, 24000)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, err := p.Write(tone24k(600 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("0.6 s of her voice: %v", err)
	}
	if took := time.Since(t0); took < 400*time.Millisecond || took > 2500*time.Millisecond {
		t.Fatalf("0.6 s of her voice played out in %v", took)
	}
	p, err = pwPlay(sink, 24000)
	if err != nil {
		t.Fatal(err)
	}
	go p.Write(tone24k(3 * time.Second))
	time.Sleep(200 * time.Millisecond)
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }() // waits for 3 s to play
	time.Sleep(100 * time.Millisecond)
	t1 := time.Now()
	p.Kill()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("CONTROL: a cut reply said it had played out")
		}
	case <-time.After(time.Second):
		t.Fatal("a cut did not end her voice while it played out")
	}
	if took := time.Since(t1); took > 300*time.Millisecond {
		t.Fatalf("CONTROL: a cut took %v", took)
	}
}

// Her voice when what she says comes slower than she speaks (a network that stalls): the pipe runs dry, she gathers
// again in silence (counted), and all of it still plays out. A reply shorter than the 60 ms she gathers plays too:
// its end is never waited for.
func TestPipeWireHerVoiceRunsDryGathersAgainAndPlaysOut(t *testing.T) {
	sink, _ := pwNodes(t)
	p, err := pwPlay(sink, 24000)
	if err != nil {
		t.Fatal(err)
	}
	p.Write(tone24k(300 * time.Millisecond))
	time.Sleep(700 * time.Millisecond) // nothing comes: the 300 ms play and the pipe runs dry
	p.Write(tone24k(300 * time.Millisecond))
	under := p.Underruns()
	if err := p.Close(); err != nil {
		t.Fatalf("a reply that stalled once: %v", err)
	}
	if under < 1 {
		t.Errorf("a stall counted %d times", under)
	}
	p, err = pwPlay(sink, 24000)
	if err != nil {
		t.Fatal(err)
	}
	p.Write(tone24k(20 * time.Millisecond))
	t0 := time.Now()
	if err := p.Close(); err != nil {
		t.Fatalf("20 ms of her voice: %v", err)
	}
	if took := time.Since(t0); took > 1500*time.Millisecond {
		t.Errorf("20 ms of her voice took %v to play out", took)
	}
}

// Her microphone through Capture (Device pipewire:NODE): 20 ms frames at 16 kHz, paced by the graph (a second of them
// in about a second); Stop ends the capture.
func TestPipeWireHerMicrophoneGivesFramesAtItsRate(t *testing.T) {
	_, source := pwNodes(t)
	c := &Capture{Device: "pipewire:" + source, Channels: 1, Speech: 0, Ref: -1}
	out := make(chan Frame, 400)
	done := make(chan error, 1)
	go func() { done <- c.Run(out) }()
	var first time.Time
	n := 0
	for n < 51 {
		select {
		case f := <-out:
			if len(f.PCM) != frameByte {
				t.Fatalf("a frame of %d bytes", len(f.PCM))
			}
			if n == 0 {
				first = time.Now()
			}
			n++
		case err := <-done:
			t.Fatalf("the capture ended after %d frames: %v", n, err)
		case <-time.After(3 * time.Second):
			t.Fatalf("%d frames in 3 s", n)
		}
	}
	if took := time.Since(first); took < 700*time.Millisecond || took > 1600*time.Millisecond {
		t.Fatalf("50 frames (1 s) took %v: not paced by the graph", took)
	}
	c.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not end the capture")
	}
}

// A node that is not there: refused within the wait, never a stream on another microphone (node.dont-fallback). Only
// where the session manager honours it (WirePlumber, FSTTM_PW_NO_FALLBACK=1): PipeWire 0.3's media session links such a
// stream to its default.
func TestPipeWireANodeThatIsNotThereIsRefused(t *testing.T) {
	pwNodes(t)
	if os.Getenv("FSTTM_PW_NO_FALLBACK") != "1" {
		t.Skip("the session manager here falls back (FSTTM_PW_NO_FALLBACK not 1)")
	}
	t0 := time.Now()
	if r, err := pwRecord("fsttm-live-no-such-node", 16000, 1); err == nil {
		r.Close()
		t.Fatal("a node that is not there was taken")
	}
	if took := time.Since(t0); took > 5*time.Second {
		t.Fatalf("refused after %v", took)
	}
}
