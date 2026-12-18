package oww

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// models: the repository's openWakeWord models and an ONNX runtime (ORT_LIB); skipped where there is none (CI).
func detector(t *testing.T) *Detector {
	t.Helper()
	if os.Getenv("ORT_LIB") == "" {
		t.Skip("ORT_LIB: no ONNX runtime library named")
	}
	dir := filepath.Join("..", "..", "models", "oww")
	words, _ := filepath.Glob(filepath.Join(dir, "*.onnx")) // the word model kept there, whatever its name
	word := ""
	for _, w := range words {
		if b := filepath.Base(w); b != "melspectrogram.onnx" && b != "embedding_model.onnx" {
			word = w
		}
	}
	if word == "" {
		t.Skip("no word model in " + dir)
	}
	d, err := New(dir, word)
	if err != nil {
		t.Skip(err)
	}
	return d
}

// pcm: n samples of noise at rms (in int16 units), as 16-bit little-endian bytes.
func pcm(rng *rand.Rand, n int, rms float64) []byte {
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		v := rng.NormFloat64() * rms
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(math.Max(-32768, math.Min(32767, v)))))
	}
	return b
}

// A sound after quiet: the embeddings taken from the silence's cache just before it (a soft start, under the gate)
// are computed again from their own mel frames (the controller, 2026-12-18: a bare name after quiet scored ~0.000 on
// a phone). Before, they stayed the silence's.
func TestASoundAfterQuietRedoesTheCachedEmbeddingsBeforeIt(t *testing.T) {
	d := detector(t)
	rng := rand.New(rand.NewSource(1))
	floor := 30.0
	feed := func(b []byte) {
		for i := 0; i+640 <= len(b); i += 640 {
			if _, err := d.Feed(b[i : i+640]); err != nil {
				t.Fatal(err)
			}
		}
	}
	feed(pcm(rng, 3*16000, floor))        // the quiet: its embeddings the silence's
	feed(pcm(rng, 16000*4/10, floor*1.6)) // a soft start, +4 dB: still under the gate (8 dB), cached
	if d.Reused == 0 || len(d.cachedAt) == 0 || !slices.Equal(d.feat[len(d.feat)-1], d.silent) {
		t.Fatalf("the soft start should be taken from the cache (reused %d, trailing cached %d)", d.Reused, len(d.cachedAt))
	}
	n := len(d.cachedAt)
	feed(pcm(rng, 1280, floor*10)) // a sound, +20 dB
	if d.Redone == 0 {
		t.Fatal("a sound after quiet: no cached embedding computed again")
	}
	if d.Redone != n {
		t.Errorf("redone %d, want the %d trailing cached ones", d.Redone, n)
	}
	for i := len(d.feat) - 1 - n; i < len(d.feat)-1; i++ {
		if slices.Equal(d.feat[i], d.silent) {
			t.Errorf("embedding %d (before the sound) is still the silence's", i)
		}
	}
	if len(d.cachedAt) != 0 {
		t.Errorf("after the sound %d embeddings still marked cached", len(d.cachedAt))
	}
}
