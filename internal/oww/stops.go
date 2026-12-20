package oww

import (
	"sync"
	"time"
)

// Stops hears a few short words said over her voice (an interrupter set: "stop", "wait"…), one detector for them all
// (NewWords), and tells each detection at once (On). It hears only what it is given: its host feeds it while her
// voice plays or is paused. After a gap in what it was given, it starts again from its buffers' first state (the
// last words heard are no longer in the sound it judges). Where her wake word's detector carries its words too (the
// user, 2026-12-19: the wake word's detector is already a classifier, of her name and of "hey" with it), it is given that
// detector's scores instead (Ride) and judges no sound itself: one spectrogram and one embedding for all (a second
// detector beside the wake word's was more than a phone keeps up with, and a detector short of frames hears nothing).
type Stops struct {
	d      *Detector
	labels []string
	th     float32
	on     func(label string, score float32)
	in     chan []byte
	// Peak: told at the end of each stretch it was given (the gap after it), with each word's highest score, the
	// frames it took and those it dropped (behind): what a test on a device reads of the spotter's health (nil: not told)
	Peak func(labels []string, peaks []float32, frames, dropped int)

	mu      sync.Mutex
	last    []time.Time // each word's last detection (one per word in a 1.5 s)
	at      time.Time   // the last frame taken
	peaks   []float32   // this stretch's highest scores
	fed     int         // this stretch's frames
	dropped int         // this stretch's frames dropped (the detector behind)
}

// stopsGap: a pause in the frames given after which the detector starts again.
const stopsGap = 2 * time.Second

// NewStops listens with d (one word per label, in its order): a score at or over th is a detection of that word.
// d nil: it only rides another detector's scores (Ride).
func NewStops(d *Detector, labels []string, th float32, on func(label string, score float32)) *Stops {
	s := &Stops{d: d, labels: labels, th: th, on: on, in: make(chan []byte, 256), last: make([]time.Time, len(labels))}
	go s.run()
	return s
}

// Hear takes a frame of 16 kHz 16-bit PCM (never blocks: a slow machine drops frames, counted).
func (s *Stops) Hear(pcm []byte) {
	select {
	case s.in <- pcm:
	default:
		s.mu.Lock()
		s.dropped++
		s.mu.Unlock()
	}
}

// Ride takes one frame's scores from a detector that carries its words (in its labels' order): what Hear's own
// detector would have given. Nothing is reset after a gap: the riding detector hears without one.
func (s *Stops) Ride(scores []float32) { s.score(scores) }

func (s *Stops) run() {
	tick := time.NewTicker(stopsGap)
	defer tick.Stop()
	for {
		var p []byte
		select {
		case p = <-s.in:
		case <-tick.C:
			s.tellAfterGap()
			continue
		}
		if s.d == nil {
			continue
		}
		s.mu.Lock()
		gap := !s.at.IsZero() && time.Since(s.at) > stopsGap
		s.mu.Unlock()
		if gap {
			s.tellAfterGap()
			_ = s.d.Reset()
		}
		if _, err := s.d.Feed(p); err != nil {
			continue
		}
		s.score(s.d.Best)
	}
}

// score: one frame's scores, each word's peak kept and each detection told (one per word in 1.5 s).
func (s *Stops) score(best []float32) {
	var heard []int
	s.mu.Lock()
	s.at = time.Now()
	s.fed++
	for i, sc := range best {
		if i < len(s.peaks) {
			s.peaks[i] = max(s.peaks[i], sc)
		} else {
			s.peaks = append(s.peaks, sc)
		}
		if i < len(s.labels) && sc >= s.th && time.Since(s.last[i]) > 1500*time.Millisecond {
			s.last[i] = s.at
			heard = append(heard, i)
		}
	}
	s.mu.Unlock()
	for _, i := range heard {
		if s.on != nil {
			s.on(s.labels[i], best[i])
		}
	}
}

// tellAfterGap: a stretch ended (no frame for stopsGap): its peaks to Peak, and a new stretch.
func (s *Stops) tellAfterGap() {
	s.mu.Lock()
	if s.fed == 0 && s.dropped == 0 || time.Since(s.at) <= stopsGap {
		s.mu.Unlock()
		return
	}
	peaks, fed, dropped := append([]float32(nil), s.peaks...), s.fed, s.dropped
	s.peaks, s.fed, s.dropped = nil, 0, 0
	s.mu.Unlock()
	if s.Peak != nil {
		s.Peak(s.labels, peaks, fed, dropped)
	}
}
