package vad

import (
	"errors"
	"fmt"
	"math"

	"github.com/nina-ai-dev/fsttm-live/internal/oww"
	ort "github.com/yalue/onnxruntime_go"
)

// Silero is Silero VAD (v4, sherpa-onnx's silero_vad.onnx: x [1 512], the LSTM's h and c [2 1 64]) run directly in
// the ONNX runtime the wake word uses (onnxruntime_go): the Android build's detector, where sherpa-onnx is not
// linked (the user, 2026-11-30: "put extraneous noises filter on android"). Its decision as sherpa's: a voice once
// MinSpeech of windows reach the threshold, none after 0.1 s under the threshold less 0.15.
type Silero struct {
	s                *ort.AdvancedSession
	x, h, c          *ort.Tensor[float32]
	prob, nh, nc     *ort.Tensor[float32]
	buf              []float32
	th, neg          float32
	minRun, minQuiet int
	run, quiet       int
	speaking         bool
}

const sileroWin = 512 // 32 ms at 16 kHz

// NewSilero loads a Silero VAD v4 model into the process's ONNX runtime (oww.Available).
func NewSilero(c Config) (*Silero, error) {
	if !oww.Available() {
		return nil, errors.New("vad: no ONNX runtime in this process")
	}
	_, th, ms := c.defaults()
	n := &Silero{th: th, neg: max(th-0.15, 0.01), minRun: windows(ms), minQuiet: windows(0.1)}
	var err error
	mk := func(shape ...int64) *ort.Tensor[float32] {
		if err != nil {
			return nil
		}
		var t *ort.Tensor[float32]
		t, err = ort.NewEmptyTensor[float32](ort.NewShape(shape...))
		return t
	}
	n.x, n.h, n.c = mk(1, sileroWin), mk(2, 1, 64), mk(2, 1, 64)
	n.prob, n.nh, n.nc = mk(1, 1), mk(2, 1, 64), mk(2, 1, 64)
	if err != nil {
		n.Close()
		return nil, fmt.Errorf("vad: %w", err)
	}
	o, err := ort.NewSessionOptions()
	if err != nil {
		n.Close()
		return nil, err
	}
	defer o.Destroy()
	_ = o.SetIntraOpNumThreads(1)
	_ = o.SetInterOpNumThreads(1)
	n.s, err = ort.NewAdvancedSession(c.Model, []string{"x", "h", "c"}, []string{"prob", "new_h", "new_c"},
		[]ort.Value{n.x, n.h, n.c}, []ort.Value{n.prob, n.nh, n.nc}, o)
	if err != nil {
		n.Close()
		return nil, fmt.Errorf("vad: %s: %w", c.Model, err)
	}
	return n, nil
}

func windows(sec float32) int {
	return max(1, int(math.Ceil(float64(sec)*16000/sileroWin-1e-9)))
}

// Frame takes 20 ms of 16-bit PCM and says whether the detector hears a voice now.
func (n *Silero) Frame(pcm []byte) bool {
	for i := 0; i+1 < len(pcm); i += 2 {
		n.buf = append(n.buf, float32(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8))/32768)
	}
	for len(n.buf) >= sileroWin {
		p := n.window(n.buf[:sileroWin])
		n.buf = n.buf[sileroWin:]
		switch {
		case p >= n.th:
			n.run, n.quiet = n.run+1, 0
			if n.run >= n.minRun {
				n.speaking = true
			}
		case p < n.neg:
			n.quiet, n.run = n.quiet+1, 0
			if n.quiet >= n.minQuiet {
				n.speaking = false
			}
		}
	}
	return n.speaking
}

// window is one window's speech probability (512 samples), the state carried to the next.
func (n *Silero) window(w []float32) float32 {
	copy(n.x.GetData(), w)
	if err := n.s.Run(); err != nil {
		return 0
	}
	copy(n.h.GetData(), n.nh.GetData())
	copy(n.c.GetData(), n.nc.GetData())
	return n.prob.GetData()[0]
}

func (n *Silero) Close() {
	if n.s != nil {
		n.s.Destroy()
		n.s = nil
	}
	for _, t := range []*ort.Tensor[float32]{n.x, n.h, n.c, n.prob, n.nh, n.nc} {
		if t != nil {
			t.Destroy()
		}
	}
	n.x, n.h, n.c, n.prob, n.nh, n.nc = nil, nil, nil, nil, nil, nil
}
