package dialogue

import (
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// HER WAKE WORD'S DETECTOR SCORES THE STOP WORDS ONLY WHILE HER VOICE PLAYS (the car's Pi, 2026-12-27: every model ran
// all the time, beside the audio): with the stop words on it (wakeDetector), the frames it hears while she is silent
// run no stop word's classifier (oww_peak's heads), her name's still scored; while her voice plays they do, and reach
// the stop set. CONTROL (planted by hand, not here): the stream given no when (SetRide(n.rideStops, nil)), the stop
// words run while she is silent and fail this.
func TestTheWakeWordScoresTheStopWordsOnlyWhileHerVoicePlays(t *testing.T) {
	models, _ := filepath.Abs("../../models/oww")
	for _, w := range []string{"nina.onnx", "stop.onnx", "wait.onnx"} {
		if _, err := os.Stat(filepath.Join(models, w)); err != nil {
			t.Skip("no wake word models")
		}
	}
	c := wakeConfig(t, true)
	w := &c.Dialog.Wake
	w.Model, w.Word = models, filepath.Join(models, "nina.onnx")
	w.Stops.Words = []struct {
		Model string `yaml:"model"`
		Say   string `yaml:"say"`
	}{{Model: filepath.Join(models, "stop.onnx"), Say: "Stop."}, {Model: filepath.Join(models, "wait.onnx"), Say: "Wait."}}
	w.Stops.Name, w.Stops.Threshold = true, 2 // never a detection: no engine here
	spk := audio.NewSpeaker("", 24000)
	spk.SetRemote(func([]byte) {}) // her voice to a sink of the test's: no sound
	n := &Dialogue{Cfg: c, Ev: evlog.New(io.Discard), prefs: c.Prefs, spk: spk}
	if !n.wakeAvailable() {
		t.Skip("no ONNX runtime in this process (ORT_LIB)")
	}
	var mu sync.Mutex
	var peak map[string]any
	ev := func(k string, m map[string]any) {
		if k == "oww_peak" {
			mu.Lock()
			peak = m
			mu.Unlock()
		}
	}
	if n.stops = n.loadStops(c, ev); n.stops == nil {
		t.Fatal("the stop words did not load")
	}
	if n.prefWake(c, ev) == nil || !n.stopsRide.Load() {
		t.Fatalf("her wake word does not carry the stop words (riding %v)", n.stopsRide.Load())
	}
	s := n.stream()
	rng := rand.New(rand.NewSource(11))
	heads := func(frames int) (fed, heads int) {
		s.Begin()
		for i := 0; i < frames; i++ {
			b := make([]byte, audio.FrameLen*2)
			for j := 0; j+1 < len(b); j += 2 {
				v := int16(rng.NormFloat64() * 2000)
				b[j], b[j+1] = byte(v), byte(v>>8)
			}
			s.Hear(b)
			time.Sleep(2 * time.Millisecond)
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			s.End()
			mu.Lock()
			fed, heads = peak["fed"].(int), peak["heads"].(int)
			mu.Unlock()
			if fed == frames {
				break
			}
		}
		return fed, heads
	}
	if fed, h := heads(100); fed != 100 || h != 0 {
		t.Fatalf("her voice silent: %d frames taken of 100, the stop words scored %d times", fed, h)
	}
	spk.Write(make([]byte, 10*48000)) // ten seconds of her voice, under way
	defer spk.Cut()
	if !n.stopsHear() {
		t.Fatal("her voice under way, and the stop set does not hear")
	}
	if fed, h := heads(100); fed != 100 || h == 0 {
		t.Fatalf("her voice playing: %d frames taken of 100, the stop words scored %d times", fed, h)
	}
}
