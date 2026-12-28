package oww

import (
	"math/rand"
	"path/filepath"
	"testing"
)

// HER NAME'S CLASSIFIER RUNS ONLY WHEN ASKED (the owner, 2026-12-28: "wake word stays off while she's awake"): off
// (SetWord(false)), it is not run, its score is -1 and Feed says -1, while the stop words beside it are still scored
// as SetMore says; on again, it runs. CONTROL (planted by hand, not here): Feed running her name's classifier whatever
// SetWord said fails the runs' count.
func TestHerNamesClassifierRunsOnlyWhenAsked(t *testing.T) {
	detector(t) // skips without ORT_LIB
	dir := filepath.Join("..", "..", "models", "oww")
	d, err := NewWords(dir, []string{filepath.Join(dir, "nina.onnx"), filepath.Join(dir, "stop.onnx")})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(5))
	feed := func(frames int) (best float32, scored bool) {
		best = -1
		for i := 0; i < frames; i++ {
			sc, err := d.Feed(pcm(rng, 640, 300+float64(i%20)*100))
			if err != nil {
				t.Fatal(err)
			}
			best = max(best, sc)
			if len(d.Best) > 1 && d.Best[1] >= 0 {
				scored = true
			}
		}
		return best, scored
	}
	d.SetWord(false)
	d.SetMore(true)
	if best, stops := feed(50); d.Words != 0 || best != -1 || !stops {
		t.Fatalf("her name off: run %d times, Feed said %v; the stop word scored: %v", d.Words, best, stops)
	}
	d.SetWord(true)
	if best, _ := feed(50); d.Words == 0 || best < 0 {
		t.Fatalf("her name on: run %d times, Feed said %v", d.Words, best)
	}
}
