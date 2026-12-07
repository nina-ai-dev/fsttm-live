package mobile

import (
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nina-ai-dev/fsttm-live/pkg/dialogue"
)

// The app's radio and the person's voice (the maintainer, 2026-12-05, Pixel builds 60 and 61): the radio stops while
// the person and she talk (Hush, Continue), and its sound reaching her microphone past the echo canceller is measured.

var (
	radioOn    atomic.Bool  // the app's radio plays (or loads): radio.play, until radio.stop or Stopped
	radioUsage atomic.Value // the radio's audio usage the app reports (media, voice_communication, assistant)
)

// appHusher: the dialogue's hush and continue, to the app's current speaker (the Activity may be made again).
type appHusher struct{}

func (appHusher) Hush() {
	if sp := current(); sp != nil {
		sp.Hush()
	}
}

func (appHusher) Continue() {
	if sp := current(); sp != nil {
		sp.Continue()
	}
}

func current() Speaker {
	mu.Lock()
	defer mu.Unlock()
	return speaker
}

// micLevel: the mic's loudness, a window's RMS in dBFS every levelWindow, while nobody speaks and she is silent: what of the radio reaches her past the echo canceller, the radio on or off
// (mic_level: rms_db, radio, usage). With the radio off it is the room's floor.
type meter struct {
	mu sync.Mutex
	w  window
}

type window struct {
	sum    float64
	n      int
	start  time.Time
	radio  bool
	usage  string
	broken bool // the window saw speech or her voice: not counted
}

const levelWindow = 5 * time.Second

var lvl meter

func micLevel(d *dialogue.Dialogue, pcm []byte) {
	st := d.Status()
	speakLevel(d, pcm, st.Speaking)
	// asleep, an utterance open is the radio's own sound (VAD on its words), not a person: still quiet; her name heard,
	// awake and hearing, her reply or her voice: not
	quiet := !st.Heeding && !(st.Awake && st.Hearing) && !st.Replying && !st.Speaking
	r := radioOn.Load()
	u, _ := radioUsage.Load().(string)
	if u == "" {
		u = "media"
	}
	if f, ok := lvl.add(time.Now(), pcm, quiet, r, u); ok {
		d.Log("mic_level", f)
	}
}

var wk struct {
	mu       sync.Mutex
	sum, max float64
	n        int
	start    time.Time
}

func wakeLevel(d *dialogue.Dialogue, pcm []byte) {
	wk.mu.Lock()
	defer wk.mu.Unlock()
	if wk.n == 0 {
		wk.sum, wk.max, wk.start = 0, 0, time.Now()
	}
	var fs float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) / 32768
		fs += v * v
	}
	if n := len(pcm) / 2; n > 0 {
		if m := fs / float64(n); m > wk.max {
			wk.max = m
		}
		wk.sum += fs
		wk.n += n
	}
	if time.Since(wk.start) < 2*time.Second {
		return
	}
	db := func(x float64) float64 { return math.Round(100*math.Log10(x+1e-12)) / 10 }
	st := d.Status()
	d.Log("wake_mic", map[string]any{"rms_db": db(wk.sum / float64(wk.n)), "max_db": db(wk.max), "speaking": st.Speaking, "awake": st.Awake})
	wk.n = 0
}

// speakLevel: the mic while her voice plays, a second at a time (speak_level: rms_db, and max_db its loudest 20 ms):
// what of her voice is left past the echo canceller, and how far a person's voice over hers stands above it (the
// level audio.barge_level is set by: the Pixel, 2026-12-07, where no voice over hers cut her).
var spk struct {
	mu       sync.Mutex
	sum, max float64
	n        int
	start    time.Time
}

func speakLevel(d *dialogue.Dialogue, pcm []byte, speaking bool) {
	spk.mu.Lock()
	defer spk.mu.Unlock()
	if !speaking {
		spk.n = 0
		return
	}
	if spk.n == 0 {
		spk.sum, spk.max, spk.start = 0, 0, time.Now()
	}
	var fs float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) / 32768
		fs += v * v
	}
	if n := len(pcm) / 2; n > 0 {
		if m := fs / float64(n); m > spk.max {
			spk.max = m
		}
		spk.sum += fs
		spk.n += n
	}
	if time.Since(spk.start) < time.Second {
		return
	}
	db := func(x float64) float64 { return math.Round(100*math.Log10(x+1e-12)) / 10 }
	d.Log("speak_level", map[string]any{"rms_db": db(spk.sum / float64(spk.n)), "max_db": db(spk.max)})
	spk.n = 0
}

// add counts pcm (s16le) in the window; at its end, the window's level when it was all quiet and of one radio state.
func (m *meter) add(now time.Time, pcm []byte, quiet, radio bool, usage string) (map[string]any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := &m.w
	if w.start.IsZero() || radio != w.radio || usage != w.usage {
		*w = window{start: now, radio: radio, usage: usage}
	}
	if !quiet {
		w.broken = true
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) / 32768
		w.sum += v * v
		w.n++
	}
	if now.Sub(w.start) < levelWindow {
		return nil, false
	}
	ok := !w.broken && w.n > 0
	var f map[string]any
	if ok {
		db := 10 * math.Log10(w.sum/float64(w.n)+1e-12)
		f = map[string]any{"rms_db": math.Round(db*10) / 10, "radio": w.radio, "usage": w.usage, "seconds": now.Sub(w.start).Seconds()}
		if !w.radio {
			f["usage"] = ""
		}
	}
	*w = window{start: now, radio: radio, usage: usage}
	return f, ok
}
