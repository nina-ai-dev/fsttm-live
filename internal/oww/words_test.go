package oww

import (
	"math"
	"math/rand"
	"path/filepath"
	"testing"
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
