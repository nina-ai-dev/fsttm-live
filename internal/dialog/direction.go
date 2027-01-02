package dialog

import (
	"context"
	"math"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// Where the words of a turn came from, where the host has a microphone array that knows it (SetDirection). One number
// for the whole turn or none: which place an angle is, is the host's matter, and nothing here says who anybody is.
//
// NONE for a typed line, a note, a turn of her own, a voice that came while hers was in the room (her loudspeaker has a
// direction too), an utterance whose answer is not there when its turn is sent (nobody waits for it), and words joined
// from utterances that came from different directions, or of which one has none.

// FromField: the turn's event has it. It is private (evlog.Log.Private): in no line, and for no ordinary subscriber.
const FromField = "from_deg"

// sameDirection: utterances joined in one turn came from one direction when no two are further apart than this, in
// degrees. Two seats of a car are further apart as its array sees them (to be measured in each: the host's table).
const sameDirection = 20.0

// DirectionFunc: where the voice between two moments came from, in degrees; false: not known. Called on a goroutine of
// its own.
type DirectionFunc func(ctx context.Context, begins, ends time.Time) (deg float64, ok bool)

type heading struct {
	deg float64
	ok  bool
}

type asked struct {
	answer chan heading
	is     heading // once it came
}

// SetDirection gives the engine the host's answer (nil: none). Before it runs.
func (e *Engine) SetDirection(f DirectionFunc) { e.direction = f }

// askDirection: the utterance seq has ended; begins is when its voice did.
func (e *Engine) askDirection(seq int, begins time.Time) {
	if e.direction == nil {
		return
	}
	if e.dirs == nil {
		e.dirs = map[int]*asked{}
	}
	delete(e.dirs, seq-20)
	hers := e.speaking.Load() != 0 || e.narrStop != nil || e.lastSpoke.After(begins) || e.echoOf[seq] != ""
	if hers || e.dict[seq] != 0 { // her own voice in it; or a field's words, or nobody's: no turn
		return
	}
	a := &asked{answer: make(chan heading, 1)}
	e.dirs[seq] = a
	ask, ctx, ends := e.direction, e.ctx, e.uttEnd
	go func() {
		deg, ok := ask(ctx, begins, ends)
		a.answer <- heading{deg, ok && !math.IsNaN(deg) && !math.IsInf(deg, 0)}
	}()
}

// cameFrom: where a final's words came from: its utterance, and the earlier ones whose words it carries.
func (e *Engine) cameFrom(h live.Heard) heading {
	first := h.Seq
	if h.First > 0 && h.First < h.Seq {
		first = h.First
	}
	var all []heading
	for seq := first; seq <= h.Seq; seq++ {
		a := e.dirs[seq]
		if a == nil {
			return heading{}
		}
		select {
		case a.is = <-a.answer:
		default:
		}
		all = append(all, a.is)
	}
	return together(all...)
}

// together: one direction for words from all of these: their mean, when every one is known and no two are further apart
// than sameDirection.
func together(all ...heading) heading {
	switch len(all) {
	case 0:
		return heading{}
	case 1:
		return all[0]
	}
	var x, y float64
	for i, a := range all {
		if !a.ok {
			return heading{}
		}
		for _, b := range all[:i] {
			if math.Abs(math.Remainder(a.deg-b.deg, 360)) > sameDirection {
				return heading{}
			}
		}
		sin, cos := math.Sincos(a.deg * math.Pi / 180)
		x, y = x+cos, y+sin
	}
	deg := math.Atan2(y, x) * 180 / math.Pi
	if deg < 0 {
		deg += 360
	}
	return heading{deg, true}
}
