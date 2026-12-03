package main

import (
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/ld2410"
)

// rows recorded on pero (2026-12-03, the radar half behind the screen, plastic in front): state, moving cm/energy,
// still cm/energy, and whether the person was there.
var pero = []struct {
	target   uint8
	mcm, scm uint16
	me, se   uint8
	there    bool
}{
	{3, 30, 30, 58, 100, true}, {2, 30, 30, 0, 100, true}, {3, 75, 30, 88, 100, true}, // in front, 30 cm
	{3, 30, 208, 59, 100, true}, {3, 30, 30, 54, 67, true}, {3, 30, 216, 62, 71, true}, // at 1 m, standing up and sitting down
	{3, 30, 30, 53, 63, true}, {3, 117, 75, 74, 85, true}, // a dip; coming back in
	{3, 30, 30, 54, 42, false}, {1, 30, 30, 59, 34, false}, {1, 30, 30, 60, 19, false}, {3, 30, 30, 59, 52, false}, // out
	{2, 30, 448, 55, 23, false}, {3, 30, 191, 51, 59, false}, {1, 30, 30, 56, 27, false},
}

// Pero's clutter taken out, every recorded row says what was there. CONTROL: the radar's own verdict (no clutter
// taken out) says someone is there in every row, the person gone or not.
func TestTheMountIsNotSomeone(t *testing.T) {
	c := Clutter{StillMin: 60, NearCM: 40, MovingMin: 40}
	raw := 0
	for i, r := range pero {
		f := ld2410.Frame{Target: r.target, MovingCM: r.mcm, StationaryCM: r.scm, MovingEnergy: r.me, StatEnergy: r.se}
		if f.Detected() {
			raw++
		}
		if got := c.Someone(f).Detected(); got != r.there {
			t.Errorf("row %d %+v: someone %v, want %v", i, r, got, r.there)
		}
	}
	if raw != len(pero) {
		t.Errorf("CONTROL: the radar alone said someone in %d of %d rows", raw, len(pero))
	}
}
