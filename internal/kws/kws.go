//go:build !android && !nosherpa

// Package kws is Nina's local wake word: sherpa-onnx's keyword spotter (a 3.3M-parameter
// zipformer, open vocabulary: the keywords are written as the model's BPE tokens) on the
// utterances the endpointer cuts. Asleep, an utterance goes to the cloud transcriber only when
// her name is heard in it here; what the room says otherwise stays on the machine.
package kws

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

type Spotter struct {
	// mu: every call into the spotter, from any of its streams (the utterances' here, a Stops' of its own). sherpa-onnx
	// 1.13.6 says nothing of two streams of one spotter decoded at once (c-api.h: SherpaOnnxDecodeKeywordStream, and
	// the batch decoders it has only for recognizers, SherpaOnnxDecodeMultipleOnlineStreams), so none is.
	mu sync.Mutex
	sp *sherpa.KeywordSpotter
	s  *sherpa.OnlineStream
	f  []float32
	// in, overlaps: decodes under way, and those begun while another was (none, under mu). Go's race detector does not
	// see this: under -race a cgo call is a synchronization point, so these count what it cannot.
	in, overlaps atomic.Int32
}

// New loads the model in dir (encoder/decoder/joiner *.int8.onnx, tokens.txt) with the
// keywords file (one per line: tokens @LABEL); threshold: lower hears more (0.25).
func New(dir, keywords string, threshold float32) (*Spotter, error) {
	find := func(part string) (string, error) {
		m, _ := filepath.Glob(filepath.Join(dir, part+"-*.int8.onnx"))
		if len(m) == 0 {
			return "", fmt.Errorf("kws: no %s model in %s", part, dir)
		}
		return m[0], nil
	}
	cfg := sherpa.KeywordSpotterConfig{MaxActivePaths: 4, KeywordsFile: keywords, KeywordsScore: 1, KeywordsThreshold: threshold}
	cfg.FeatConfig.SampleRate, cfg.FeatConfig.FeatureDim = 16000, 80
	var err error
	t := &cfg.ModelConfig.Transducer
	if t.Encoder, err = find("encoder"); err != nil {
		return nil, err
	}
	if t.Decoder, err = find("decoder"); err != nil {
		return nil, err
	}
	if t.Joiner, err = find("joiner"); err != nil {
		return nil, err
	}
	if _, err := os.Stat(keywords); err != nil {
		return nil, fmt.Errorf("kws: %w", err)
	}
	cfg.ModelConfig.Tokens, cfg.ModelConfig.NumThreads, cfg.ModelConfig.Provider = filepath.Join(dir, "tokens.txt"), 1, "cpu"
	sp := sherpa.NewKeywordSpotter(&cfg)
	if sp == nil {
		return nil, fmt.Errorf("kws: the spotter did not load (%s)", dir)
	}
	return &Spotter{sp: sp}, nil
}

// Begin starts an utterance.
func (k *Spotter) Begin() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.begin()
}

func (k *Spotter) begin() {
	if k.s != nil {
		sherpa.DeleteOnlineStream(k.s)
	}
	k.s = sherpa.NewKeywordStream(k.sp)
}

// Feed takes 16 kHz 16-bit PCM and returns a keyword's label heard in it ("" for none).
func (k *Spotter) Feed(pcm []byte) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.s == nil {
		k.begin()
	}
	k.f = samples(k.f, pcm)
	k.s.AcceptWaveform(16000, k.f)
	return k.decode(k.s)
}

// samples: 16-bit PCM as the spotter takes it, in f's room.
func samples(f []float32, pcm []byte) []float32 {
	f = f[:0]
	for i := 0; i+1 < len(pcm); i += 2 {
		f = append(f, float32(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8))/32768)
	}
	return f
}

// End flushes the utterance's last frames (the model looks a little ahead) and tells a keyword
// heard there.
func (k *Spotter) End() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.s == nil {
		return ""
	}
	k.s.AcceptWaveform(16000, make([]float32, 8000)) // 0.5 s of silence
	hit := k.decode(k.s)
	sherpa.DeleteOnlineStream(k.s)
	k.s = nil
	return hit
}

// decode: what s holds, decoded; the first keyword heard (and s Reset after it, as sherpa wants). k.mu held.
func (k *Spotter) decode(s *sherpa.OnlineStream) string {
	hit := ""
	if k.in.Add(1) > 1 {
		k.overlaps.Add(1)
	}
	defer k.in.Add(-1)
	for k.sp.IsReady(s) {
		k.sp.Decode(s)
		if r := k.sp.GetResult(s); r.Keyword != "" && hit == "" {
			hit = r.Keyword
			k.sp.Reset(s)
		}
	}
	return hit
}
