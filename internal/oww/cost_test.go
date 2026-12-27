package oww

import (
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// The cost of one 80 ms chunk for each model: the mel spectrogram, the embedding, and the words' classifiers (her name's
// alone; with two stop words; with them carried but not run, SetMore), over a sound above the floor (no embedding
// taken from the silence's cache). ORT_LIB=… go test -run XXX -bench Chunk ./internal/oww/
func BenchmarkChunk(b *testing.B) {
	dir := filepath.Join("..", "..", "models", "oww")
	for _, c := range []struct {
		name  string
		words []string
		more  bool
	}{{"name", []string{"nina.onnx"}, true}, {"name+stops", []string{"nina.onnx", "stop.onnx", "wait.onnx"}, true},
		{"name+stops-off", []string{"nina.onnx", "stop.onnx", "wait.onnx"}, false}} {
		b.Run(c.name, func(b *testing.B) {
			if err := runtime(); err != nil {
				b.Skip(err)
			}
			var paths []string
			for _, w := range c.words {
				paths = append(paths, filepath.Join(dir, w))
			}
			d, err := NewWords(dir, paths)
			if err != nil {
				b.Fatal(err)
			}
			d.SetMore(c.more)
			rng := rand.New(rand.NewSource(1))
			frames := [][]byte{pcm(rng, chunk, 300), pcm(rng, chunk, 6000)} // a level over the floor's every other chunk
			d.Spent = [3]time.Duration{}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := d.Feed(frames[i%2]); err != nil {
					b.Fatal(err)
				}
			}
			n := float64(b.N)
			b.ReportMetric(float64(d.Spent[0].Microseconds())/n, "mel-us")
			b.ReportMetric(float64(d.Spent[1].Microseconds())/n, "emb-us")
			b.ReportMetric(float64(d.Spent[2].Microseconds())/n, "words-us")
		})
	}
}
