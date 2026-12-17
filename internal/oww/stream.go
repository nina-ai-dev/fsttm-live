package oww

import (
	"math"
	"sync"
	"time"
)

// Stream listens continuously and answers the dialog's spotter calls (internal/dialog.Spotter): an
// utterance's Begin, Feed and End tell a detection made since it began, or in the second before (the
// name before the voice detector opened). Hear takes every microphone frame, utterance or not, so
// the detector is warm; a slow machine drops frames rather than hold the capture.
type Stream struct {
	d     *Detector
	th    float32
	label string
	ev    func(string, map[string]any)
	in    chan []byte

	mu    sync.Mutex
	hits  []time.Time
	last  time.Time
	begun time.Time
	peak  float32
	err   bool
	// measured since Begin, for the wake word's health on a device (nina-controller, 2026-12-17: a Pixel's peaks all
	// ~0.001): frames dropped because the detector was behind, the frames it took, and the time it spent on them
	dropped, fed int
	spent        time.Duration
}

// NewStream starts the detector's loop: a score at or over th is a detection, labelled label.
func NewStream(d *Detector, label string, th float32, ev func(string, map[string]any)) *Stream {
	s := &Stream{d: d, th: th, label: label, ev: ev, in: make(chan []byte, 256)}
	go s.run()
	return s
}

// Hear takes a frame of 16 kHz 16-bit PCM (never blocks).
func (s *Stream) Hear(pcm []byte) {
	select {
	case s.in <- pcm:
	default:
		s.mu.Lock()
		s.dropped++
		s.mu.Unlock()
	}
}

// Swap listens for another word (another persona's, persona-plugin s-76e348cd): its detector, label and threshold, at
// once; what was heard for the word before is let go.
func (s *Stream) Swap(d *Detector, label string, th float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d, s.label, s.th, s.hits, s.err = d, label, th, nil, false
}

func (s *Stream) run() {
	for p := range s.in {
		s.mu.Lock()
		d := s.d
		s.mu.Unlock()
		t0 := time.Now()
		sc, err := d.Feed(p)
		took := time.Since(t0)
		s.mu.Lock()
		s.fed++
		s.spent += took
		if err != nil && !s.err {
			s.err = true
			if s.ev != nil {
				s.ev("oww_error", map[string]any{"err": err.Error()})
			}
		}
		if sc > s.peak {
			s.peak = sc
		}
		if sc >= s.th && time.Since(s.last) > 1500*time.Millisecond {
			s.last = time.Now()
			s.hits = append(s.hits, s.last)
		}
		s.mu.Unlock()
	}
}

// take: the label of a detection since the utterance began (or the second before), once.
func (s *Stream) take() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.begun.Add(-time.Second)
	keep := s.hits[:0]
	hit := ""
	for _, h := range s.hits {
		switch {
		case hit == "" && h.After(from):
			hit = s.label
		case time.Since(h) < 5*time.Second:
			keep = append(keep, h)
		}
	}
	s.hits = keep
	return hit
}

// Named: a detection of the last 1.5 s that no utterance has taken yet. It takes nothing.
func (s *Stream) Named() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.hits {
		if time.Since(h) < 1500*time.Millisecond {
			return true
		}
	}
	return false
}

// Begin: an utterance opened.
func (s *Stream) Begin() {
	s.mu.Lock()
	s.begun, s.peak = time.Now(), 0
	s.dropped, s.fed, s.spent = 0, 0, 0
	s.mu.Unlock()
}

// Feed: the utterance's audio is the stream's already; tells a detection.
func (s *Stream) Feed([]byte) string { return s.take() }

// End: the utterance closed; tells a detection, and logs its highest score (the threshold's tuning).
func (s *Stream) End() string {
	h := s.take()
	s.mu.Lock()
	peak, dropped, fed, spent, behind := s.peak, s.dropped, s.fed, s.spent, len(s.in)
	since := time.Since(s.begun)
	s.mu.Unlock()
	if s.ev != nil {
		// real time: what the detector spent over the audio it took (each frame 20 ms); behind: frames still waiting
		rt := 0.0
		if fed > 0 {
			rt = spent.Seconds() / (float64(fed) * 0.02)
		}
		s.ev("oww_peak", map[string]any{"peak": peak, "hit": h != "", "dropped": dropped, "fed": fed, "behind": behind,
			"rtf": math.Round(rt*1000) / 1000, "ms": since.Milliseconds()})
	}
	return h
}

// Late: a detection made after the last utterance ended ("" none), once, and the highest score since it began. The
// score can still be rising at the end: with the radio on, a phone's came 0.6-1.4 s after the voice (2026-12-01),
// where the utterance ends 0.7 s after it.
func (s *Stream) Late() (string, float32) {
	h := s.take()
	s.mu.Lock()
	defer s.mu.Unlock()
	return h, s.peak
}
