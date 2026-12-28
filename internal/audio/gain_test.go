package audio

import (
	"encoding/binary"
	"math"
	"sync"
	"testing"
	"time"
)

// tone300: n samples of a 300 Hz tone at amplitude a (int16 units), 16-bit little-endian.
func tone300(n int, a float64) []byte {
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(a*math.Sin(2*math.Pi*300*float64(i)/24000))))
	}
	return b
}

func peakRMS(b []byte) (peak, rms float64) {
	n := len(b) / 2
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
		peak = math.Max(peak, math.Abs(v))
		rms += v * v
	}
	return peak, math.Sqrt(rms / float64(n))
}

// HER VOICE'S GAIN IS NEVER CLIPPED, AND MOVES WITHOUT A JUMP (2026-12-28: the sound bubble past where she is
// as recorded is a gain over 1, set by the application, SetGain): at 2, a quiet voice is twice as loud and a loud one
// only as loud as its peak allows; a change of gain glides across the next piece. At or under 1, steady, a piece is as
// it always was. CONTROL (planted by hand, not here): Write scaling by the gain alone (scale) clips the loud voice.
func TestHerVoicesGainIsNeverClippedAndGlides(t *testing.T) {
	var mu sync.Mutex
	var got []byte
	s := NewSpeaker("", 24000)
	s.SetRemote(func(p []byte) {
		if p != nil {
			mu.Lock()
			got = append(got, p...)
			mu.Unlock()
		}
	})
	// play: a reply of these pieces; what the listener heard of them, without the silence around them (the listener
	// gets her voice in pieces of its own size, and the reply's tail of silence after it)
	idle := func() { // the reply before has played out: a new one may begin
		for deadline := time.Now().Add(5 * time.Second); s.Playing() && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
	}
	play := func(pieces ...[]byte) []byte {
		idle()
		mu.Lock()
		got = nil
		mu.Unlock()
		want := Tail.Seconds() * 24000 * 2
		for _, p := range pieces {
			s.Write(p)
			want += float64(len(p))
		}
		s.Finish()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if float64(n) >= want {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		b := got
		for len(b) >= 2 && b[0] == 0 && b[1] == 0 {
			b = b[2:]
		}
		for len(b) >= 2 && b[len(b)-1] == 0 && b[len(b)-2] == 0 {
			b = b[:len(b)-2]
		}
		return append([]byte(nil), b...)
	}
	s.SetGain(2)
	if p, _ := peakRMS(play(tone300(4800, 4000))); math.Abs(p-8000) > 80 {
		t.Fatalf("a quiet voice at 2: peak %.0f, want 8000", p)
	}
	if p, _ := peakRMS(play(tone300(4800, 24000))); p > 32000 || p < 31000 {
		t.Fatalf("a loud voice at 2: peak %.0f, want as loud as it can be without a clip (32000)", p)
	}
	s.SetGain(0.5)
	if p, _ := peakRMS(play(tone300(4800, 20000), tone300(4800, 20000))); math.Abs(p-10000) > 50 {
		t.Fatalf("at 0.5, steady: peak %.0f, want 10000", p)
	}
	// a change within a reply glides: the piece after it starts at the old gain, ends at the new
	s.SetGain(1)
	idle()
	s.Write(tone300(4800, 10000))
	time.Sleep(300 * time.Millisecond) // heard
	s.SetGain(0.5)
	mu.Lock()
	got = nil // what follows is the piece after the change
	mu.Unlock()
	s.Write(tone300(4800, 10000))
	s.Finish()
	time.Sleep(900 * time.Millisecond)
	mu.Lock()
	b := append([]byte(nil), got...)
	mu.Unlock()
	for len(b) >= 2 && b[len(b)-1] == 0 && b[len(b)-2] == 0 {
		b = b[:len(b)-2]
	}
	if len(b) < 9600 {
		t.Fatalf("heard %d bytes of the piece after the change", len(b))
	}
	head, _ := peakRMS(b[:960])
	tail, _ := peakRMS(b[len(b)-960:])
	if head < 9000 || tail > 5600 {
		t.Fatalf("a change from 1 to 0.5: the piece begins at peak %.0f (want ~10000), ends at %.0f (want ~5000)", head, tail)
	}
}
