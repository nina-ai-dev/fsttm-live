package oww

import (
	"math"
	"math/rand"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// THE STOP WORDS ARE SCORED ONLY WHILE THEY ARE READ (the car's Pi, 2026-12-27: every model ran all the time, beside
// the audio): a stream whose detector carries them (NewWords) runs their classifiers only while its rider reads them
// (SetRide's when), and gives them nothing otherwise; her name's score goes on. On again, the next frames score as a
// detector that never stopped them: the features went on, the classifiers keep nothing, so a stop said as her voice
// begins is heard whole. CONTROL (planted by hand, not here): the classifiers run whatever the rider's when, and their
// runs while it is off fail this; a fresh start of the buffers when they come on fails the scores' check.
func TestTheStopWordsAreScoredOnlyWhileRead(t *testing.T) {
	detector(t) // skips without ORT_LIB
	dir := filepath.Join("..", "..", "models", "oww")
	words := []string{filepath.Join(dir, "nina.onnx"), filepath.Join(dir, "stop.onnx"), filepath.Join(dir, "wait.onnx")}
	wd, err := NewWords(dir, words)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NewWords(dir, words) // never off: what the stop words score
	if err != nil {
		t.Fatal(err)
	}
	var peaks []map[string]any
	s := NewStream(wd, "NINA", 2, func(k string, m map[string]any) {
		if k == "oww_peak" {
			peaks = append(peaks, m)
		}
	})
	var on atomic.Bool
	var mu sync.Mutex
	var rode [][]float32
	s.SetRide(func(sc []float32) {
		mu.Lock()
		rode = append(rode, append([]float32(nil), sc...))
		mu.Unlock()
	}, on.Load)
	rng := rand.New(rand.NewSource(7))
	var want [][]float32 // the reference's scores, a frame at a time
	fed := 0
	hear := func(n int) {
		for i := 0; i < n; i++ {
			b := pcm(rng, 640, 200+float64(i%30)*120)
			if _, err := ref.Feed(b); err != nil {
				t.Fatal(err)
			}
			want = append(want, append([]float32(nil), ref.Best...))
			s.Hear(b)
			fed++
			for deadline := time.Now().Add(5 * time.Second); ; { // one frame at a time: none dropped, each under its when
				s.mu.Lock()
				done := s.fed == fed
				s.mu.Unlock()
				if done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the stream did not take its frame")
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
	s.Begin()
	fed = 0 // the stream counts from Begin
	hear(120) // her voice silent: 30 chunks, past the buffers' first noise
	s.End()
	mu.Lock()
	n := len(rode)
	mu.Unlock()
	if wd.Heads != 0 || n != 0 || peaks[0]["heads"] != 0 {
		t.Fatalf("not read, the stop words were scored: %d runs, %d frames ridden, oww_peak %v", wd.Heads, n, peaks[0])
	}
	on.Store(true)
	s.Begin()
	fed = 0 // the stream counts from Begin
	hear(120) // her voice plays
	s.End()
	mu.Lock()
	defer mu.Unlock()
	if len(rode) != 120 || wd.Heads == 0 || peaks[1]["heads"] != wd.Heads {
		t.Fatalf("read: %d frames ridden of 120, %d runs, oww_peak %v", len(rode), wd.Heads, peaks[1])
	}
	scored := 0
	for i, got := range rode {
		w := want[120+i]
		if len(got) != 3 || len(w) != 3 {
			t.Fatalf("frame %d: %v, want %v", i, got, w)
		}
		for j := range got {
			if math.Abs(float64(got[j]-w[j])) > 1e-5 {
				t.Fatalf("frame %d after the stop words came on: %v, a detector that never stopped them %v", i, got, w)
			}
		}
		if got[1] >= 0 {
			scored++
		}
	}
	if scored == 0 {
		t.Fatal("no chunk scored")
	}
}
