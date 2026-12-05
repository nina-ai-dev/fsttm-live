package mobile

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func tone(db float64, n int) []byte {
	a := math.Pow(10, db/20) * math.Sqrt2 * 32767
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(a*math.Sin(float64(i)/5))))
	}
	return b
}

// The mic's level is measured while nobody speaks and she is silent, the radio on or off (the radio's leak past the
// echo canceller). CONTROL: a window with speech in it gives no level.
func TestTheMicLevelWithAndWithoutTheRadio(t *testing.T) {
	var m meter
	t0 := time.Now()
	m.add(t0, tone(-30, 1600), true, true, "media")
	f, ok := m.add(t0.Add(levelWindow), tone(-30, 1600), true, true, "media")
	if !ok || math.Abs(f["rms_db"].(float64)+30) > 0.5 || f["radio"] != true || f["usage"] != "media" {
		t.Fatalf("radio on: %v %v", f, ok)
	}
	m.add(t0.Add(levelWindow+time.Millisecond), tone(-30, 1600), false, true, "media")
	if f, ok := m.add(t0.Add(2*levelWindow+time.Millisecond), tone(-30, 1600), true, true, "media"); ok {
		t.Fatalf("CONTROL: speech counted: %v", f)
	}
	m.add(t0.Add(3*levelWindow), tone(-60, 1600), true, false, "media") // the radio off: a new window
	f, ok = m.add(t0.Add(4*levelWindow), tone(-60, 1600), true, false, "media")
	if !ok || math.Abs(f["rms_db"].(float64)+60) > 0.5 || f["radio"] != false {
		t.Fatalf("radio off: %v %v", f, ok)
	}
}
