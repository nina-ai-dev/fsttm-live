package vad

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// The Android build's Silero (the ONNX runtime directly): a recorded request is a voice, silence is not (typing:
// cmd/vad-bench's silero-ort, on recordings: as sherpa's Silero, 2 starts in 5 typing clips). The model is not in the repository (models/vad/README.md): without it, skipped.
func TestSileroHearsAVoiceNotClicks(t *testing.T) {
	model := filepath.Join(os.Getenv("HOME"), ".local/share/nina/models/vad/silero_vad.onnx")
	if _, err := os.Stat(model); err != nil {
		t.Skip("no silero_vad.onnx (scripts/vad-models.sh)")
	}
	_ = New // sherpa's (here) links the ONNX runtime into the process, as the Android app loads it
	heard := func(pcm []byte) bool {
		n, err := NewSilero(Config{Model: model})
		if err != nil {
			t.Fatal(err)
		}
		defer n.Close()
		any := false
		for i := 0; i+640 <= len(pcm); i += 640 {
			any = n.Frame(pcm[i:i+640]) || any
		}
		return any
	}
	for _, f := range []string{"wake.wav", "stop.wav", "vent_on.wav"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "utt", f))
		if err != nil {
			t.Fatal(err)
		}
		if !heard(to16k(b[44:])) {
			t.Errorf("%s: no voice heard", f)
		}
	}
	silence := make([]byte, 32000*2)
	if heard(silence) {
		t.Error("silence heard as a voice")
	}
}

// to16k: 24 kHz 16-bit PCM (testdata/utt) at 16 kHz, linearly.
func to16k(b []byte) []byte {
	n := len(b) / 2
	out := make([]byte, 0, n*4/3)
	for j := 0; ; j++ {
		x := float64(j) * 1.5
		i := int(x)
		if i+1 >= n {
			return out
		}
		a, c := float64(int16(binary.LittleEndian.Uint16(b[2*i:]))), float64(int16(binary.LittleEndian.Uint16(b[2*i+2:])))
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(a+(c-a)*(x-float64(i)))))
	}
}
