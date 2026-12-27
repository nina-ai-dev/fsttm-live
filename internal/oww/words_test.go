package oww

import (
	"math"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// Several words over one stream's features (NewWords): each word's score is its classifier's over the shared
// embeddings: the same word twice scores the same, the first word's is what Feed returns, and it is what a lone
// detector of that word gives (to the noise its buffers start with).
func TestSeveralWordsScoreAsTheirOwnDetectors(t *testing.T) {
	one := detector(t)
	dir := filepath.Join("..", "..", "models", "oww")
	words, _ := filepath.Glob(filepath.Join(dir, "*.onnx"))
	var w string
	for _, x := range words {
		if b := filepath.Base(x); b != "melspectrogram.onnx" && b != "embedding_model.onnx" {
			w = x
		}
	}
	both, err := NewWords(dir, []string{w, w})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(3))
	scored := 0
	for i := 0; i < 100; i++ {
		b := pcm(rng, 640, 300+float64(i%20)*100)
		a, err1 := one.Feed(b)
		c, err2 := both.Feed(b)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if c < 0 {
			continue
		}
		scored++
		if len(both.Best) != 2 || both.Best[0] != c || both.Best[1] != c {
			t.Fatalf("frame %d: Feed %v, words %v", i, c, both.Best)
		}
		if math.Abs(float64(a-c)) > 0.01 {
			t.Fatalf("frame %d: alone %v, together %v", i, a, c)
		}
	}
	if scored == 0 {
		t.Fatal("no chunk scored")
	}
}

// THE STOP WORDS RIDE HER WAKE WORD'S DETECTOR (the user, 2026-12-19: "Wake word is already detector classifier because
// we have Nina and Hey Nina"): a stream whose detector carries them gives each frame's scores to the stop set (Ride),
// and its peaks are what the stop set's own detector of the same words gives to the same sound: one spectrogram and
// one embedding where there were two. CONTROL: the scores given one word off (her name's in a stop word's place) are
// not.
func TestStopWordsRideTheWakeWordsDetector(t *testing.T) {
	detector(t) // skips without ORT_LIB
	dir := filepath.Join("..", "..", "models", "oww")
	words := []string{filepath.Join(dir, "nina.onnx"), filepath.Join(dir, "stop.onnx"), filepath.Join(dir, "wait.onnx")}
	run := func(shift int) (riding, own []float32) {
		wd, err := NewWords(dir, words)
		if err != nil {
			t.Fatal(err)
		}
		sd, err := NewWords(dir, words)
		if err != nil {
			t.Fatal(err)
		}
		var peaksR, peaksO []float32
		labels := []string{"nina", "stop", "wait"}
		rider := NewStops(nil, labels, 2, nil)
		rider.Peak = func(_ []string, p []float32, _, _ int) { peaksR = p }
		mine := NewStops(sd, labels, 2, nil)
		mine.Peak = func(_ []string, p []float32, _, _ int) { peaksO = p }
		s := NewStream(wd, "NINA", 2, nil)
		s.SetRide(func(sc []float32) {
			out := append([]float32(nil), sc...)
			if shift > 0 {
				out[1] = sc[0]
			}
			rider.Ride(out)
		}, nil)
		rng := rand.New(rand.NewSource(5))
		for i := 0; i < 150; i++ {
			b := pcm(rng, 640, 200+float64(i%30)*120)
			s.Hear(b)
			mine.Hear(b)
			time.Sleep(2 * time.Millisecond) // neither behind (a frame dropped would be a different sound)
		}
		time.Sleep(stopsGap + stopsGap/2 + 200*time.Millisecond)
		rider.tellAfterGap()
		mine.tellAfterGap()
		return peaksR, peaksO
	}
	r, o := run(0)
	if len(r) != 3 || len(o) != 3 {
		t.Fatalf("peaks not told: riding %v, own %v", r, o)
	}
	for i := range r {
		if math.Abs(float64(r[i]-o[i])) > 0.01 {
			t.Fatalf("word %d: riding %v, own %v", i, r, o)
		}
	}
	if r[1] == r[0] && o[1] == o[0] {
		t.Skip("the sound scores her name and stop alike: the CONTROL cannot tell them apart")
	}
	if r2, o2 := run(1); math.Abs(float64(r2[1]-o2[1])) < 1e-6 {
		t.Fatalf("CONTROL: her name's score in stop's place passed for stop's (%v, %v)", r2, o2)
	}
}
