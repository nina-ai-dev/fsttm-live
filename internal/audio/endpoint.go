package audio

import (
	"math"
	"sort"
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
	Loudest Loudest       // End, where barge-in is by level (BargeLevel): its loudest voice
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
	echo     atomic.Pointer[[]Loudest] // her own voice's last levels at this microphone (HeardEcho)
	louder   atomic.Int64              // when a voice louder than her echo was last heard, in Unix nanoseconds
}

// Loudest: an utterance's loudest voice, dBFS: the level its voiced frames held for 160 ms (Voice: levelOver of 15
// frames) and for 80 ms (Word: wordOver). The measures a voice over hers is judged by, so her echo is learned in them.
type Loudest struct{ Voice, Word float64 }

// echoKept: how many of her last echoes are kept; EchoOver: how far over the loudest of them (dB) a voice is a
// person's. A desk microphone 1.2 m from her loudspeaker, no canceller (31 December 2026): her echo's mean -30 to -32
// dBFS, the person's -21 to -26. Her echo was over the fixed barge level (-38), so her replies paused for herself.
const (
	echoKept = 4
	EchoOver = 2.0
)

// HeardEcho: an utterance that proved to be her own voice was this loud. Where there is no reference, a voice over hers
// must from now on be louder than her echo, not only than BargeLevel.
func (l *Levels) HeardEcho(e Loudest) {
	if e.Voice >= 0 || e.Voice <= -120 { // not measured, or nothing voiced
		return
	}
	var kept []Loudest
	if p := l.echo.Load(); p != nil {
		kept = *p
	}
	kept = append(append([]Loudest(nil), kept...), e)
	kept = kept[max(0, len(kept)-echoKept):]
	l.echo.Store(&kept)
}

// Echo: the loudest of her last echoes; false when none was heard.
func (l *Levels) Echo() (Loudest, bool) {
	p := l.echo.Load()
	if p == nil {
		return Loudest{}, false
	}
	top := (*p)[0]
	for _, e := range *p {
		top.Voice, top.Word = max(top.Voice, e.Voice), max(top.Word, e.Word)
	}
	return top, true
}

// OnlyEcho: her echo's level is known, there is no reference, and nothing louder was heard since: what a keyword
// spotter heard in it may be her own words.
func (l *Levels) OnlyEcho(since time.Duration) bool {
	_, known := l.Echo()
	return known && l.noMargin.Load() && time.Since(time.Unix(0, l.louder.Load())) > since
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
	// Stale: a frame to let go unseen: read under a gate since changed (Capture.Gate). nil: none.
	Stale func(Frame) bool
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
	db   []float64 // the last 15 frames' levels, voiced (-120: not)
	top  Loudest   // the utterance's loudest
	sent bool
}

// levelOver, wordOver: of the last 15 frames, how many are a voice over hers (160 ms), and a short word (80 ms).
const levelOver, wordOver = 8, 4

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

// level: without a reference, the level the last 15 frames' voice held for 160 ms (8 frames) and for 80 ms (4).
func (b *barge) level(voiced bool, speech []byte) Loudest {
	db := -120.0
	if voiced {
		db = dbfs(RMS(speech))
	}
	b.db = append(b.db, db)
	if len(b.db) > 15 {
		b.db = b.db[1:]
	}
	var by [15]float64
	n := copy(by[:], b.db)
	sort.Float64s(by[:n])
	at := func(k int) float64 {
		if n < k {
			return -120
		}
		return by[n-k]
	}
	now := Loudest{Voice: at(levelOver), Word: at(wordOver)}
	b.top.Voice, b.top.Word = max(b.top.Voice, now.Voice), max(b.top.Word, now.Word)
	return now
}

// frame: true when the evidence of a voice over hers holds now (8 of the last 15 frames, 160 ms).
func (b *barge) frame(margin float64, voiced bool, speech []byte, ref int) bool {
	r := dbfs(ref)
	b.env = math.Max(r, b.env-40*0.02)
	if b.env < -120 {
		b.env = -120
	}
	over := voiced && b.env > refStill && dbfs(RMS(speech)) >= b.env-margin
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
			Confirmed: heardAt >= 0, ConfirmAt: time.Duration(max(heardAt, 0)) * 20 * time.Millisecond, Loudest: bg.top}
		active, hist = false, nil
		bg.sent = false
	}
	for f := range in {
		if p.Stale != nil && p.Stale(f) {
			continue
		}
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
			voice, word := p.BargeLevel, p.BargeLevel
			if p.Levels != nil {
				if e, ok := p.Levels.Echo(); ok {
					voice, word = max(voice, e.Voice+EchoOver), max(word, e.Word+EchoOver)
				}
			}
			now := bg.level(voiced, pcm)
			over = now.Voice >= voice
			if now.Word >= word && p.Levels != nil {
				p.Levels.louder.Store(time.Now().UnixNano())
			}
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
				lvlSum, bg.top = 0, Loudest{Voice: -120, Word: -120}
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
