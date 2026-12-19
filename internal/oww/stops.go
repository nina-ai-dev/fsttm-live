package oww

import (
	"sync"
	"time"
)

// Stops hears a few short words said over her voice (an interrupter set: "stop", "wait"…), one detector for them all
// (NewWords), and tells each detection at once (On). It hears only what it is given: its host feeds it while her
// voice plays or is paused. After a gap in what it was given, it starts again from its buffers' first state (the
// last words heard are no longer in the sound it judges).
type Stops struct {
	d      *Detector
	labels []string
	th     float32
	on     func(label string, score float32)
	in     chan []byte
	// Peak: told at the end of each stretch it was given (the gap after it), with each word's highest score and the
	// frames it took: what a test on a device reads of the spotter's health (nil: not told)
	Peak func(labels []string, peaks []float32, frames int)

	mu    sync.Mutex
	last  []time.Time // each word's last detection (one per word in a 1.5 s)
	at    time.Time   // the last frame taken
	peaks []float32   // this stretch's highest scores
	fed   int         // this stretch's frames
}

// stopsGap: a pause in the frames given after which the detector starts again.
const stopsGap = 2 * time.Second

// NewStops listens with d (one word per label, in its order): a score at or over th is a detection of that word.
func NewStops(d *Detector, labels []string, th float32, on func(label string, score float32)) *Stops {
	s := &Stops{d: d, labels: labels, th: th, on: on, in: make(chan []byte, 256), last: make([]time.Time, len(labels))}
	go s.run()
	return s
}

// Hear takes a frame of 16 kHz 16-bit PCM (never blocks: a slow machine drops frames).
func (s *Stops) Hear(pcm []byte) {
	select {
	case s.in <- pcm:
	default:
	}
}

func (s *Stops) run() {
	tick := time.NewTicker(stopsGap)
	defer tick.Stop()
	for {
		var p []byte
		select {
		case p = <-s.in:
		case <-tick.C:
			if s.fed > 0 && time.Since(s.at) > stopsGap {
				s.tell()
			}
			continue
		}
		if !s.at.IsZero() && time.Since(s.at) > stopsGap {
			if s.fed > 0 {
				s.tell()
			}
			_ = s.d.Reset()
		}
		s.at = time.Now()
		if _, err := s.d.Feed(p); err != nil {
			continue
		}
		s.fed++
		for i, sc := range s.d.Best {
			if i < len(s.peaks) {
				s.peaks[i] = max(s.peaks[i], sc)
			} else {
				s.peaks = append(s.peaks, sc)
			}
			if i >= len(s.labels) || sc < s.th {
				continue
			}
			s.mu.Lock()
			fresh := time.Since(s.last[i]) > 1500*time.Millisecond
			if fresh {
				s.last[i] = time.Now()
			}
			s.mu.Unlock()
			if fresh && s.on != nil {
				s.on(s.labels[i], sc)
			}
		}
	}
}

// tell: the stretch's peaks to Peak, and a new stretch.
func (s *Stops) tell() {
	if s.Peak != nil {
		s.Peak(s.labels, append([]float32(nil), s.peaks...), s.fed)
	}
	s.peaks, s.fed = nil, 0
}
