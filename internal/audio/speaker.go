package audio

import (
	"encoding/binary"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// Speaker plays one reply at a time (24 kHz s16le mono, what the Live API and RHVoice give)
// through aplay. Write never blocks the caller: the reply arrives faster than real time and
// is queued. Finish ends the reply (Done fires when the last sample has played); Cut kills it
// at once, the local half of a barge-in (Done then fires with false).
type Speaker struct {
	Device string // aplay -D (empty: the default output), or pulse:SINK
	Rate   int
	Done   chan bool // one per reply: true played to the end, false cut or failed

	// Level is her speech's loudness out, in dBFS RMS, for a bubble of 1 m: the acoustic
	// calibration's minimum (scripts/calib: as loud at the microphones as a person talking near
	// them). 0: no normalising, her voice as recorded (times SetGain).
	Level float64
	// Slope is how much louder she gets per doubling of the radius, dB (0: 6, the free field's):
	// the person's distance calibration fits it (comfortable at r metres: Slope·log2(r) over the
	// minimum).
	Slope float64
	// OnDuck is told when her voice is ducked or back (the music follows it at once: a reflex,
	// not the rules' next beat)
	OnDuck func(on bool)
	// Offset: the distance calibration's dB at 1 m over the minimum (0: the minimum is at 1 m). With
	// the slope alone a point under ~1.2 m could not be kept: Save put the bubble at that distance and
	// lost the loudness the person had set (2026-11-26)
	Offset float64

	mu     sync.Mutex
	cur    *reply
	gain   float64 // 0: 1 (as recorded); SetGain
	bubble float64 // metres her voice is meant to reach (0: 1); SetBubble
	reach  float64 // the person's distance (0: unknown); SetReach
	est    float64 // her stream's speech level, dBFS RMS (a running estimate)
	last   []byte  // the last reply as it came (up to SampleMax): Sample plays it again
	cur0   []byte  // the current reply's, while it comes
	ducked atomic.Bool
	sink   func([]byte) // a remote listener (SetRemote), nil: the speakers
	over   func()       // told when a reply's last piece has gone to the listener (SetRemoteOver)
}

// DuckGain is her voice while a person speaks over it (-12 dB): the barge-in's feedback, before
// the words decide (a cut, or her full voice back).
const DuckGain = 0.25

// Stats: the stream's learnt speech level and the level it is brought to now (dBFS RMS), and
// the radius it is aimed at (metres).
func (s *Speaker) Stats() (est, target, radius float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.radius()
	return s.est, s.Level + s.Gain(r), r
}

// Duck lowers her voice now, as it is played (not as it is queued: the reply comes faster than
// real time), or brings it back.
func (s *Speaker) Duck(on bool) {
	if s.ducked.Swap(on) != on && s.OnDuck != nil {
		go s.OnDuck(on)
	}
}

// Ducked reports whether her voice is lowered (or paused: silent).
func (s *Speaker) Ducked() bool { return s.ducked.Load() || s.Paused() }

// MaxGain is the loudest the calibration allows over the minimum: +12 dB, her echo still 10 dB
// under the person's voice on the processed channel (+18: her echo opens utterances).
const MaxGain = 12.0

// SampleMax is the length of her last reply kept for Sample (24 kHz s16le: 12 s).
const SampleMax = 24000 * 2 * 12

func (s *Speaker) slope() float64 {
	if s.Slope > 0 {
		return s.Slope
	}
	return 6
}

// MaxBubble is the widest bubble: MaxGain at the slope (4 m at 6 dB a doubling, no offset).
func (s *Speaker) MaxBubble() float64 { return math.Pow(2, (MaxGain-s.Offset)/s.slope()) }

// Gain is the dB over the minimum for a radius in metres: the offset (the distance calibration's
// level at 1 m), and the slope for each doubling.
func (s *Speaker) Gain(r float64) float64 { return s.Offset + s.slope()*math.Log2(r) }

// SetOffset is the distance calibration's dB at 1 m over the calibrated minimum (clipped to ±MaxGain).
func (s *Speaker) SetOffset(db float64) {
	s.mu.Lock()
	s.Offset = math.Max(-MaxGain, math.Min(MaxGain, db))
	if s.bubble > 0 {
		s.bubble = math.Max(0.5, math.Min(s.bubble, s.MaxBubble()))
	}
	s.mu.Unlock()
}

// SetGain scales her voice from the next chunk on. 1 is as recorded; clipped to [0.2, 2].
func (s *Speaker) SetGain(g float64) {
	s.mu.Lock()
	s.gain = math.Max(0.2, math.Min(2, g))
	s.mu.Unlock()
}

// SetBubble is how far her voice carries, in metres (the person's knob): 1 is the calibrated
// minimum, each doubling Slope dB louder; [0.5, MaxBubble].
func (s *Speaker) SetBubble(m float64) {
	s.mu.Lock()
	s.bubble = math.Max(0.5, math.Min(s.MaxBubble(), m))
	s.mu.Unlock()
}

// SetSlope is the distance calibration's dB per doubling (clipped to 2..9).
func (s *Speaker) SetSlope(db float64) {
	s.mu.Lock()
	s.Slope = math.Max(2, math.Min(9, db))
	s.bubble = math.Min(s.bubble, s.MaxBubble())
	s.mu.Unlock()
}

// Sample plays her last reply again at the level now (the knob being set); false when there is
// none or she is speaking.
func (s *Speaker) Sample() bool {
	s.mu.Lock()
	pcm := s.last
	busy := s.cur != nil
	s.mu.Unlock()
	if len(pcm) == 0 || busy {
		return false
	}
	for i := 0; i < len(pcm); i += 4800 {
		s.Write(pcm[i:min(len(pcm), i+4800)])
	}
	s.mu.Lock()
	s.cur0 = nil // a sample is not a reply to keep
	s.mu.Unlock()
	s.Finish()
	return true
}

// SetReach is the person's distance (the radar): she speaks to reach them, never past the
// bubble. 0: unknown (the bubble's edge).
func (s *Speaker) SetReach(m float64) { s.mu.Lock(); s.reach = m; s.mu.Unlock() }

// Radius is where her voice is aimed now: the person, within the bubble.
func (s *Speaker) Radius() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.radius()
}

func (s *Speaker) radius() float64 {
	b := s.bubble
	if b == 0 {
		b = 1
	}
	if s.reach > 0 {
		return math.Max(0.5, math.Min(b, s.reach))
	}
	return b
}

// level: the gain that brings a chunk of her stream to Level at the radius. The stream's own
// level is learnt from its voiced chunks (a slow average, kept across replies: one reply's start
// is not louder than its end).
func (s *Speaker) level(pcm []byte) float64 {
	if s.est == 0 {
		s.est = -20 // what the Live voice gives, about, before the first measure
	}
	if r := RMS(pcm); r > 0 {
		// an average of the chunks' energies, as the calibration measured speech (an average of
		// their dB reads speech ~3 dB lower: live, 2026-11-25, her feed at -33 for a -36 target)
		if d := 20 * math.Log10(float64(r)/32768); d > -50 {
			p := math.Pow(10, s.est/10)
			s.est = 10 * math.Log10(p+(math.Pow(10, d/10)-p)*0.05)
		}
	}
	return math.Pow(10, (s.Level-s.est+s.Gain(s.radius()))/20)
}

// scale is pcm (s16le) at the gain, a copy.
// fade: her voice's gain moves toward the duck's (or back) within two 20 ms pieces, ramped across
// each: a step of 12 dB at once was heard as a click (pero, 2026-11-26).
type fade struct{ g float64 }

func (f *fade) apply(p []byte, ducked bool) []byte {
	to := 1.0
	if ducked {
		to = DuckGain
	}
	if f.g == 0 {
		f.g = 1
	}
	g0, g1 := f.g, to
	if d := 0.5 * (1 - DuckGain); math.Abs(g1-g0) > d {
		g1 = g0 + math.Copysign(d, g1-g0)
	}
	f.g = g1
	if g0 == 1 && g1 == 1 {
		return p
	}
	out := make([]byte, len(p)&^1)
	n := len(out) / 2
	for i := 0; i < n; i++ {
		g := g0 + (g1-g0)*float64(i)/float64(max(n, 1))
		v := float64(int16(binary.LittleEndian.Uint16(p[2*i:]))) * g
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Max(-32768, math.Min(32767, v)))))
	}
	return out
}

func scale(pcm []byte, g float64) []byte {
	out := make([]byte, len(pcm)&^1)
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) * g
		binary.LittleEndian.PutUint16(out[i:], uint16(int16(math.Max(-32768, math.Min(32767, v)))))
	}
	return out
}

// loudness keeps a reply's gain between its pieces: it moves within one and never jumps (a click), it goes up again
// slowly, and above 1 it goes no higher than the piece's peak allows, so that louder than recorded is not clipped (an
// application that sets the gain from the sound bubble, past where she is as recorded). At 1, or the same gain at or
// under 1 all along, the piece is as scale made it.
type loudness struct{ now float64 }

func (l *loudness) apply(pcm []byte, g float64) []byte {
	peak := 1.0
	for i := 0; i+1 < len(pcm); i += 2 {
		peak = math.Max(peak, math.Abs(float64(int16(binary.LittleEndian.Uint16(pcm[i:])))))
	}
	to := g
	if to > 1 {
		to = math.Max(1, math.Min(to, 32000/peak))
	}
	from := l.now
	if from == 0 {
		from = to
	}
	if from > 1 {
		from = math.Min(from, math.Max(1, 32000/peak)) // the piece's peak may be its first sample
	}
	if to > from*1.1 {
		to = from * 1.1 // up again slowly, or a loud syllable would pump the next
	}
	l.now = to
	if from == 1 && to == 1 {
		return pcm
	}
	if from == to {
		return scale(pcm, to)
	}
	out := make([]byte, len(pcm)&^1)
	n := len(out) / 2
	for i := range n {
		gi := from + (to-from)*float64(i)/float64(n)
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) * gi
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Max(-32768, math.Min(32767, v)))))
	}
	return out
}

type reply struct {
	loud    loudness // its gain between its pieces
	cmd     *exec.Cmd
	sink    func([]byte) // a remote listener's (no cmd)
	q       chan []byte
	start   time.Time
	written int
	cut     bool

	out outlet // where its pieces go

	// a pause (Pause): her voice stopped where it is heard, the rest kept to play from there
	wmu    sync.Mutex    // one piece output at a time; a pause waits for the one under way
	paused bool          // under the speaker's mu
	resume chan struct{} // closed when the pause ends (or the reply is cut)
	pend   [][]byte      // pieces output but not heard when the pause began: played again first
	sent   []piece       // the pieces output lately, each with where it is heard in the reply
	base   time.Time     // when the reply's audio at 0 is heard: moved on by an underrun and by a pause
	at     time.Duration // the audio output so far (at a pause: what had been heard)
}

// piece: 20 ms of a reply as output, and where in the reply it is heard.
type piece struct {
	at time.Duration
	p  []byte
}

// SetDevice: where her next reply plays (the echo canceller's sink while it is loaded, its master while not); a
// reply playing goes on where it is.
func (s *Speaker) SetDevice(device string) { s.mu.Lock(); s.Device = device; s.mu.Unlock() }

func NewSpeaker(device string, rate int) *Speaker {
	return &Speaker{Device: device, Rate: rate, Done: make(chan bool, 8)}
}

// SetRemote sends her voice to a remote listener instead of the speakers (her screen on a phone,
// the user, 2026-11-25): from the next reply on, each chunk goes to sink, paced in real time so a
// reply's end and a cut mean what they mean here; sink(nil) is a cut (the listener drops what it
// holds). nil: the speakers again. Her calibrated level and bubble are the room's: not applied.
func (s *Speaker) SetRemote(sink func(pcm []byte)) {
	s.mu.Lock()
	s.sink = sink
	s.mu.Unlock()
}

// SetRemoteOver: the remote listener is told (over) when the last piece of a reply has gone to its sink, the silence
// that ends it included: nothing of that reply follows, and what the listener holds is all there is to play. A reply
// that is cut is not told (sink(nil) says that). A reply that was paused after its last piece and plays its rest again
// is told once more, after that rest. From the next reply on, as SetRemote; nil: nobody is told.
func (s *Speaker) SetRemoteOver(over func()) {
	s.mu.Lock()
	s.over = over
	s.mu.Unlock()
}

// Remote reports whether her voice goes to a remote listener.
func (s *Speaker) Remote() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.sink != nil }

// outlet: where a reply's pieces go. The remote listener's is paced at most lead ahead of real time; aplay's (or pacat's)
// pipe paces itself. stop drops what is held there: the listener told to drop it, the player killed (a later write
// starts one again).
type outlet interface {
	write(p []byte) error
	stop()
	end() // the reply's last piece is out: wait until it has been heard
}

type remoteOut struct {
	s    *Speaker
	r    *reply
	sink func([]byte)
	over func() // SetRemoteOver's, as it was when the reply began
}

func (o *remoteOut) write(p []byte) error {
	const lead = 250 * time.Millisecond
	o.sink(p)
	o.s.mu.Lock()
	ahead := o.r.base.Add(o.r.at + o.s.dur(len(p))).Sub(time.Now())
	o.s.mu.Unlock()
	if ahead > lead {
		time.Sleep(ahead - lead)
	}
	return nil
}

func (o *remoteOut) stop() { o.sink(nil) }

func (o *remoteOut) end() {
	if o.over != nil {
		o.over()
	}
	o.s.mu.Lock()
	left := time.Until(o.r.base.Add(o.r.at))
	o.s.mu.Unlock()
	time.Sleep(max(0, left) + 150*time.Millisecond)
}

type localOut struct {
	s *Speaker
	// device: the speaker's Device when the reply opened, read under the caller's lock (open runs under Write's s.mu):
	// start never takes s.mu itself, so the first chunk's start under Write's lock does not wait on it for good
	// (2026-12-19: start re-locked s.mu to read Device and her engine's loop hung at her narrator's first chunk)
	device string
	mu     sync.Mutex
	cmd    *exec.Cmd
	w      io.WriteCloser
	pw     *pwPlayer // a pipewire: device's stream (no process): w is it
	fail   bool      // the player could not be started
}

// running: a player is open (a program, or a PipeWire stream)
func (o *localOut) running() bool { return o.cmd != nil || o.pw != nil }

func (o *localOut) start() error {
	device := o.device
	if node, ok := strings.CutPrefix(device, "pipewire:"); ok { // a PipeWire node: her own stream, no program
		p, err := pwPlay(node, o.s.Rate)
		if err != nil {
			o.fail = true
			return err
		}
		o.pw, o.w = p, p
		return nil
	}
	var cmd *exec.Cmd
	if sink, ok := strings.CutPrefix(device, "pulse:"); ok { // a PulseAudio sink, e.g. an echo canceller's
		cmd = exec.Command("pacat", "-d", sink, "--rate="+strconv.Itoa(o.s.Rate), "--channels=1", "--format=s16le", "--latency-msec=60")
	} else {
		args := []string{"-q", "-f", "S16_LE", "-r", strconv.Itoa(o.s.Rate), "-c", "1", "-t", "raw"}
		if device != "" {
			args = append([]string{"-D", device}, args...)
		}
		cmd = exec.Command("aplay", args...)
	}
	w, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		o.fail = true
		return err
	}
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		// a small pipe: what is written is played within ~85 ms
		unix.FcntlInt(f.Fd(), unix.F_SETPIPE_SZ, 4096)
	}
	o.cmd, o.w = cmd, w
	return nil
}

func (o *localOut) write(p []byte) error {
	o.mu.Lock()
	if !o.running() {
		if err := o.start(); err != nil {
			o.mu.Unlock()
			return err
		}
	}
	w := o.w
	o.mu.Unlock()
	_, err := w.Write(p)
	return err
}

func (o *localOut) stop() {
	o.mu.Lock()
	cmd, w, pw := o.cmd, o.w, o.pw
	o.cmd, o.w, o.pw = nil, nil, nil
	o.mu.Unlock()
	if cmd != nil {
		cmd.Process.Kill()
		w.Close()
		go cmd.Wait()
	}
	if pw != nil {
		pw.Kill()
	}
}

func (o *localOut) end() {
	o.mu.Lock()
	cmd, w, pw := o.cmd, o.w, o.pw
	o.mu.Unlock()
	if cmd != nil {
		w.Close()
		cmd.Wait()
	}
	if pw != nil {
		pw.Close() // what was written plays out
	}
	o.mu.Lock()
	if o.cmd == cmd && o.pw == pw {
		o.cmd, o.w, o.pw = nil, nil, nil // played out: a piece after a pause starts the player again
	}
	o.mu.Unlock()
}

// dur: how long n bytes of her voice play.
func (s *Speaker) dur(n int) time.Duration {
	return time.Duration(n/2) * time.Second / time.Duration(s.Rate)
}

// openRemote: a reply to the remote listener, kept at most a quarter of a second ahead of real time.
func (s *Speaker) openRemote(sink func([]byte)) *reply {
	s.ducked.Store(false)
	r := &reply{q: make(chan []byte, 8192), start: time.Now(), sink: sink}
	r.out = &remoteOut{s: s, r: r, sink: sink, over: s.over} // under the caller's s.mu
	go s.play(r, r.q, r.out)
	return r
}

// open: the reply's player, under s.mu (Write holds it).
func (s *Speaker) open() *reply {
	if s.sink != nil {
		return s.openRemote(s.sink)
	}
	o := &localOut{s: s, device: s.Device} // under the caller's s.mu
	if err := o.start(); err != nil {
		s.Done <- false
		return nil
	}
	s.ducked.Store(false)
	r := &reply{cmd: o.cmd, q: make(chan []byte, 8192), start: time.Now(), out: o}
	go s.play(r, r.q, o)
	return r
}

// play outputs a reply piece by piece (20 ms: a duck applies from the next piece, faded over two), through a pause
// (it waits, then plays again what had not been heard), until it is played out or cut; then Done.
func (s *Speaker) play(r *reply, q chan []byte, o outlet) {
	const step = 960 // 20 ms at 24 kHz
	var fd fade
	// out: one piece out, recorded where it is heard; false when the reply is over (cut, or the player failed)
	out := func(p []byte) bool {
		for {
			r.wmu.Lock()
			s.mu.Lock()
			cut, paused, wait := r.cut, r.paused, r.resume
			s.mu.Unlock()
			if cut {
				r.wmu.Unlock()
				return false
			}
			if paused {
				r.wmu.Unlock()
				<-wait
				continue
			}
			// what a pause held back goes first, then this piece
			s.mu.Lock()
			pend := r.pend
			r.pend = nil
			s.mu.Unlock()
			list := pend
			if p != nil {
				list = append(list, p)
			}
			if len(list) == 0 {
				r.wmu.Unlock()
				return true
			}
			for i, b := range list {
				if err := o.write(b); err != nil {
					s.mu.Lock()
					paused, failed := r.paused, !r.paused && !r.cut
					if paused { // stopped under it by a pause: it and the rest are played after
						r.pend = append(r.pend, list[i:]...)
					}
					s.mu.Unlock()
					r.wmu.Unlock()
					if failed {
						return false
					}
					break
				}
				s.mu.Lock()
				if now := time.Now(); r.base.IsZero() || r.base.Add(r.at).Before(now) {
					r.base = now.Add(-r.at) // an underrun (or the first piece): what follows is heard from now
				}
				r.sent = append(r.sent, piece{at: r.at, p: b})
				r.at += s.dur(len(b))
				for len(r.sent) > 0 && r.sent[0].at < r.at-2*time.Second {
					r.sent = r.sent[1:]
				}
				s.mu.Unlock()
				if i == len(list)-1 {
					r.wmu.Unlock()
					return true
				}
			}
		}
	}
	ok := true
	for b := range q {
		for i := 0; ok && i < len(b); i += step {
			ok = out(fd.apply(b[i:min(len(b), i+step)], s.ducked.Load()))
		}
		if !ok {
			break
		}
	}
	for ok { // played out, unless a pause came meanwhile: then what it held back, after it
		o.end()
		s.mu.Lock()
		again := r.paused || len(r.pend) > 0
		s.mu.Unlock()
		if !again {
			break
		}
		ok = out(nil)
	}
	s.mu.Lock()
	if s.cur == r {
		s.cur = nil
	}
	cut := r.cut
	s.mu.Unlock()
	s.Done <- !cut
}

// Pause stops her voice where it is heard, at once (nothing of it plays under the person: a barge-in's first moment,
// the user, 2026-12-19: "it shouldn't be ducking, it should be a hard stop for speech"), and keeps the rest: off, it
// goes on from there (what had been output but not heard is played again). A cut ends a paused reply as any.
func (s *Speaker) Pause(on bool) {
	s.mu.Lock()
	r := s.cur
	if r == nil || r.cut || r.paused == on {
		s.mu.Unlock()
		return
	}
	if !on {
		r.paused = false
		r.base = time.Now().Add(-r.at)
		close(r.resume)
		s.mu.Unlock()
		if s.OnDuck != nil {
			go s.OnDuck(false)
		}
		return
	}
	r.paused, r.resume = true, make(chan struct{})
	s.mu.Unlock()
	if s.OnDuck != nil {
		go s.OnDuck(true)
	}
	if r.sink != nil { // the listener: the piece under way settled, then it drops what it holds (no piece after)
		r.wmu.Lock()
		r.out.stop()
	} else { // the player killed first (a write under way fails), then the piece under way settled
		r.out.stop()
		r.wmu.Lock()
	}
	s.mu.Lock()
	heard := r.at
	if !r.base.IsZero() {
		heard = min(r.at, max(0, time.Since(r.base)))
	}
	var keep [][]byte
	for _, pc := range r.sent {
		if pc.at+s.dur(len(pc.p)) > heard {
			keep = append(keep, pc.p)
		}
	}
	r.pend = append(keep, r.pend...)
	if len(keep) > 0 {
		for _, pc := range r.sent {
			if pc.at+s.dur(len(pc.p)) > heard {
				r.at = pc.at
				break
			}
		}
	}
	r.sent = nil
	s.mu.Unlock()
	r.wmu.Unlock()
}

// Position is how much of the reply playing has been heard, and how much written to it (0, 0: none playing).
func (s *Speaker) Position() (heard, written time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return 0, 0
	}
	return s.position(s.cur)
}

// position: Position's, under s.mu.
func (s *Speaker) position(r *reply) (heard, written time.Duration) {
	written = time.Duration(r.written/2) * time.Second / time.Duration(s.Rate)
	heard = min(time.Since(r.start), written)
	if !r.base.IsZero() { // where it is heard: underruns and pauses taken out
		heard = min(r.at, max(0, time.Since(r.base)))
		if r.paused {
			heard = r.at
		}
	}
	return heard, written
}

// Paused reports whether her voice is paused.
func (s *Speaker) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur != nil && s.cur.paused
}

// Write queues audio of the current reply, starting the player on the first chunk.
func (s *Speaker) Write(pcm []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		if s.cur = s.open(); s.cur == nil {
			return
		}
	}
	if s.cur.q == nil { // finished, still playing out: not a new reply's place
		return
	}
	s.cur.written += len(pcm)
	if len(s.cur0) < SampleMax {
		s.cur0 = append(s.cur0, pcm[:min(len(pcm), SampleMax-len(s.cur0))]...)
	}
	g := 1.0
	if s.gain != 0 {
		g = s.gain
	}
	if s.Level != 0 && s.cur.sink == nil {
		g *= s.level(pcm)
	}
	pcm = s.cur.loud.apply(pcm, g)
	select {
	case s.cur.q <- pcm:
	default: // longer than the queue: drop rather than block the dialog
	}
}

// Playing reports whether a reply is open or still playing out.
func (s *Speaker) Playing() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cur != nil }

// Tail is the silence after each reply (Finish), so the player never ends on her last word.
const Tail = 500 * time.Millisecond

// Finish closes the reply: Done fires when aplay has played it out. It reports false when no
// reply was open (nothing to wait for).
func (s *Speaker) Finish() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return false
	}
	if s.cur.q != nil {
		// her reply's tail, silence: the last half second of a sentence was sometimes cut (the user, 2026-11-30: "add
		// 0.5 sec silence of each utterance"); the player plays it out before it ends, so her last word is heard whole
		select {
		case s.cur.q <- make([]byte, int(Tail.Seconds()*float64(s.Rate))*2):
		default:
		}
		close(s.cur.q)
		s.cur.q = nil
	}
	if len(s.cur0) > 24000 { // a second or more: what Sample plays
		s.last = s.cur0
	}
	s.cur0 = nil
	return true
}

// Cut stops the reply now and returns how much of it had been heard and written.
func (s *Speaker) Cut() (heard, written time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.cur
	if r == nil {
		return 0, 0
	}
	heard, written = s.position(r)
	r.cut = true
	if r.paused {
		r.paused = false
		close(r.resume) // its player goes on to see the cut
	}
	if r.q != nil {
		close(r.q)
		r.q = nil
	}
	go r.out.stop() // the listener drops what it holds; the player is killed
	s.cur = nil
	s.cur0 = nil
	return heard, written
}
