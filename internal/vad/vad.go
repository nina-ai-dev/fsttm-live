//go:build !android

// Package vad is a neural voice detector (sherpa-onnx's: Silero VAD or TEN VAD) that confirms an utterance the
// endpointer's WebRTC detector opened is a voice, not a click (the user, 2026-11-30: "Nina reacting strongly on
// keyboard typing"; WebRTC's GMM detector takes keystrokes for speech).
package vad

import (
	"fmt"
	"os"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

// Neural is one detector, fed every 20 ms frame of 16 kHz PCM (its state spans frames).
type Neural struct {
	d   *sherpa.VoiceActivityDetector
	buf []float32
	win int
}

// Config: Kind "silero" or "ten" (by default from the model's file name), Threshold its speech probability (0: 0.5),
// MinSpeech the speech it needs before it says so (seconds; 0: 0.1).
type Config struct {
	Kind      string
	Model     string
	Threshold float32
	MinSpeech float32
}

func New(c Config) (*Neural, error) {
	if _, err := os.Stat(c.Model); err != nil {
		return nil, fmt.Errorf("vad model: %w", err)
	}
	kind := c.Kind
	if kind == "" {
		kind = "silero"
		if strings.Contains(strings.ToLower(c.Model), "ten") {
			kind = "ten"
		}
	}
	th, ms := c.Threshold, c.MinSpeech
	if th == 0 {
		th = 0.5
	}
	if ms == 0 {
		ms = 0.1
	}
	cfg := sherpa.VadModelConfig{SampleRate: 16000, NumThreads: 1, Provider: "cpu"}
	win := 512
	switch kind {
	case "silero":
		cfg.SileroVad = sherpa.SileroVadModelConfig{Model: c.Model, Threshold: th, MinSilenceDuration: 0.1, MinSpeechDuration: ms,
			WindowSize: 512, MaxSpeechDuration: 30}
	case "ten":
		win = 256
		cfg.TenVad = sherpa.TenVadModelConfig{Model: c.Model, Threshold: th, MinSilenceDuration: 0.1, MinSpeechDuration: ms,
			WindowSize: 256, MaxSpeechDuration: 30}
	default:
		return nil, fmt.Errorf("vad kind %q: silero or ten", kind)
	}
	d := sherpa.NewVoiceActivityDetector(&cfg, 60)
	if d == nil {
		return nil, fmt.Errorf("vad: %s did not load", c.Model)
	}
	return &Neural{d: d, win: win}, nil
}

// Frame takes 20 ms of 16-bit PCM and says whether the detector hears a voice now.
func (n *Neural) Frame(pcm []byte) bool {
	for i := 0; i+1 < len(pcm); i += 2 {
		n.buf = append(n.buf, float32(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8))/32768)
	}
	for len(n.buf) >= n.win {
		n.d.AcceptWaveform(n.buf[:n.win])
		n.buf = n.buf[n.win:]
	}
	for !n.d.IsEmpty() { // its finished segments: not kept (only its state now matters)
		n.d.Pop()
	}
	return n.d.IsSpeech()
}

func (n *Neural) Close() {
	if n.d != nil {
		sherpa.DeleteVoiceActivityDetector(n.d)
		n.d = nil
	}
}
