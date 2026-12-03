package main

import "github.com/nina-ai-dev/fsttm-live/internal/ld2410"

// Clutter is what the radar sees of its own mount, to be told from a person (pero, 2026-12-03: the LD2410C half behind
// the screen, plastic in front, the cooling fan beside it): a steady "moving" target at its nearest gate whether or not
// anyone is there (30 cm, energy 51–65), and a fading "still" one after a person left (19–59). Its distances there are
// not a person's (a person at 1 m read as 30 cm); its still energy is (100, dips to 63, with someone; under 60 without).
type Clutter struct {
	StillMin  uint8  // a still target this strong is someone (0: any, as the radar says)
	NearCM    uint16 // a moving target this near is the mount's (0: none ignored)
	MovingMin uint8  // a moving target farther than NearCM, this strong, is someone
}

// Someone: the frame as a person's presence, the mount's clutter taken out: a frame with nobody in it says Target 0.
func (c Clutter) Someone(f ld2410.Frame) ld2410.Frame {
	if c.StillMin == 0 && c.NearCM == 0 {
		return f
	}
	still := f.Stationary() && f.StatEnergy >= c.StillMin
	moving := f.Moving() && f.MovingCM > c.NearCM && f.MovingEnergy >= c.MovingMin
	switch {
	case still && moving:
		f.Target = 3
	case still:
		f.Target = 2
	case moving:
		f.Target = 1
	default:
		f.Target = 0
	}
	return f
}
