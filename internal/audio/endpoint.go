package audio

import (
	"math"
	"sync/atomic"
	"time"

	webrtcvad "github.com/maxhawkins/go-webrtcvad"
)

// The endpointer is the floor machine's ears for speech and silence: our machine, not the
// model, decides where an utterance starts and ends (N09-1071: the user's G and R).

type Kind int

const (
	Start Kind = iota // speech began; PCM is the pre-roll
	Audio             // 100 ms of the open utterance
	End               // the utterance ended (hang time of silence, or the length cap)
	// Barge: a voice over hers, clearly above her echo (BargeMargin), while she speaks: once per
	// utterance, as soon as the evidence holds (the dialog ducks her at once: the person's
	// feedback, before any word is transcribed)
	Barge
	// Noise: an utterance WebRTC's detector opened and the confirming detector never heard a voice in (Confirm):
	// nothing of it went out, no Start before it (a keyboard's clicks, a door)
	Noise
)

type Event struct {
	Kind    Kind
	PCM     []byte
	Ref     int           // mean echo-reference level over the frames (AEC active if > 0)
	Dur     time.Duration // End: the utterance's length
	Voiced  time.Duration // End: its voiced part
	Pitched time.Duration // End: its voiced part with a voice's pitch (Pitch): a click has none
	Forced  bool          // End: cut at MaxUtt
	Level   float64       // End: its voiced frames' loudness, dBFS RMS (0: none voiced): the microphone's level where she runs
	// End (Shadow) and Start: the confirming detector heard a voice in it, ConfirmAt after WebRTC opened it
	Confirmed bool
	ConfirmAt time.Duration
}

// Levels: the floor (MinLevel) and the barge-in margin (BargeMargin), changed while the endpointer runs (Set), as the
// host learns how its microphone is set (an array's own gain on or off moves her echo by 12 dB). The
// endpointer takes them between utterances only: one that is open, and a barge in it, keeps what it opened with.
// One pair, swapped whole: Set from any goroutine (it allocates), read per frame (it does not), never a new floor with
// an old margin. NoMargin: where there is no reference, a margin set later is not taken (the floor is).
type Levels struct {
	pair     atomic.Pointer[levelPair]
	noMargin atomic.Bool
}

type levelPair struct{ floor, margin float64 }

func NewLevels(floor, margin float64) *Levels {
	l := &Levels{}
	l.Set(floor, margin)
	return l
}

func (l *Levels) Set(floor, margin float64) { l.pair.Store(&levelPair{floor, margin}) }

// NoMargin: no reference to tell her echo by (its way off): from now on Get's margin is 0, whatever is Set.
func (l *Levels) NoMargin() { l.noMargin.Store(true) }

func (l *Levels) Get() (floor, margin float64) {
	p := l.pair.Load()
	if l.noMargin.Load() {
		return p.floor, 0
	}
	return p.floor, p.margin
}

type Endpointer struct {
	Mode    int           // WebRTC aggressiveness 0..3
	On      int           // voiced frames out of the last 10 that start an utterance
	Hang    time.Duration // unvoiced time that ends it
	PreRoll time.Duration // audio kept from before the start
	MaxUtt  time.Duration // longest utterance (media in the room must not hold the floor)
	Muted   func() bool   // the mic switch: frames are silence while it is off
	// BargeMargin: a voiced frame within this many dB of the echo reference's envelope is the
	// person's (her echo, after the array's canceller, is ~22 dB under it; a person near the
	// array ~3 dB: scripts/calib). 0: no Barge events (no reference: a plain microphone).
	BargeMargin float64
	// MinLevel: a voiced frame quieter than this (dBFS RMS) is not a voice in the room (0: off).
	// WebRTC's detector judges a voice's shape, not its loudness: behind a software canceller the
	// radio's talk, at -68 dBFS, still opened utterances and ducked the radio every 3 s (pero,
	// 2026-11-26; the person there: -39 dBFS).
	MinLevel float64
	// BargeLevel: with no reference (a software canceller before the capture), a voiced frame at
	// least this loud (dBFS RMS) is the person's: her echo there stays far under it (pero, 2026-11-26:
	// her voice -88 dBFS median, -69 at its loudest, after PipeWire's canceller; the person -39).
	// 0: off. Evidence and events as BargeMargin's (8 of 15 frames).
	BargeLevel float64
	// Levels: where MinLevel and BargeMargin may change while it runs (nil: they stay as given). Taken between
	// utterances only.
	Levels *Levels
	// Confirm: a second detector fed every frame (a neural one, internal/vad: Silero or TEN), true while it hears a
	// voice. An utterance WebRTC's detector opens is held (no Start, nothing sent) until Confirm hears a voice in it,
	// then started with all its audio from the pre-roll on; one that ends unheard is Noise (the user, 2026-11-30:
	// "Nina reacting strongly on keyboard typing"). nil: WebRTC's alone, as before.
	Confirm func(pcm []byte) bool
	// Shadow: Confirm judges and does not gate: every utterance starts as before; its End says whether it was heard.
	Shadow bool
	// Gate: whether Confirm holds an utterance now (nil: always). False: it only judges, as Shadow (the person turned
	// the noise filter off): each utterance starts at once, and its Confirmed still says whether a voice was heard.
	Gate func() bool
}

// barge is the evidence of a voice over hers: the reference's envelope (decaying 40 dB/s: her
// echo's tail in the room and the canceller's latency) and the last 15 frames' verdicts.
type barge struct {
	env  float64
	hist []bool
	sent bool
}

func dbfs(rms int) float64 {
	if rms <= 0 {
		return -120
	}
	return 20 * math.Log10(float64(rms)/32768)
}

// level: an utterance's loudness (dBFS RMS over its n voiced frames, sum their mean squares); 0 with none.
func level(sum float64, n int) float64 {
	if n == 0 || sum <= 0 {
		return 0
	}
	return math.Round(100*math.Log10(sum/float64(n))) / 10
}

// level: the evidence without a reference: a voiced frame at least min dBFS (8 of the last 15).
func (b *barge) level(min float64, voiced bool, speech []byte) bool {
	b.hist = append(b.hist, voiced && dbfs(RMS(speech)) >= min)
	if len(b.hist) > 15 {
		b.hist = b.hist[1:]
	}
	n := 0
	for _, v := range b.hist {
		if v {
			n++
		}
	}
	return n >= 8
}

// frame: true when the evidence of a voice over hers holds now (8 of the last 15 frames, 160 ms).
func (b *barge) frame(margin float64, voiced bool, speech []byte, ref int) bool {
	r := dbfs(ref)
	b.env = math.Max(r, b.env-40*0.02)
	if b.env < -120 {
		b.env = -120
	}
	over := voiced && b.env > -70 && dbfs(RMS(speech)) >= b.env-margin
	b.hist = append(b.hist, over)
	if len(b.hist) > 15 {
		b.hist = b.hist[1:]
	}
	n := 0
	for _, v := range b.hist {
		if v {
			n++
		}
	}
	return n >= 8
}

func (p *Endpointer) Run(in <-chan Frame, out chan<- Event) error {
	vad, err := webrtcvad.New()
	if err != nil {
		return err
	}
	if err := vad.SetMode(p.Mode); err != nil {
		return err
	}
	var (
		hist    []bool
		active  bool
		quiet   int
		voicedN int
		lvlSum  float64 // the voiced frames' mean squares, summed
		pitchN  int
		pitch   = NewPitch()
		frames  int
		refSum  int
		pre     [][]byte
		chunk   []byte
		bg      barge
		pending bool   // opened by WebRTC, not yet heard by Confirm: held, nothing sent
		held    []byte // its audio, from the pre-roll on
		heardAt int    // the frame (from the opening) Confirm first heard a voice in it; -1 none
		opened  int    // frames at the opening (the pre-roll's)
	)
	maxPre := int(p.PreRoll / (20 * time.Millisecond))
	hangF := int(p.Hang / (20 * time.Millisecond))
	maxF := int(p.MaxUtt / (20 * time.Millisecond))
	silence := make([]byte, frameByte)
	minLevel, margin := p.MinLevel, p.BargeMargin
	end := func(forced bool) {
		if pending { // never heard as a voice: nothing of it went out
			out <- Event{Kind: Noise, Dur: time.Duration(frames) * 20 * time.Millisecond,
				Voiced:  time.Duration(voicedN) * 20 * time.Millisecond,
				Pitched: time.Duration(pitchN) * 20 * time.Millisecond, Forced: forced}
			active, hist, pending, held = false, nil, false, nil
			bg.sent = false
			return
		}
		if len(chunk) > 0 {
			out <- Event{Kind: Audio, PCM: chunk}
			chunk = nil
		}
		ref := 0
		if frames > 0 {
			ref = refSum / frames
		}
		out <- Event{Kind: End, Ref: ref, Dur: time.Duration(frames) * 20 * time.Millisecond,
			Voiced: time.Duration(voicedN) * 20 * time.Millisecond, Level: level(lvlSum, voicedN),
			Pitched: time.Duration(pitchN) * 20 * time.Millisecond, Forced: forced,
			Confirmed: heardAt >= 0, ConfirmAt: time.Duration(max(heardAt, 0)) * 20 * time.Millisecond}
		active, hist = false, nil
		bg.sent = false
	}
	for f := range in {
		pcm := f.PCM
		if p.Muted != nil && p.Muted() {
			pcm = silence
		}
		voiced, _ := vad.Process(Rate, pcm)
		if p.Levels != nil && !active {
			minLevel, margin = p.Levels.Get()
		}
		if voiced && minLevel < 0 && dbfs(RMS(pcm)) < minLevel {
			voiced = false
		}
		pitched := pitch.Frame(pcm)                 // always: its window spans frames
		heard := p.Confirm != nil && p.Confirm(pcm) // always: its state spans frames
		hist = append(hist, voiced)
		if len(hist) > 10 {
			hist = hist[1:]
		}
		over := margin > 0 && bg.frame(margin, voiced, pcm, f.Ref)
		if p.BargeLevel < 0 && margin <= 0 {
			over = bg.level(p.BargeLevel, voiced, pcm)
		}
		if !active {
			pre = append(pre, pcm)
			if len(pre) > maxPre {
				pre = pre[1:]
			}
			n := 0
			for _, v := range hist {
				if v {
					n++
				}
			}
			if n >= p.On {
				active, quiet, voicedN, pitchN, frames, refSum = true, 0, 0, 0, len(pre), 0
				lvlSum = 0
				var b []byte
				for _, x := range pre {
					b = append(b, x...)
				}
				pre = nil
				heardAt, opened = -1, frames
				if heard {
					heardAt = 0
				}
				if p.Confirm != nil && !p.Shadow && (p.Gate == nil || p.Gate()) && !heard {
					pending, held = true, b // held until a voice is heard in it
					continue
				}
				out <- Event{Kind: Start, PCM: b, Ref: f.Ref, Confirmed: heard}
			}
			continue
		}
		frames++
		refSum += f.Ref
		if heard && heardAt < 0 {
			heardAt = frames - opened
		}
		if pending {
			held = append(held, pcm...)
			if heard { // a voice: started now, with all of it
				pending = false
				out <- Event{Kind: Start, PCM: held, Ref: f.Ref, Confirmed: true, ConfirmAt: time.Duration(heardAt) * 20 * time.Millisecond}
				held = nil
			}
		} else {
			chunk = append(chunk, pcm...)
		}
		if over && !bg.sent && !pending {
			bg.sent = true
			out <- Event{Kind: Barge, Ref: f.Ref}
		}
		if voiced {
			quiet = 0
			voicedN++
			r := float64(RMS(pcm)) / 32768
			lvlSum += r * r
			if pitched {
				pitchN++
			}
		} else {
			quiet++
		}
		if len(chunk) >= 5*frameByte {
			out <- Event{Kind: Audio, PCM: chunk, Ref: f.Ref}
			chunk = nil
		}
		switch {
		case quiet >= hangF:
			end(false)
		case maxF > 0 && frames >= maxF:
			end(true)
		}
	}
	return nil
}
