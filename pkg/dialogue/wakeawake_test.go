package dialogue

import (
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// HER WAKE WORD IS OFF WHILE SHE IS AWAKE (the owner, 2026-12-28: "wake word stays off while she's awake"; the user,
// 2026-12-27: "when she is awake, we don't need wake up word. And when she is asleep, we don't need stop word"). With
// the stop words riding on her wake word's detector, her microphone's frames (tapFrame):
//   - asleep and silent: reach it; her name is scored, the stop words are not;
//   - awake and silent: do not reach it at all: no mel spectrogram, no embedding, no classifier runs;
//   - awake, her voice playing: reach it for the stop words alone; her name is not scored;
//   - asleep again after that pause: reach it, and it starts anew (no window joins sound from before the pause).
//
// CONTROLS (planted by hand, not here): tapFrame feeding the stream whatever wakeWanted says fails "awake and silent";
// the stream without SetWord(n.asleep) fails "her voice playing" (her name scored); the stream without its reset after
// a gap fails "asleep again".
func TestHerWakeWordIsOffWhileSheIsAwake(t *testing.T) {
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
	var awake atomic.Bool
	n := &Dialogue{Cfg: c, Ev: evlog.New(io.Discard), prefs: c.Prefs, spk: spk, awakeNow: awake.Load}
	n.prefs.Mic = true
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
	if n.deaf() {
		t.Fatal("her microphone is off in the test's preferences")
	}
	s := n.stream()
	rng := rand.New(rand.NewSource(13))
	type took struct{ fed, words, heads, resets int }
	hear := func(frames, want int) took { // want: the frames it should take (it waits for them, or a moment for none)
		s.Begin()
		for i := 0; i < frames; i++ {
			b := make([]byte, audio.FrameLen*2)
			for j := 0; j+1 < len(b); j += 2 {
				v := int16(rng.NormFloat64() * 2000)
				b[j], b[j+1] = byte(v), byte(v>>8)
			}
			n.tapFrame(b)
			time.Sleep(2 * time.Millisecond)
		}
		var got took
		wait := 10 * time.Second
		if want == 0 {
			wait = 300 * time.Millisecond // none to come: a moment, then what was taken
		}
		for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			s.End()
			mu.Lock()
			got = took{peak["fed"].(int), peak["words"].(int), peak["heads"].(int), peak["resets"].(int)}
			mu.Unlock()
			if want > 0 && got.fed == want {
				break
			}
		}
		return got
	}
	if got := hear(100, 100); got.fed != 100 || got.words == 0 || got.heads != 0 {
		t.Fatalf("asleep and silent: %+v; want all 100 frames, her name scored, the stop words not", got)
	}
	awake.Store(true)
	if got := hear(100, 0); got.fed != 0 {
		t.Fatalf("awake and silent: %+v; want no frame taken: nothing of the detector runs", got)
	}
	spk.Write(make([]byte, 10*48000)) // ten seconds of her voice, under way
	if !n.stopsHear() {
		t.Fatal("her voice under way, and the stop set does not hear")
	}
	if got := hear(100, 100); got.fed != 100 || got.words != 0 || got.heads == 0 {
		t.Fatalf("awake, her voice playing: %+v; want all 100 frames, the stop words scored, her name not", got)
	}
	spk.Cut()
	awake.Store(false)
	hear(0, 0)                          // nothing heard: what was counted is let go
	time.Sleep(2100 * time.Millisecond) // longer than a gap (oww gapReset)
	if got := hear(100, 100); got.fed != 100 || got.words == 0 || got.resets != 1 {
		t.Fatalf("asleep again after the pause: %+v; want all 100 frames, her name scored, one fresh start", got)
	}
}
