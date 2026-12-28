// Package oww is openWakeWord's detector in Go (fsttm-live, 2026-11-26): its two shared models (a mel
// spectrogram and Google's speech embedding) and a wake word's classifier, run in the ONNX runtime
// that sherpa-onnx already loads into the process (onnxruntime_go over the same library).
//
// It listens continuously, not per utterance: the spotter it replaces (sherpa-onnx's keyword
// spotter, started when the endpointer opened an utterance) missed a bare "Nina" whose soft N came
// before the voice detector's start (2026-11-26, pero: 1 of 6). Streaming as openWakeWord's
// AudioFeatures does: 80 ms chunks; the mel spectrogram of each chunk and the 30 ms before it (/10 + 2);
// one embedding per chunk from the last 76 mel frames; the classifier over the last 16 embeddings
// (1.28 s). Feed takes 16 kHz 16-bit PCM in any sizes and returns the highest score of the chunks it
// completed.
package oww

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ort "github.com/yalue/onnxruntime_go"
)

const (
	chunk    = 1280 // 80 ms
	ctxPad   = 480  // 30 ms of the previous chunk under the mel spectrogram's window
	melBins  = 32
	melWin   = 76 // mel frames per embedding
	embDim   = 96
	nFeat    = 16 // embeddings per classification
	keepMel  = 970
	keepFeat = 120
)

var initOnce sync.Once
var initErr error

// runtime finds the ONNX runtime library already mapped into this process (sherpa-onnx links it),
// else ORT_LIB, and starts onnxruntime_go's environment over it.
func runtime() error {
	initOnce.Do(func() {
		lib := os.Getenv("ORT_LIB")
		if lib == "" {
			if b, err := os.ReadFile("/proc/self/maps"); err == nil {
				for _, l := range strings.Split(string(b), "\n") {
					if i := strings.Index(l, "/"); i >= 0 && strings.Contains(l, "libonnxruntime.so") {
						lib = l[i:]
						break
					}
				}
			}
		}
		if lib == "" {
			initErr = fmt.Errorf("oww: no ONNX runtime library in the process (set ORT_LIB)")
			return
		}
		ort.SetSharedLibraryPath(lib)
		initErr = ort.InitializeEnvironment()
	})
	return initErr
}

// Available: the ONNX runtime is in this process (or ORT_LIB names it) and starts.
func Available() bool { return runtime() == nil }

type model struct {
	s       *ort.DynamicAdvancedSession
	in, out string
}

func load(path string) (*model, error) {
	ins, outs, err := ort.GetInputOutputInfo(path)
	if err != nil {
		return nil, fmt.Errorf("oww: %s: %w", path, err)
	}
	o, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer o.Destroy()
	_ = o.SetIntraOpNumThreads(1)
	_ = o.SetInterOpNumThreads(1)
	s, err := ort.NewDynamicAdvancedSession(path, []string{ins[0].Name}, []string{outs[0].Name}, o)
	if err != nil {
		return nil, fmt.Errorf("oww: %s: %w", path, err)
	}
	return &model{s: s, in: ins[0].Name, out: outs[0].Name}, nil
}

// run: one input of shape, the output's data (a copy) and its shape.
func (m *model) run(shape []int64, data []float32) ([]float32, []int64, error) {
	t, err := ort.NewTensor(ort.NewShape(shape...), data)
	if err != nil {
		return nil, nil, err
	}
	defer t.Destroy()
	out := []ort.Value{nil}
	if err := m.s.Run([]ort.Value{t}, out); err != nil {
		return nil, nil, err
	}
	defer out[0].Destroy()
	r := out[0].(*ort.Tensor[float32])
	return append([]float32(nil), r.GetData()...), r.GetShape(), nil
}

// Detector is one wake word's detector over a stream (or several words', over the same features: NewWords).
type Detector struct {
	mel, emb, ww *model
	more         []*model    // the other words' classifiers (NewWords), over the same embeddings
	Best         []float32   // each word's highest score in the last Feed (the first word's is what Feed returns)
	raw          []int16     // the last chunk's last 30 ms (none before the first: as openWakeWord)
	pending      []int16     // samples not yet a whole chunk
	melBuf       [][]float32 // mel frames
	feat         [][]float32 // embeddings
	// Spent: the time each model took so far (mel, embedding, the word's), for measuring
	Spent [3]time.Duration
	// the quiet: the embedding is nine tenths of the cost (a Pi 4: 21 % of a core, continuously). While
	// the last 0.8 s (one embedding's window) stayed within gateDB of the room's floor, the embedding is
	// the silence's, cached; any sound computes it again
	floor  float64
	quiet  int       // chunks in a row near the floor
	silent []float32 // the silence's embedding
	Reused int       // embeddings taken from the cache (measuring)
	// rows: mel frames made so far; cachedAt: for the trailing embeddings that were the silence's, rows when each was
	// taken. A sound after them computes them again from the mel frames kept (Redone): a soft start under gateDB (a
	// name's first syllable, a phone's noise suppressor letting the voice in after quiet) is then the name's, not the
	// silence's (the controller, 2026-12-18: on the Pixel a bare name after quiet scored ~0.000)
	rows     int
	cachedAt []int
	Redone   int
	// moreOff: the other words' classifiers are not run (SetMore), their scores -1; Heads: the times they were run
	// (measuring)
	moreOff bool
	Heads   int
	// wordOff: her name's own classifier is not run (SetWord), its score -1; Words: the times it was run (measuring)
	wordOff bool
	Words   int
}

// SetMore: whether the other words' classifiers (NewWords) are run with her name's (on at the start). Off, their
// scores are -1 and they cost nothing; the mel spectrogram, the embedding and the first word's classifier go on, so
// the features span the frames and, on again, the next chunk is scored over the whole of its last 1.28 s (the
// classifiers keep no state of their own): nothing to warm. Call it from the goroutine that feeds.
func (d *Detector) SetMore(on bool) { d.moreOff = !on }

// SetWord: whether her name's own classifier is run (on at the start). Off (she is awake: the owner, 2026-12-28, "wake
// word stays off while she's awake"), its score is -1 and Feed returns -1; the features and the other words go on as
// SetMore says. Call it from the goroutine that feeds.
func (d *Detector) SetWord(on bool) { d.wordOff = !on }

const gateDB = 8

// level: a chunk's RMS in dBFS.
func level(c []int16) float64 {
	var s float64
	for _, v := range c {
		s += float64(v) * float64(v)
	}
	return 10*math.Log10(s/float64(len(c))+1) - 90.3
}

// redo: the trailing embeddings taken from the silence's cache, computed from their own mel frames (a sound has
// come after them).
func (d *Detector) redo() error {
	n := len(d.cachedAt)
	for i, at := range d.cachedAt {
		end := len(d.melBuf) - (d.rows - at)
		fi := len(d.feat) - (n - i)
		if end < melWin || fi < 0 {
			continue
		}
		e, err := d.embed(d.melBuf[end-melWin : end])
		if err != nil {
			return err
		}
		d.feat[fi] = e
		d.Redone++
	}
	return nil
}

// New loads the shared models from dir (melspectrogram.onnx, embedding_model.onnx) and the wake
// word's classifier (an openWakeWord .onnx).
func New(dir, word string) (*Detector, error) {
	if err := runtime(); err != nil {
		return nil, err
	}
	d := &Detector{}
	var err error
	if d.mel, err = load(filepath.Join(dir, "melspectrogram.onnx")); err != nil {
		return nil, err
	}
	if d.emb, err = load(filepath.Join(dir, "embedding_model.onnx")); err != nil {
		return nil, err
	}
	if d.ww, err = load(word); err != nil {
		return nil, err
	}
	return d, d.Reset()
}

// NewWords is one detector for several words (openWakeWord .onnx classifiers) over one stream's features: the mel
// spectrogram and the embedding computed once for all; Feed fills Best, one score for each word, in their order.
func NewWords(dir string, words []string) (*Detector, error) {
	if len(words) == 0 {
		return nil, fmt.Errorf("oww: no words")
	}
	d, err := New(dir, words[0])
	if err != nil {
		return nil, err
	}
	for _, w := range words[1:] {
		m, err := load(w)
		if err != nil {
			return nil, err
		}
		d.more = append(d.more, m)
	}
	return d, nil
}

// melspec: the mel frames of x (/10 + 2, as openWakeWord).
func (d *Detector) melspec(x []int16) ([][]float32, error) {
	f := make([]float32, len(x))
	for i, v := range x {
		f[i] = float32(v)
	}
	out, shape, err := d.mel.run([]int64{1, int64(len(x))}, f)
	if err != nil {
		return nil, err
	}
	n := int(shape[len(shape)-2])
	rows := make([][]float32, n)
	for i := range rows {
		r := out[i*melBins : (i+1)*melBins]
		for j := range r {
			r[j] = r[j]/10 + 2
		}
		rows[i] = r
	}
	return rows, nil
}

func (d *Detector) embed(win [][]float32) ([]float32, error) {
	x := make([]float32, 0, melWin*melBins)
	for _, r := range win {
		x = append(x, r...)
	}
	out, _, err := d.emb.run([]int64{1, melWin, melBins, 1}, x)
	return out, err
}

// Reset: the buffers as openWakeWord starts them (mel frames of ones; embeddings of 4 s of noise).
func (d *Detector) Reset() error {
	d.pending, d.raw = nil, nil
	d.floor, d.quiet, d.silent = 0, 0, nil
	d.rows, d.cachedAt = 0, nil
	d.melBuf = make([][]float32, melWin)
	for i := range d.melBuf {
		r := make([]float32, melBins)
		for j := range r {
			r[j] = 1
		}
		d.melBuf[i] = r
	}
	noise := make([]int16, 4*16000)
	for i := range noise {
		noise[i] = int16(rand.Intn(2000) - 1000)
	}
	m, err := d.melspec(noise)
	if err != nil {
		return err
	}
	d.feat = nil
	for i := 0; i+melWin <= len(m); i += 8 {
		e, err := d.embed(m[i : i+melWin])
		if err != nil {
			return err
		}
		d.feat = append(d.feat, e)
	}
	return nil
}

// Feed takes 16 kHz 16-bit little-endian PCM; returns the highest score among the 80 ms chunks it
// completed (-1: none completed).
func (d *Detector) Feed(pcm []byte) (float32, error) {
	for i := 0; i+1 < len(pcm); i += 2 {
		d.pending = append(d.pending, int16(uint16(pcm[i])|uint16(pcm[i+1])<<8))
	}
	best := float32(-1)
	d.Best = d.Best[:0]
	for range 1 + len(d.more) {
		d.Best = append(d.Best, -1)
	}
	for len(d.pending) >= chunk {
		c := d.pending[:chunk]
		x := append(append([]int16(nil), d.raw...), c...) // the previous chunk's last 30 ms, then this one
		d.raw = append(d.raw[:0], c[chunk-ctxPad:]...)
		d.pending = d.pending[chunk:]
		t0 := time.Now()
		rows, err := d.melspec(x)
		if err != nil {
			return best, err
		}
		d.Spent[0] += time.Since(t0)
		d.melBuf = append(d.melBuf, rows...)
		d.rows += len(rows)
		if len(d.melBuf) > keepMel {
			d.melBuf = d.melBuf[len(d.melBuf)-keepMel:]
		}
		// the room's floor: follows a fall at once, a rise at 0.5 dB a second
		lv := level(c)
		if d.floor == 0 || lv < d.floor {
			d.floor = lv
		} else {
			d.floor += 0.04
		}
		if lv < d.floor+gateDB {
			d.quiet++
		} else {
			d.quiet = 0
		}
		var e []float32
		if d.quiet > melWin/8 && d.silent != nil {
			e = d.silent
			d.Reused++
			d.cachedAt = append(d.cachedAt, d.rows)
			if len(d.cachedAt) > nFeat-1 {
				d.cachedAt = d.cachedAt[1:]
			}
		} else {
			t0 = time.Now()
			if e, err = d.embed(d.melBuf[len(d.melBuf)-melWin:]); err != nil {
				return best, err
			}
			if d.quiet <= melWin/8 && len(d.cachedAt) > 0 {
				if err = d.redo(); err != nil {
					return best, err
				}
			}
			d.cachedAt = d.cachedAt[:0]
			d.Spent[1] += time.Since(t0)
			if d.quiet > melWin/8 {
				d.silent = e
			}
		}
		d.feat = append(d.feat, e)
		if len(d.feat) > keepFeat {
			d.feat = d.feat[len(d.feat)-keepFeat:]
		}
		x2 := make([]float32, 0, nFeat*embDim)
		for _, f := range d.feat[len(d.feat)-nFeat:] {
			x2 = append(x2, f...)
		}
		t0 = time.Now()
		if !d.wordOff {
			d.Words++
			out, _, err := d.ww.run([]int64{1, nFeat, embDim}, x2)
			if err != nil {
				return best, err
			}
			if out[0] > best {
				best = out[0]
			}
			d.Best[0] = best
		}
		for i, m := range d.more {
			if d.moreOff {
				break
			}
			d.Heads++
			o, _, err := m.run([]int64{1, nFeat, embDim}, x2)
			if err != nil {
				return best, err
			}
			d.Best[i+1] = max(d.Best[i+1], o[0])
		}
		d.Spent[2] += time.Since(t0)
	}
	return best, nil
}
