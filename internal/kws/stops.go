//go:build !android && !nosherpa

package kws

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

// Stops hears a few words said over her voice ("stop", "wait", her name and "stop") with the spotter her name is heard
// with: a stream of its own on the same model (its own keywords; one model in memory), fed every frame it is given, not
// per utterance. Its host gives it frames while her voice plays or is paused, so a word too quiet for the level's
// barge-in still reaches her. Measured 2026-12-30, the car's ReSpeaker array:
//   - on the Pi, live: her voice's residue in the array's processed channel -46 dBFS; a "Stop." over her passed the
//     level's barge-in 2 times of 8; this spotter's decoder 17.7% of one core, continuous (her name's keywords; its
//     cost does not depend on them).
//   - from files (her replies and a person's word in four voices, mixed at that residue; TestTheSpotterHearsAStopWord
//     OverHerVoice): "stop", "wait", her name and "stop" heard 23 of 24 at a normal and a loud voice, 7 of 12 quiet, at
//     threshold 0.25 (0.15 the same; 0.35 3 quiet); none in her replies without the words. At a residue of -38, worse
//     (the array's canceller as it is, needed). The oww classifiers of the same words scored 0.07 and less there.
//
// Her own "stop" or "wait" in a reply is heard too (2 or 3 a reply, from files): StopWord's heardTail takes it as her
// echo (each of 20, placed by her text's timing; the engine's own case: TestAStopWordOnTheDeviceEndsHerVoice).
//
// The frames go to it through a bounded queue: Hear never waits, and a frame the spotter is behind for is dropped,
// counted (Peak). After a gap in what it was given (her voice ended) its stream starts anew.
type Stops struct {
	k      *Spotter
	words  string          // the keywords, in the inline form (lines joined by "/")
	labels map[string]bool // its own words' labels: a keyword heard that is not one of them is not its
	on     func(label string)
	in     chan []byte
	// Peak: told at the end of each stretch it was given (the gap after it): the frames it took, those it dropped
	// (behind) and the words it heard (nil: not told)
	Peak func(frames, dropped, heard int)

	mu      sync.Mutex
	s       *sherpa.OnlineStream // k.mu, not mu: the spotter's
	f       []float32
	at      time.Time // the last frame taken
	fed     int
	dropped int
	heard   int
}

// stopsGap: a pause in the frames given after which the stream starts again.
const stopsGap = 2 * time.Second

// stopsQueue: frames waiting for the spotter (5 s of 20 ms frames).
const stopsQueue = 256

// NewStops listens on k's model for the keywords in file (one per line, the model's tokens, @LABEL; #threshold of its
// own allowed): on is told each one heard, by its label.
func NewStops(k *Spotter, file string, on func(label string)) (*Stops, error) {
	if k == nil {
		return nil, fmt.Errorf("kws: no spotter for the stop words")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("kws: %w", err)
	}
	var lines []string
	labels := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		i := strings.LastIndex(l, "@")
		if i < 0 || strings.TrimSpace(l[i+1:]) == "" {
			return nil, fmt.Errorf("kws: %s: a keyword without its @LABEL: %q", file, l)
		}
		labels[strings.TrimSpace(l[i+1:])] = true
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("kws: %s: no keyword", file)
	}
	s := newStops(k, strings.Join(lines, "/"), labels, on)
	go s.run()
	return s, nil
}

// newStops: one that is not running yet (a test's, to see the queue).
func newStops(k *Spotter, words string, labels map[string]bool, on func(label string)) *Stops {
	return &Stops{k: k, words: words, labels: labels, on: on, in: make(chan []byte, stopsQueue)}
}

// Hear takes a frame of 16 kHz 16-bit PCM. It never blocks: a frame the spotter is behind for is dropped, counted.
// The slice is queued, not copied: each frame its host gives is its own and nothing writes it after (fsttm-live's
// sources: internal/audio/capture.go Capture.frames and its filler, pkg/dialogue hear and endRemote, each a new
// buffer a frame, written only as it is made). A host that reuses its buffer copies before Hear.
func (s *Stops) Hear(pcm []byte) {
	select {
	case s.in <- pcm:
	default:
		s.mu.Lock()
		s.dropped++
		s.mu.Unlock()
	}
}

func (s *Stops) run() {
	tick := time.NewTicker(stopsGap)
	defer tick.Stop()
	for {
		select {
		case p := <-s.in:
			s.feed(p)
		case <-tick.C:
			s.afterGap()
		}
	}
}

// feed: one frame to its stream (begun anew after a gap); a word of its own heard is told.
func (s *Stops) feed(pcm []byte) {
	s.mu.Lock()
	gap := !s.at.IsZero() && time.Since(s.at) > stopsGap
	s.mu.Unlock()
	if gap {
		s.afterGap()
	}
	k := s.k
	k.mu.Lock()
	if s.s == nil {
		s.s = sherpa.NewKeywordStreamWithKeywords(k.sp, s.words)
	}
	s.f = samples(s.f, pcm)
	s.s.AcceptWaveform(16000, s.f)
	hit := k.decode(s.s)
	k.mu.Unlock()
	s.mu.Lock()
	s.at = time.Now()
	s.fed++
	mine := hit != "" && s.labels[hit]
	if mine {
		s.heard++
	}
	s.mu.Unlock()
	if mine && s.on != nil {
		s.on(hit)
	}
}

// afterGap: a stretch ended (no frame for stopsGap): its counts to Peak, and its stream let go (the next frame begins
// a new one: her last words are not in the sound it judges).
func (s *Stops) afterGap() {
	s.mu.Lock()
	if s.fed == 0 && s.dropped == 0 || time.Since(s.at) <= stopsGap {
		s.mu.Unlock()
		return
	}
	fed, dropped, heard := s.fed, s.dropped, s.heard
	s.fed, s.dropped, s.heard = 0, 0, 0
	s.mu.Unlock()
	s.k.mu.Lock() // the stream is the spotter's
	if s.s != nil {
		sherpa.DeleteOnlineStream(s.s)
		s.s = nil
	}
	s.k.mu.Unlock()
	if s.Peak != nil {
		s.Peak(fed, dropped, heard)
	}
}
