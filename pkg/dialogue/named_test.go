package dialogue

import "testing"

// A voice to the neural detector, or her name to the wake word; and the detector is fed every frame, named or not.
func TestHerNameIsAVoice(t *testing.T) {
	for _, c := range []struct{ voice, named, want bool }{{false, false, false}, {true, false, true}, {false, true, true}, {true, true, true}} {
		fed := 0
		f := orNamed(func([]byte) bool { fed++; return c.voice }, func() bool { return c.named })
		if got := f(nil); got != c.want || fed != 1 {
			t.Errorf("voice %v, named %v: %v, want %v; fed %d times", c.voice, c.named, got, c.want, fed)
		}
	}
}
