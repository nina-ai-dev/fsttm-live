package oww

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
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
	// measured since Begin, for the wake word's health on a device (the controller, 2026-12-17: a Pixel's peaks all
	// ~0.001): frames dropped because the detector was behind, the frames it took, and the time it spent on them
	dropped, fed int
	spent        time.Duration
	// dump: a folder where each utterance's sound is kept (SetDump; "" none), and ring the last ringBytes heard
	dump string
	ring []byte
	// ride: given each frame's scores when its detector carries more words than her name (NewWords: the stop words,
	// SetRide), all of them, her name's first; nil none. rideWhen: whether ride reads them now (nil: always); while it
	// does not, the other words' classifiers are not run (their scores would be let go)
	ride     func(scores []float32)
	rideWhen func() bool
	// wordWhen: whether her name's own classifier runs now (nil: always; SetWord). at: when a frame was last fed: after
	// a gap (the stream is not fed while she is awake and silent) the detector starts anew (Reset), as Stops does, so no
	// window joins sound from before the gap to sound after it.
	wordWhen func() bool
	at       time.Time
	heads    int // the other words' classifier runs since Begin (Detector.Heads), for oww_peak's
	words    int // her name's own classifier runs since Begin (Detector.Words), for oww_peak's
	resets   int // the detector's fresh starts after a gap since Begin, for oww_peak's
}

// SetWord: her name's own classifier runs while when says so (nil: always); otherwise its score is -1 and nothing is
// detected (Detector.SetWord).
func (s *Stream) SetWord(when func() bool) {
	s.mu.Lock()
	s.wordWhen = when
	s.mu.Unlock()
}

// SetRide: f is given each frame's scores, all of the detector's words (her name's first), as they are made, while
// when says so (nil: always); otherwise the words beyond her name are not scored (SetMore), and f is not called.
func (s *Stream) SetRide(f func(scores []float32), when func() bool) {
	s.mu.Lock()
	s.ride, s.rideWhen = f, when
	s.mu.Unlock()
}

// gapReset: a pause in the frames longer than this starts the detector anew (Stops' stopsGap)
const gapReset = stopsGap

// what a dump keeps: the utterance and dumpBefore before it, at most ringBytes; the last dumpKeep files
const (
	ringBytes  = 8 * 32000
	dumpBefore = 3 * time.Second
	dumpKeep   = 20
)

// SetDump keeps what is heard around each utterance in dir, as WAV files (debug; "" stops it).
func (s *Stream) SetDump(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dir != s.dump {
		s.dump, s.ring = dir, nil
	}
}

// NewStream starts the detector's loop: a score at or over th is a detection, labelled label.
func NewStream(d *Detector, label string, th float32, ev func(string, map[string]any)) *Stream {
	s := &Stream{d: d, th: th, label: label, ev: ev, in: make(chan []byte, 256)}
	go s.run()
	return s
}

// Hear takes a frame of 16 kHz 16-bit PCM (never blocks).
func (s *Stream) Hear(pcm []byte) {
	s.mu.Lock()
	if s.dump != "" {
		s.ring = append(s.ring, pcm...)
		if len(s.ring) > ringBytes {
			s.ring = append(s.ring[:0:0], s.ring[len(s.ring)-ringBytes:]...)
		}
	}
	s.mu.Unlock()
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
		d, ride, when, word := s.d, s.ride, s.rideWhen, s.wordWhen
		gap := !s.at.IsZero() && time.Since(s.at) > gapReset
		s.at = time.Now()
		s.mu.Unlock()
		if gap {
			_ = d.Reset()
			s.mu.Lock()
			s.resets++
			s.mu.Unlock()
		}
		d.SetWord(word == nil || word())
		// the other words (the stop words) are scored only where their scores are read: ridden, and wanted now (the
		// car's Pi, 2026-12-27: every model ran all the time, beside the audio)
		riding := ride != nil && (when == nil || when())
		d.SetMore(riding)
		t0, h0, w0 := time.Now(), d.Heads, d.Words
		sc, err := d.Feed(p)
		took, heads, words := time.Since(t0), d.Heads-h0, d.Words-w0
		if riding && err == nil && len(d.Best) > 1 {
			ride(d.Best)
		}
		s.mu.Lock()
		s.fed++
		s.spent += took
		s.heads += heads
		s.words += words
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
	s.dropped, s.fed, s.spent, s.heads, s.words, s.resets = 0, 0, 0, 0, 0, 0
	s.mu.Unlock()
}

// Feed: the utterance's audio is the stream's already; tells a detection.
func (s *Stream) Feed([]byte) string { return s.take() }

// End: the utterance closed; tells a detection, and logs its highest score (the threshold's tuning).
func (s *Stream) End() string {
	h := s.take()
	s.mu.Lock()
	peak, dropped, fed, spent, behind, heads, words, resets := s.peak, s.dropped, s.fed, s.spent, len(s.in), s.heads, s.words, s.resets
	since := time.Since(s.begun)
	var keep []byte
	if s.dump != "" {
		n := min(len(s.ring), int((since+dumpBefore).Seconds()*32000)&^1)
		keep = append([]byte(nil), s.ring[len(s.ring)-n:]...)
	}
	dir := s.dump
	s.mu.Unlock()
	if keep != nil {
		go writeDump(dir, keep, peak, h != "")
	}
	if s.ev != nil {
		// real time: what the detector spent over the audio it took (each frame 20 ms); behind: frames still waiting;
		// heads: the other words' classifier runs (the stop words: while her voice plays); words: her name's (while she
		// is asleep); resets: fresh starts after a gap (she was awake and silent: nothing was fed)
		rt := 0.0
		if fed > 0 {
			rt = spent.Seconds() / (float64(fed) * 0.02)
		}
		s.ev("oww_peak", map[string]any{"peak": peak, "hit": h != "", "dropped": dropped, "fed": fed, "behind": behind,
			"rtf": math.Round(rt*1000) / 1000, "ms": since.Milliseconds(), "heads": heads,
			"words": words, "resets": resets})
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

// writeDump: one utterance's sound as dir/mic-<time>-<peak>[-hit].wav (16 kHz mono 16-bit), the oldest beyond dumpKeep
// removed.
func writeDump(dir string, pcm []byte, peak float32, hit bool) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	name := fmt.Sprintf("mic-%s-%03d", time.Now().Format("20060102-150405.000"), int(math.Round(float64(peak)*1000)))
	if hit {
		name += "-hit"
	}
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+len(pcm)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], 16000)
	binary.LittleEndian.PutUint32(h[28:], 32000)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(pcm)))
	if os.WriteFile(filepath.Join(dir, name+".wav"), append(h, pcm...), 0o600) != nil {
		return
	}
	fs, _ := filepath.Glob(filepath.Join(dir, "mic-*.wav"))
	sort.Strings(fs)
	for len(fs) > dumpKeep {
		os.Remove(fs[0])
		fs = fs[1:]
	}
}
