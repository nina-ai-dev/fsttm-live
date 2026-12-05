package mobile

import (
	"context"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
	"github.com/nina-ai-dev/fsttm-live/pkg/dialogue"
)

// The app's radio and the person's voice (the maintainer, 2026-12-05, Pixel build 60): the radio was ducked only
// under her voice, never under the person's, and its sound reached her microphone past the echo canceller.

var (
	radioOn    atomic.Bool  // the app's radio plays (or loads): radio.play, until radio.stop or Stopped
	radioUsage atomic.Value // the radio's audio usage the app reports (media, voice_communication, assistant)
)

// duckFor: the radio goes down for the person: her name heard while she sleeps (heeding before she is awake), or,
// awake, an utterance open, her reply or her voice, or the floor not free. Asleep, a sound alone (the radio's own
// words) ducks nothing: it would pump the music.
func duckFor(s plugin.Status) bool {
	if !s.Awake {
		return s.Heeding
	}
	return s.Hearing || s.Replying || s.Speaking || !strings.HasPrefix(s.Floor, "FREE")
}

// ducker holds the duck a little after its cause ends (duckHold): the floor's gaps between her name and the words
// do not bring the music up and down.
type ducker struct {
	on    bool
	until time.Time
}

const duckHold = 700 * time.Millisecond

// step: the duck now (want: its cause), and whether it changed.
func (k *ducker) step(now time.Time, want bool) (on, changed bool) {
	if want {
		k.until = now.Add(duckHold)
	}
	on = want || now.Before(k.until)
	changed = on != k.on
	k.on = on
	return on, changed
}

// ducking follows her state and tells the app's speaker to duck its radio; each edge is logged (radio_duck).
func ducking(ctx context.Context, d *dialogue.Dialogue) {
	var k ducker
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			on, changed := k.step(now, duckFor(d.Status()))
			if !changed {
				continue
			}
			mu.Lock()
			sp := speaker
			mu.Unlock()
			if sp != nil {
				sp.Duck(on)
			}
			if radioOn.Load() {
				d.Log("radio_duck", map[string]any{"on": on})
			}
		}
	}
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
