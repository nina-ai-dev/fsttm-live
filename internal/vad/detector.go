package vad

import "strings"

// Config: Kind "silero" or "ten" (by default from the model's file name), Threshold its speech probability (0: 0.5),
// MinSpeech the speech it needs before it says so (seconds; 0: 0.1).
type Config struct {
	Kind      string
	Model     string
	Threshold float32
	MinSpeech float32
}

// Detector hears 20 ms frames of 16 kHz 16-bit PCM in order (its state spans frames) and says whether a voice is
// heard now.
type Detector interface {
	Frame(pcm []byte) bool
	Close()
}

func (c Config) defaults() (kind string, th, minSpeech float32) {
	kind, th, minSpeech = c.Kind, c.Threshold, c.MinSpeech
	if kind == "" {
		kind = "silero"
		if strings.Contains(strings.ToLower(c.Model), "ten") {
			kind = "ten"
		}
	}
	if th == 0 {
		th = 0.5
	}
	if minSpeech == 0 {
		minSpeech = 0.1
	}
	return
}
