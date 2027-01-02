// Package dialogue is a voice, as a library: everything built from the config (the mic, the
// endpointer, the local wake word, the two Live sessions, the speaker, the floor), the
// preferences applied, and the Host the plugins see. fsttm-live's cmd/fsttm-live is a sample
// program on it; a host (an agent) embeds it as its voice channel, with its own tools, names,
// words and event kinds (DeclareKinds).
//
//	cfg, _ := dialogue.LoadConfig(path)
//	d, _ := dialogue.New(ctx, cfg, dialogue.NewEvents(w), dialogue.Tools{Decls: ..., Funcs: ...})
//	d.SavePrefs = myStore            // where a preferences change goes (default: the config file)
//	go d.Run(ctx)
//	d.Context(key, line)             // silent context for the voice session (a newer line replaces the older)
//	d.Note("important", text)        // a NOTE to the floor: said when the floor is free and the knob allows
//	ch, stop := d.Subscribe()        // the dialogue's events (heard, turn, said, cut, attention, …)
package dialogue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
	"github.com/nina-ai-dev/fsttm-live/internal/kws"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
	"github.com/nina-ai-dev/fsttm-live/internal/oww"
	"github.com/nina-ai-dev/fsttm-live/internal/paradee"
	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
	"github.com/nina-ai-dev/fsttm-live/internal/rhvoice"
	"github.com/nina-ai-dev/fsttm-live/internal/vad"
	"google.golang.org/genai"
)

// LiveVoices are the Live API's prebuilt voices.
var LiveVoices = []string{"Puck", "Charon", "Kore", "Fenrir", "Aoede", "Leda", "Orus", "Zephyr",
	"Achernar", "Achird", "Algenib", "Algieba", "Alnilam", "Autonoe", "Callirrhoe", "Despina",
	"Enceladus", "Erinome", "Gacrux", "Iapetus", "Laomedeia", "Pulcherrima", "Rasalgethi",
	"Sadachbia", "Sadaltager", "Schedar", "Sulafat", "Umbriel", "Vindemiatrix", "Zubenelgenubi"}

// ToolFunc runs one of the voice session's tools: its arguments in, its result out. A result marked quiet
// (QuietField: true) owes the person nothing: a reply that says nothing after only such calls is not followed up.
type ToolFunc = live.ToolFunc

// QuietField: the tool result's field that marks it quiet (live.QuietField).
const QuietField = live.QuietField

// ToolTurnWords returns the person's original words for a tool call. It is empty for a note
// or a call without an active source turn. Model-generated tool arguments do not affect it.
func ToolTurnWords(ctx context.Context) string { return live.ToolTurnWords(ctx) }

// TraceTool logs this proposal's source turn and its host verdicts alongside the tool result.
func TraceTool(ctx context.Context) { live.TraceTool(ctx) }

type ToolVerdict = live.ToolVerdict

// NoAnswer: why a person's turn got no answer (Dialogue.NoAnswer).
type NoAnswer = live.NoAnswer

const (
	NoAnswerDial     = live.NoAnswerDial
	NoAnswerRefused  = live.NoAnswerRefused
	NoAnswerBusy     = live.NoAnswerBusy
	NoAnswerTimeout  = live.NoAnswerTimeout
	NoAnswerWordless = live.NoAnswerWordless
	NoAnswerFailed   = live.NoAnswerFailed
)

func RecordToolVerdict(ctx context.Context, verdict ToolVerdict) {
	live.RecordToolVerdict(ctx, verdict)
}

func RecordToolTarget(ctx context.Context, target string) { live.RecordToolTarget(ctx, target) }

// Tools is what SOURCES offer the voice session (declarations and their functions).
type Tools struct {
	Decls []*genai.Tool
	Funcs map[string]live.ToolFunc
	// Ordered: the tools whose calls in one message run one after another, in the model's order (live.Voice Ordered)
	Ordered map[string]bool
	// Offer: whether a tool is declared to the session opened now (nil: all; live.Voice Offer): one that is there only
	// while a plugin provides it
	Offer func(name string) bool
}

// MindSession is her mind as the dialogue holds it: Gemini Live's voice (live.Voice), or a text mind
// (live.TextMind: an OpenAI-compatible model, no voice; headless, the SITL).
type MindSession interface {
	dialog.Mind
	Connect(ctx context.Context) error
	SetVoiceName(name string)
	ContextKey(key, line string)
}

// Config is the dialogue's configuration (audio, models, dialog, prefs, plugins); Prefs the
// person's preferences in it.
type (
	Config = config.Config
	Prefs  = config.Prefs
	Events = evlog.Log
)

// LoadConfig reads a config file (the defaults, overridden by the file).
func LoadConfig(path string) (*Config, error) { return config.Load(path) }

// NewEvents is the dialogue's event log over writers (JSONL lines), with subscribers.
func NewEvents(w ...io.Writer) *Events { return evlog.New(w...) }

type Dialogue struct {
	kinds       kinds                        // the host's declared event kinds (kinds.go)
	panel       atomic.Pointer[http.Handler] // the web plugin's routes, once it started (SetPanel, PanelCall)
	unreachable atomic.Pointer[reachFail]    // her words and why while her mind cannot be reached (cannotReach); nil: nothing failed
	deafWhy     atomic.Pointer[string]       // the host's words for why she does not hear (Deaf); nil: it says nothing
	// SavePrefs keeps a preferences change (default: written back to the config file)
	SavePrefs func(Prefs) error
	// OnDuck: her voice was ducked (a person over her) or is back; Loudness has changed with it
	OnDuck func(on bool)
	// OnAction takes the panel's actions the dialogue does not know (the application's settings);
	// false: not one of its either
	OnAction func(action, arg string) (bool, error)
	// Unreachable: her words when her mind cannot be reached, from what the application knows (no key yet, and
	// where her setup asks for it); nil or "": her default sentence. Shown when there is no voice to say them.
	Unreachable func(err error) string
	// UnreachableWhy: why, as the application knows it ("key": none placed yet); nil, "" or another word: the
	// dialogue's own reading of the failure ("network" or "": ReachWhy)
	UnreachableWhy func(err error) string
	// NoReply: the application's words, in the person's language, when her reply timeout ends a person's turn and
	// nothing of hers came; called: a tool was called in that turn (dialog.Config.NoReply). nil or "": her own
	// sentence.
	NoReply func(called bool) string
	// NoAnswer: the application's words by the reason no answer came, for every reason and both minds; given, it is
	// asked in place of Unreachable and NoReply for what is said of a person's turn ("": her own sentence). err: the
	// failure, where there was one.
	NoAnswer func(why NoAnswer, called bool, err error) string
	// Asking: a question of hers is open, from the application's card and hold book (nil: none): awake, she keeps
	// attending until it is answered or lapses (dialog.Config.Asking).
	Asking func() bool
	// Direction: where a voice came from between two moments, as the application's microphone array knows it (one number
	// of degrees for an utterance, in the array's own count; false: not known). Asked beside the dialogue when an
	// utterance has ended, and never waited for. What it says is on a turn's event as FromField, which is in no line of
	// her events and goes to SubscribePrivate alone. Set before Run; nil (every host that says nothing): nothing of it
	Direction func(ctx context.Context, begins, ends time.Time) (deg float64, ok bool)

	Cfg    *config.Config
	Ev     *evlog.Log
	Engine *dialog.Engine
	Mind   MindSession
	Ears   *live.Ears
	spk    *audio.Speaker
	levels *audio.Levels // the floor and barge-in margin, as the host sets them while she runs (SetLevels)

	mu    sync.Mutex
	prefs config.Prefs
	muted atomic.Bool
	// aside: another window of hers is in front (her Qt app's profiles, the user 2026-12-21: "one profile at a time from
	// topmost window"): she hears nothing of this machine's microphone and says nothing aloud here, as with them off,
	// but nothing of her preferences changes (the action "aside": on, off; not saved); a remote screen's own still hear
	aside atomic.Bool
	// asideFor: "aside for:20s", aside until then unless told again (another of her on this machine, in an app's window
	// in front, the user 2026-12-21: a window gone without telling her leaves her hearing again by herself)
	asideMu  sync.Mutex
	asideFor *time.Timer
	// a remote microphone and voice (her screen on a phone, through /api/audio): remoteMic, a terminal's or the home's
	// is on (the room's capture is not heard)
	remoteMic atomic.Bool
	termMic   atomic.Bool  // a terminal holding her floor has its microphone on (RemoteMic)
	homeMic   atomic.Bool  // the device's own microphone, through its application, is on (HomeMic)
	termVoice bool         // a terminal has her voice (RemoteVoice), under mu
	homeSink  func([]byte) // the device's own speaker, through its application (HomeVoice), under mu
	homeOver  func()       // the application told that a reply's last piece is with it (HomeVoiceOver), under mu
	frames    chan audio.Frame
	fmu       sync.Mutex
	fclosed   bool
	rbuf      []byte
	capt      *audio.Capture
	// the host's gate on the room's microphone (RoomGate, gate.go): room is its count of changes twice, and 1 while shut
	room        atomic.Uint64
	roomMu      sync.Mutex
	roomChange  chan struct{} // closed at the next change (under roomMu)
	roomCapture *audio.Capture
	wake        *oww.Stream // openWakeWord, fed every frame while wakeHear (wake.engine: oww); under wakeMu
	wakeMu      sync.Mutex  // wake, and one switch of the wake word at a time (setWake)
	stops       *oww.Stops  // the interrupter set heard over her voice (dialog.wake.stops; nil: none loaded)
	stopWords   []string    // its words' models, her name apart (the heads her wake word's detector carries too)
	stopName    bool        // her name is one of its words (the last)
	stopsRide   atomic.Bool // her wake word's detector carries the stop words: it gives them its scores (rideStops)
	wantWord    wakeWord    // the word a persona set (SetWakeWord), for a listener made after it (under wakeMu)
	wakeHear    atomic.Bool // wake hears the frames: its mode is in use
	awakeNow    func() bool // whether she is awake, in place of her engine's status (tests; nil: the engine's)

	kwsStops *kws.Stops   // the stop words heard by sherpa's spotter (dialog.wake.stops.keywords; nil: none)
	sherpa   *kws.Spotter // the spotter her name is heard with (wake.kws), whose model kwsStops shares; nil: none loaded
	// OnPrefs: told her preferences after each change of them is made (SetPrefs: her panel, her voice's "louder"); set
	// before she runs. An application that plays her voice itself, or sets its gain, follows the sound bubble by it.
	OnPrefs   func(config.Prefs)
	switching bool        // a setWake runs (under wakeMu)
	wakeOn    atomic.Bool // her wake word is the person's choice, and it loaded (wake.pref): at the start, or switched since
	// wakeBase: the start's own wake (the config's mode, awake_for, start_asleep), before the person's choice
	wakeBase struct {
		mode        string
		awakeFor    time.Duration
		startAsleep bool
	}
	// earsLocal: asleep, what she hears stays on the machine until her wake word (wake.mode local, its spotter
	// loaded), whether or not it is the person's choice: her screens say "asleep", not "through Google"
	earsLocal atomic.Bool
	narrator  *live.Narrator // her second voice connection: her explanation, read beside her main session
	hush      hushers        // what stops while the person and she talk (OnHush)
	// the noise filter as the person's choice (audio.confirm.pref): its detector loaded, and switched on
	filterAvail, filterOn atomic.Bool
}

// voiceWindow: the conversation her voice keeps beyond its setup, in tokens (live.Voice.Window): its model holds about
// 500 000 (the user, 2026-12-20: "it will not slow down significant"), and the setup's own size is added to it.
const voiceWindow = 128_000

func New(ctx context.Context, cfg *config.Config, log *evlog.Log, tools Tools) (*Dialogue, error) {
	// the key is read for each session: she starts without one (her setup asks for it), and a new one needs no restart
	open := func(ctx context.Context) (*genai.Client, error) { return live.NewClient(ctx, cfg.Expand(cfg.Key)) }
	sys, err := os.ReadFile(cfg.Expand(cfg.Charter))
	if err != nil {
		return nil, err
	}
	n := &Dialogue{Cfg: cfg, Ev: log, prefs: cfg.Prefs, SavePrefs: cfg.SavePrefs}
	var voice *live.Voice
	var text *live.TextMind
	if url, key, models, ok := textMind(cfg); ok { // a mind without a voice (headless: the SITL)
		text = &live.TextMind{URL: url, Model: models[0], Fallbacks: models[1:], KeyFile: cfg.Expand(key), Effort: cfg.Models.MindEffort,
			System: string(sys), Tools: tools.Decls, Funcs: tools.Funcs, Offer: tools.Offer, Reported: cfg.Dialog.Words.Reported, Log: log.Ev}
		n.Mind = text
	} else {
		voice = &live.Voice{Open: open, Model: cfg.Models.Mind, VoiceName: cfg.Prefs.VoiceName, System: string(sys),
			Tools: tools.Decls, Funcs: tools.Funcs, Offer: tools.Offer, Ordered: tools.Ordered, Window: voiceWindow,
			Reported: cfg.Dialog.Words.Reported, Log: log.Ev}
		n.Mind = voice
	}
	if len(cfg.Models.Vocab) > 0 {
		log.Ev("ears_vocab_unused", map[string]any{"vocab": cfg.Models.Vocab}) // models.vocab: no longer sent (config.go)
	}
	n.Ears = &live.Ears{Open: open, Model: cfg.Models.Ears, Vocab: n.nameHints(namesOr(cfg.Dialog.Names)), Languages: languages(cfg.Prefs, cfg),
		Settle: 200 * time.Millisecond, FinalWait: 1500 * time.Millisecond, MaxAge: 8 * time.Minute, Log: log.Ev}
	spk := audio.NewSpeaker(cfg.Audio.Out, 24000)
	spk.Level = cfg.Audio.Level
	spk.OnDuck = func(on bool) {
		if f := n.OnDuck; f != nil {
			f(on)
		}
	}
	if cfg.Prefs.BubbleSlope > 0 {
		spk.SetSlope(cfg.Prefs.BubbleSlope)
	}
	spk.SetOffset(cfg.Prefs.BubbleOffset)
	if cfg.Prefs.Bubble > 0 {
		spk.SetBubble(cfg.Prefs.Bubble)
	}
	n.spk = spk
	knob, ok := dialog.ParseLevel(cfg.Prefs.Narration)
	if !ok {
		return nil, fmt.Errorf("prefs.narration: %q", cfg.Prefs.Narration)
	}
	// the stop words before her wake word: its detector carries them where it can (wakeDetector); their callback
	// reaches the engine only once a word is heard
	n.stops = n.loadStops(cfg, log.Ev)
	sp := n.prefWake(cfg, log.Ev)
	n.kwsStops = n.loadKWSStops(cfg, log.Ev) // after her wake word: on its spotter's model
	n.earsLocal.Store(sp != nil && cfg.Dialog.Wake.Mode == "local")
	n.Engine = dialog.New(dialog.Config{FollowUp: cfg.Dialog.FollowUp, AwakeFor: cfg.Dialog.AwakeFor, HushedAwakeFor: cfg.Dialog.HushedAwakeFor,
		ReplyTimeout: replyTimeout(cfg.Dialog.ReplyTimeout), Fallback: fallbackVoice(cfg.Prefs), Knob: knob, NoteGap: cfg.Dialog.NoteGap, DictationSilence: cfg.Dialog.DictationSilence, ReplySilence: cfg.Dialog.ReplySilence,
		Silent: !cfg.Prefs.Voice, Spoken: voice != nil, StartAsleep: cfg.Dialog.StartAsleep,
		Asking: func() bool { f := n.Asking; return f != nil && f() },
		HeardEcho: func(e audio.Loudest) {
			if l := n.levelsNow(); l != nil {
				l.HeardEcho(e)
			}
		},
		OnlyEcho: func() bool { l := n.levelsNow(); return l != nil && l.OnlyEcho(stopHeardIn) },
		NoAnswer: func(why NoAnswer, called bool, err error) (string, bool) {
			if f := n.NoAnswer; f != nil {
				return f(why, called, err), true
			}
			return "", false
		},
		NoReply: func(called bool) string {
			if f := n.NoReply; f != nil {
				return f(called)
			}
			return ""
		},
		Outlast: cfg.Audio.Hang + 600*time.Millisecond, Unreachable: func(err error) string {
			if f := n.Unreachable; f != nil {
				return f(err)
			}
			return ""
		},
		Wake: cfg.Dialog.Wake.Mode, Spotter: sp, MindLinger: linger(cfg.Dialog.MindLinger),
		Names: cfg.Dialog.Names, Words: cfg.Dialog.Words, StopDone: cfg.Dialog.StopDone}, n.Ears, n.Mind, spk, nil, log.Ev)
	if t := localVoice(cfg.Prefs); t != nil {
		n.Engine.SetLocal(t)
	}
	n.wireHush(n.Engine, log.Ev)
	if voice != nil {
		voice.Out = n.Engine.MindEv
		// her explanation's own connection: her voice's key and name, audio out only (PROTOTYPE s-5621d2ba)
		n.narrator = &live.Narrator{Open: open, Model: cfg.Models.Mind, VoiceName: cfg.Prefs.VoiceName, Log: log.Ev}
		n.Engine.SetNarrator(n.narrator)
	} else {
		text.Out = n.Engine.MindEv
	}
	n.Ears.Out = n.Engine.Heard
	log.Private[FromField] = true
	log.Quiet["interim"], log.Quiet["said"] = true, true // the panel's; the file has heard and reply_done
	go func() {
		for ok := range spk.Done {
			if spk.Level != 0 { // the normaliser's own view of what it played (the live calibration reads it)
				est, target, r := spk.Stats()
				n.Ev.Ev("voice_level", map[string]any{"stream_db": math.Round(est*10) / 10, "target_db": math.Round(target*10) / 10, "radius_m": r})
			}
			n.Engine.SpkDone <- ok
		}
	}()
	n.muted.Store(!cfg.Prefs.Mic)
	return n, nil
}

// fallbackVoice says she can't reach her voice: RHVoice where it is installed (her settings' profile), else none.
func fallbackVoice(p config.Prefs) dialog.TTS {
	if _, err := exec.LookPath("RHVoice-test"); err != nil {
		return nil
	}
	prof := p.RHVoice
	if prof == "" {
		prof = "slt"
	}
	return rhvoice.Voice{Profile: prof}
}

func localVoice(p config.Prefs) dialog.TTS {
	switch p.Local {
	case "rhvoice":
		return rhvoice.Voice{Profile: p.RHVoice}
	case "paradee":
		return paradee.Voice{Name: p.Paradee}
	}
	return nil
}

// FromField: the field of a turn's event that has where its words came from, in degrees (Direction).
const FromField = dialog.FromField

// Run starts the sound and the sessions and runs the dialog until ctx ends.
func (n *Dialogue) Run(ctx context.Context) error {
	if n.Direction != nil {
		n.Engine.SetDirection(n.Direction)
	}
	n.Ears.Start(ctx)
	n.watchReach(ctx)
	if err := n.Mind.Connect(ctx); err != nil {
		// no key yet, or no network: her panel and her setup stay up, and the next turn dials again
		n.cannotReach(err) // at once: her first status says it
		n.Ev.Ev("voice_unreachable", map[string]any{"err": err.Error()})
	}
	a := n.Cfg.Audio
	frames := make(chan audio.Frame, 64)
	local := make(chan audio.Frame, 64)
	n.frames = frames
	go func() { // the room's microphone, unless a remote one (her screen on a phone) is on
		for f := range local {
			if n.remoteMic.Load() {
				continue
			}
			select {
			case frames <- f:
			default:
			}
		}
		n.fmu.Lock()
		n.fclosed = true
		close(frames)
		n.fmu.Unlock()
	}()
	pre := a.PreRoll
	if pre <= 0 {
		pre = 500 * time.Millisecond
	}
	n.capt = &audio.Capture{Device: a.Device, Channels: a.Channels, Speech: a.Speech, Ref: a.Ref}
	if a.Confirm.Model == "" { // a neural detector's state spans every frame, silence too: with one, all are sent
		n.capt.Deaf, n.capt.DeafAfter = n.deaf, audio.DeafFrames(a.Hang, pre)
	}
	n.gateCapture(n.capt)
	if a.EchoCancel != "" {
		ec, err := n.echoSwitch(a.EchoModule, a.EchoCancel)
		if err != nil {
			return err
		}
		defer func() {
			if ec.Loaded() {
				ec.Unload()
			}
		}()
	}
	go func() {
		// the microphone again whenever it goes (the ReSpeaker unplugged, the device busy at a
		// restart): a failure is logged once per kind, retried with a backoff to 30 s
		wait, last := 2*time.Second, ""
		first := wait
		seen := uint64(0) // the host's gate as last acted on (gate.go)
		for ctx.Err() == nil {
			if s := n.room.Load(); s != seen {
				if seen&1 == 0 { // it was open: it has shut since, whether or not it is open again
					n.endRoom(pre + a.Hang)
				}
				seen, wait, last = s, first, ""
				continue
			}
			if seen&1 != 0 {
				select {
				case <-ctx.Done():
				case <-n.roomChanged(seen):
				}
				continue
			}
			t0 := time.Now()
			err := n.capt.Run(local)
			if ctx.Err() != nil {
				break
			}
			if n.room.Load() != seen { // the gate ended it, not a failure
				continue
			}
			msg := "the capture ended"
			if err != nil {
				msg = err.Error()
			}
			if msg != last {
				n.Ev.Ev("capture_error", map[string]any{"err": msg, "retry_s": wait.Seconds()})
				last = msg
			}
			if time.Since(t0) > time.Minute {
				wait, last = 2*time.Second, ""
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			case <-n.roomChanged(seen):
				continue
			}
			if wait *= 2; wait > 30*time.Second {
				wait = 30 * time.Second
			}
		}
		close(local)
	}()
	defer n.capt.Stop()
	margin := a.Barge
	noRef := false
	switch {
	case a.Ref < 0 || margin < 0: // no reference: no telling her echo from a voice by level
		margin, noRef = 0, true
	case margin == 0:
		margin = 12 // scripts/calib: her echo ~22 dB under the reference, a person ~3 dB
	}
	ep := &audio.Endpointer{Mode: a.VADMode, On: 6, Hang: a.Hang, PreRoll: pre, BargeMargin: margin, MinLevel: a.MinLevel, BargeLevel: a.BargeLevel,
		MaxUtt: a.MaxUtt, Muted: func() bool { return n.deaf() }}
	n.mu.Lock() // the host's, if it set them before the microphone opened; else the config's, for SetLevels to change
	if n.levels == nil {
		n.levels = audio.NewLevels(a.MinLevel, margin)
	}
	if noRef { // a margin the host sets later is not taken here: barge-in stays by level (barge_level)
		n.levels.NoMargin()
	}
	ep.Levels = n.levels
	ep.Stale = n.staleFrame
	n.mu.Unlock()
	epIn := frames
	// the wake word hears every frame, utterance or not (not while the mic is off); where the person may switch it on,
	// the tap is there from the start, and hears while it is on (setWake)
	tap := n.stream() != nil || n.wakeAvailable() || n.stops != nil || n.kwsStops != nil
	if tap {
		epIn = make(chan audio.Frame, 64)
		go func(out chan<- audio.Frame) {
			for f := range frames {
				if n.staleFrame(f) {
					continue
				}
				n.tapFrame(f.PCM)
				out <- f
			}
			close(out)
		}(epIn)
	}
	if confirm, gate, done := n.noiseFilter(); confirm != nil { // a neural detector confirms each utterance is a voice
		defer done()
		if tap {
			confirm = orNamed(confirm, func() bool { s := n.stream(); return s != nil && n.wakeHear.Load() && s.Named() })
		}
		ep.Confirm, ep.Gate, ep.Shadow = confirm, gate, a.Confirm.Shadow
	}
	go ep.Run(epIn, n.Engine.Vad)
	n.Ev.Ev("ready", map[string]any{"mind": n.Cfg.Models.Mind, "ears": n.Cfg.Models.Ears, "config": n.Cfg.Path(), "prefs": n.Prefs()})
	n.Engine.Run(ctx)
	return nil
}

// ---- plugin.Host -----------------------------------------------------------------------

func (n *Dialogue) Prefs() config.Prefs { n.mu.Lock(); defer n.mu.Unlock(); return n.prefs }

// SetPrefs applies a change (checked first) and writes it to the config. OnPrefs is told the preferences it made,
// after it, outside her lock.
func (n *Dialogue) SetPrefs(f func(*config.Prefs)) (config.Prefs, error) {
	p, err := n.setPrefs(f)
	if h := n.OnPrefs; err == nil && h != nil {
		h(p)
	}
	return p, err
}

func (n *Dialogue) setPrefs(f func(*config.Prefs)) (config.Prefs, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	old, p := n.prefs, n.prefs
	f(&p)
	knob, ok := dialog.ParseLevel(p.Narration)
	if !ok {
		return old, fmt.Errorf("narration: %q (info, important, urgent, off)", p.Narration)
	}
	if p.Local != "" && p.Local != "rhvoice" && p.Local != "paradee" {
		return old, fmt.Errorf("local: %q (\"\", rhvoice or paradee)", p.Local)
	}
	if p.Local == "paradee" && !paradee.Available() {
		return old, fmt.Errorf("local: no Paradee socket at %s", paradee.DefaultSocket())
	}
	if p.WakeWord && !old.WakeWord && !n.wakeAvailable() {
		return old, fmt.Errorf("wake_word: this device cannot hear her name itself")
	}
	if p.NoiseFilter && !old.NoiseFilter && !n.filterAvail.Load() {
		return old, fmt.Errorf("noise_filter: this device has no voice detector")
	}
	if p.MicFront != "" && p.MicFront != "plain" && p.MicFront != "call" {
		return old, fmt.Errorf("mic_front: %q (\"\" the plain mic while she sleeps, or call: the call's always)", p.MicFront)
	}
	if p.VoiceName != "" && !contains(LiveVoices, p.VoiceName) {
		return old, fmt.Errorf("voice_name: %q", p.VoiceName)
	}
	if p.BubbleSlope != old.BubbleSlope && p.BubbleSlope > 0 {
		n.spk.SetSlope(p.BubbleSlope)
	}
	if p.BubbleOffset != old.BubbleOffset {
		n.spk.SetOffset(p.BubbleOffset)
	}
	if p.Bubble != 0 && (p.Bubble < 0.5 || p.Bubble > n.spk.MaxBubble()+1e-9) {
		return old, fmt.Errorf("bubble: %v m (0.5 to %.1f)", p.Bubble, n.spk.MaxBubble())
	}
	if p.Language != old.Language && p.Language != "" && bcp47(p.Language) == "" {
		return old, fmt.Errorf("language: %q (a BCP-47 tag, en-US)", p.Language)
	}
	if p.WakeWord != old.WakeWord && n.wakeAvailable() { // at once (setWake), not at her next start
		if err := n.setWake(p.WakeWord); err != nil {
			return old, err
		}
	}
	n.prefs = p
	if p.Language != old.Language && n.Ears != nil {
		n.Ears.SetLanguages(languages(p, n.Cfg))
	}
	n.filterOn.Store(p.NoiseFilter)
	if s := n.stream(); s != nil {
		s.SetDump(n.dumpDir(p))
	}
	if p.Bubble != old.Bubble && p.Bubble > 0 {
		n.spk.SetBubble(p.Bubble)
	}
	if p.Mic != old.Mic {
		n.muted.Store(!p.Mic)
		if !p.Mic && n.Ears != nil {
			n.Ears.Close()
		}
		if !p.Mic {
			n.Engine.Ctl <- func(e *dialog.Engine) { e.Dictate(false, "mic") } // the microphone off: nothing to dictate with
		}
	}
	if p.VoiceName != old.VoiceName {
		n.Mind.SetVoiceName(p.VoiceName)
		if n.narrator != nil {
			n.narrator.SetVoiceName(p.VoiceName)
		}
	}
	tts := localVoice(p)
	n.Engine.Ctl <- func(e *dialog.Engine) {
		e.SetSilent((!p.Voice || n.aside.Load()) && !n.spk.Remote()) // a remote listener hears her whatever the room's switch
		e.SetKnob(knob)
		e.SetLocal(tts)
	}
	// her attention follows her microphone when the PERSON switches it (the user, 2026-12-10, for every host): turned
	// off, she sleeps at once (what she was saying or reading has no reason to go on); turned on, she wakes (a touch on
	// her bubble is the call, where no wake word runs: the 32-bit tablet). Her voice's switch only cuts her voice: she
	// stays as she was, and answers in writing (it put her to sleep too since 2026-12-08: withdrawn). Her own closing of
	// the microphone (her floor, a call, quiet hours) does not pass here.
	switch {
	case old.Mic && !p.Mic:
		n.Engine.Ctl <- (*dialog.Engine).Sleep
	case !old.Mic && p.Mic:
		n.Engine.Ctl <- (*dialog.Engine).Wake
	}
	n.Ev.Ev("prefs", map[string]any{"prefs": p})
	if err := n.SavePrefs(p); err != nil {
		n.Ev.Ev("prefs_save_error", map[string]any{"err": err.Error()})
		return p, err
	}
	return p, nil
}

func (n *Dialogue) Status() plugin.Status {
	s := n.Engine.Status()
	ears := "cloud"
	switch {
	case n.deaf() || n.roomShut() && !n.remoteMic.Load():
		ears = ""
	case n.wakeOn.Load() || n.earsLocal.Load():
		ears = "local"
	}
	unreachable, why := "", ""
	if s.Mind { // her voice's session is open: whatever failed before is over
		n.unreachable.Store(nil)
	} else if f := n.unreachable.Load(); f != nil {
		unreachable, why = f.words, f.why
	}
	return plugin.Status{Floor: s.Floor, Awake: s.Awake, Hearing: s.Hearing, Replying: s.Replying,
		Speaking: s.Speaking, Mind: s.Mind, Pending: s.Pending, Heeding: s.Heeding, Ears: ears, Aside: n.aside.Load(),
		Unreachable: unreachable, UnreachableWhy: why, Dictating: s.Dictating, HeardNone: s.HeardNone, Deaf: n.deafWords()}
}

// Deaf: the host says why she does not hear though her microphone is switched on (plugin.Status.Deaf), in its own
// words, for a device where something else decides who may hear its microphone; "": she hears, or it is switched
// off: nothing to say. The words only: what reaches her is the host's (HomeMic, HomeFrame). Her screens are told at
// their next look at her status.
func (n *Dialogue) Deaf(why string) {
	if why = strings.TrimSpace(why); why == "" {
		n.deafWhy.Store(nil)
		return
	}
	n.deafWhy.Store(&why)
}

func (n *Dialogue) deafWords() string {
	if w := n.deafWhy.Load(); w != nil {
		return *w
	}
	return ""
}

// cannotReach: her mind could not be reached just now: her status says so (plugin.Status.Unreachable) in the host's
// words for it (Unreachable), else her own, until her voice's session is open again.
func (n *Dialogue) cannotReach(err error) {
	words := ""
	if f := n.Unreachable; f != nil {
		words = strings.TrimSpace(f(err))
	}
	if words == "" {
		words = dialog.UnreachableWords
	}
	why := ""
	if f := n.UnreachableWhy; f != nil {
		why = strings.TrimSpace(f(err))
	}
	if why != "key" {
		why = ReachWhy(err)
	}
	n.unreachable.Store(&reachFail{words: words, why: why})
}

// reachFail: her words for a failure to reach her mind, and why (plugin.Status.UnreachableWhy)
type reachFail struct{ words, why string }

// ReachWhy (exported for a host's own words for it, as a car's "no internet"): "network" when the failure is the network's before a connection stood: a name not found, an address not
// dialled, a timeout while dialling; "" for anything else (a key refused, a quota, a certificate not valid yet on a
// wrong clock: a car with no internet is told "no internet", a car with a wrong clock is not). The error is typed at
// her start and only words when it comes back in an event (watchReach): both are read.
func ReachWhy(err error) string {
	if err == nil {
		return ""
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "network"
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return "network"
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "x509:") || strings.Contains(s, "certificate") {
		return "" // a certificate (a clock not yet set): not the network's
	}
	for _, w := range []string{"dial tcp", "dial udp", "no such host", "name resolution", "server misbehaving",
		"network is unreachable", "no route to host"} {
		if strings.Contains(s, w) {
			return "network"
		}
	}
	return ""
}

// watchReach: each failure to reach her mind while she runs (a session that would not open, a turn that could not be
// sent) is kept for her status, as the one at her start is.
func (n *Dialogue) watchReach(ctx context.Context) {
	evs, done := n.Ev.Subscribe()
	go func() {
		defer done()
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-evs:
				if !ok {
					return
				}
				if k, _ := e["ev"].(string); k == "voice_unreachable" || k == "mind_error" {
					why, _ := e["err"].(string)
					n.cannotReach(errors.New(why))
				}
			}
		}
	}()
}

func (n *Dialogue) Subscribe() (<-chan map[string]any, func()) { return n.Ev.Subscribe() }

// SubscribePrivate is Subscribe with what is in no log: a turn's FromField.
func (n *Dialogue) SubscribePrivate() (<-chan map[string]any, func()) { return n.Ev.SubscribePrivate() }

// SetPanel: the web plugin's routes, given as it starts (plugin.Paneled).
func (n *Dialogue) SetPanel(h http.Handler) { n.panel.Store(&h) }

// PanelCall asks the panel inside this process what a page asks it over HTTP: method and path as the page sends them
// (the path with its query), body its JSON (nil: none). It answers the status and the body the panel's own handler
// gave: the same routes and the same JSON as over HTTP, with no socket and none of a wire's checks (the host is no
// caller from outside: which paths it passes on for others is the host's to decide). A route that streams
// (/api/events, /api/audio) does not return before ctx ends: follow Subscribe instead. An error: the panel has not
// started (StartPlugins), or the web plugin is not on.
func (n *Dialogue) PanelCall(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	h := n.panel.Load()
	if h == nil {
		return 0, nil, errors.New("the panel has not started")
	}
	rd := io.Reader(http.NoBody)
	if body != nil {
		rd = bytes.NewReader(body)
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://host"+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := &panelAnswer{header: http.Header{}}
	(*h).ServeHTTP(rec, r)
	if rec.code == 0 {
		rec.code = http.StatusOK
	}
	return rec.code, rec.buf.Bytes(), nil
}

// panelAnswer: what the panel's handler wrote for a PanelCall.
type panelAnswer struct {
	header http.Header
	code   int
	buf    bytes.Buffer
}

func (r *panelAnswer) Header() http.Header { return r.header }
func (r *panelAnswer) WriteHeader(c int) {
	if r.code == 0 {
		r.code = c
	}
}
func (r *panelAnswer) Write(b []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.buf.Write(b)
}

func (n *Dialogue) Log(kind string, f map[string]any) { n.Ev.Ev(kind, f) }

func (n *Dialogue) Do(action, arg string) error {
	e := n.Engine
	switch action {
	case "talk":
		e.Do((*dialog.Engine).Talk)
	case "wake":
		e.Do((*dialog.Engine).Wake)
	case "beckon": // someone beckoned her without a word (a wave at her camera): her name, as if said alone
		e.Do((*dialog.Engine).Beckon)
	case "sleep":
		e.Do((*dialog.Engine).Sleep)
	case "new_conversation": // nothing said before is resumed (sleep keeps it): her mind's history dropped, the next
		// turn opens a session anew (voice_connected resumed:false); a tester's run starts clean with it
		m, ok := n.Mind.(interface{ Forget() })
		if !ok {
			return fmt.Errorf("new_conversation: this mind keeps no conversation to forget")
		}
		m.Forget()
		n.Ev.Ev("conversation_reset", map[string]any{})
	case "stop":
		e.Do((*dialog.Engine).Stop)
	case "program": // program audio plays (a video with its sound, the radio) or not: her name for every turn
		if arg == "" {
			return fmt.Errorf("program: on or off")
		}
		on, err := onOff(arg, false)
		if err != nil {
			return err
		}
		e.Do(func(e *dialog.Engine) { e.Program(on) })
	case "dictate": // whose the hearing is (dialog/dictation.go): "on": a field's of a screen: what is heard is text for
		// it, told as "dictated" {seq, text, final}, and not a word to her; "none": nobody's (a field with a secret):
		// nothing heard leaves the microphone, for dialog.NobodyHold unless asked again; "off": hers again. Each
		// change is told as "dictation" {on, to, why}
		var to dialog.Hearer
		switch arg {
		case "on":
			to = dialog.HearField
		case "none":
			to = dialog.HearNobody
		case "off":
			to = dialog.HearHer
		default:
			return fmt.Errorf("dictate %q: on, off or none", arg)
		}
		if to == dialog.HearField && n.Ears == nil {
			return fmt.Errorf("dictate: nothing hears on this device")
		}
		if to == dialog.HearField && n.deaf() {
			return fmt.Errorf("dictate: nobody hears now: the microphone is off")
		}
		e.Do(func(e *dialog.Engine) { e.Hear(to, "asked") })
	case "aside": // another window of hers in front, or this one again (not saved: her preferences unchanged)
		if rest, ok := strings.CutPrefix(arg, "for:"); ok { // aside for a while: told again before its end, longer
			d, err := time.ParseDuration(rest)
			if err != nil || d <= 0 || d > 10*time.Minute {
				return fmt.Errorf("aside %q: for:DURATION, at most 10m", arg)
			}
			n.asideUntil(d)
			return nil
		}
		on, err := onOff(arg, n.aside.Load())
		if err != nil {
			return err
		}
		n.asideUntil(0)
		n.setAside(on)
	case "mic", "voice":
		on, err := onOff(arg, action == "mic" && n.Prefs().Mic || action == "voice" && n.Prefs().Voice)
		if err != nil {
			return err
		}
		_, err = n.SetPrefs(func(p *config.Prefs) {
			if action == "mic" {
				p.Mic = on
			} else {
				p.Voice = on
			}
		})
		return err
	case "louder", "quieter": // the one sound knob a step, and her last words again at the new level; arg "ask": her question
		step := 1
		if action == "quieter" {
			step = -1
		}
		if err := n.Knob(step); err != nil {
			return err
		}
		n.sample(arg)
	case "sample": // her last words again, at the bubble's level; nothing said yet (a restart), or arg "ask": her question
		if arg != "ask" && n.Engine.Status().Speaking {
			return fmt.Errorf("sample: she is speaking")
		}
		n.sample(arg)
	case "bubble_here": // the distance calibration: arg the person's distance in metres
		d, err := strconv.ParseFloat(strings.TrimSpace(arg), 64)
		if err != nil {
			return fmt.Errorf("bubble_here: %q (metres)", arg)
		}
		return n.Here(d)
	case "bubble_reset":
		_, err := n.SetPrefs(func(p *config.Prefs) { p.BubblePoints, p.BubbleSlope, p.BubbleOffset, p.Bubble = nil, 0, 0, 1 })
		return err
	case "ui": // the screen's mode (nina: her own; ha: Home Assistant's full interface), to the pages
		n.Log("ui", map[string]any{"mode": arg})
	case "type":
		e.Do(func(e *dialog.Engine) { e.TypeLine(arg) })
	case "shown": // a screen drew her reply (arg: its words) where the person reads it: delivered on their channel, as
		// her voice's playing it is (the engine's "delivered"); a host's open question waits for its reply to arrive
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("shown: the reply's words")
		}
		n.Log("delivered", map[string]any{"said": strings.TrimSpace(arg), "by": "screen"})
	case "say": // her explanation (the narrate tool's): read by her second connection, beside her main session
		e.Do(func(e *dialog.Engine) { e.Narrate(arg) })
	case "note":
		lv, text, _ := strings.Cut(arg, " ")
		note, ok := dialog.ParseNote(lv)
		if !ok || note.Level == dialog.Off || text == "" {
			return fmt.Errorf("note: \"LEVEL text\", LEVEL info, important or urgent (+asleep: said while she sleeps; +ask: a question to the person, never narration)")
		}
		note.Text = text
		e.Do(func(e *dialog.Engine) { e.Note(note) })
	default:
		if n.OnAction != nil { // the application's own actions (Nina's settings: name, persona, temperament)
			if ok, err := n.OnAction(action, arg); ok {
				return err
			}
		}
		return fmt.Errorf("no action %q", action)
	}
	return nil
}

// onOff: "on"/"off" sets, "" toggles cur.
func onOff(arg string, cur bool) (bool, error) {
	switch arg {
	case "":
		return !cur, nil
	case "on", "true", "1":
		return true, nil
	case "off", "false", "0":
		return false, nil
	}
	return false, fmt.Errorf("%q: on or off", arg)
}

func (n *Dialogue) Choices() map[string][]string {
	rh := []string{}
	if ds, err := os.ReadDir("/usr/share/RHVoice/voices"); err == nil {
		for _, d := range ds {
			rh = append(rh, d.Name())
		}
	}
	sort.Strings(rh)
	return map[string][]string{
		"voice_name": append([]string{""}, LiveVoices...),
		"local":      {"", "rhvoice", "paradee"},
		"paradee":    paradee.Voices,
		"rhvoice":    rh,
		"narration":  {"off", "urgent", "important", "info"},
		"wake_word":  n.wakeChoice(),
		// the noise filter: offered where its detector loaded (audio.confirm.pref), switched at once
		"noise_filter": n.filterChoice(),
	}
}

// orNamed: the noise filter's confirm, or her name. A short "Nina" can be no voice to the neural detector while the wake
// word has already heard it; held back as noise, the name was lost and the person had to call again (the user,
// 2026-12-01). The detector is fed every frame either way: its state spans them.
func orNamed(confirm func([]byte) bool, named func() bool) func([]byte) bool {
	return func(pcm []byte) bool {
		voice := confirm(pcm)
		return voice || named()
	}
}

// noiseFilter is the endpointer's confirm from audio.confirm (internal/vad; nil: none, WebRTC's detector alone) and
// its release. With confirm.pref it is the person's choice (prefs.noise_filter), switched at once by the gate: off, the
// detector still judges (her name's check trusts its "a voice"), and each utterance starts as WebRTC's opens it.
func (n *Dialogue) noiseFilter() (confirm func([]byte) bool, gate func() bool, done func()) {
	c := n.Cfg.Audio.Confirm
	if c.Model == "" {
		return nil, nil, nil
	}
	nv, err := vad.New(vad.Config{Kind: c.Kind, Model: n.Cfg.Expand(c.Model), Threshold: c.Threshold, MinSpeech: c.MinSpeech})
	if err != nil {
		n.Ev.Ev("vad_confirm_error", map[string]any{"err": err.Error()})
		return nil, nil, nil
	}
	confirm = nv.Frame
	if c.Pref {
		n.filterOn.Store(n.Prefs().NoiseFilter)
		n.filterAvail.Store(true)
		gate = n.filterOn.Load
	}
	n.Ev.Ev("vad_confirm", map[string]any{"model": c.Model, "kind": c.Kind, "threshold": c.Threshold, "shadow": c.Shadow,
		"pref": c.Pref, "on": !c.Pref || n.filterOn.Load()})
	return confirm, gate, nv.Close
}

// filterChoice: nil when this device has no voice detector for the noise filter (no choice offered).
func (n *Dialogue) filterChoice() []string {
	if !n.filterAvail.Load() {
		return nil
	}
	return []string{"off", "on"}
}

// wakeChoice: nil when this device cannot hear her name itself (no choice offered); else whether this start
// listens for it ("on") or not ("off"): her settings say "restart" when it differs from the preference.
func (n *Dialogue) wakeChoice() []string {
	if n.wakeOn.Load() {
		return []string{"on"}
	}
	if !n.wakeAvailable() {
		return nil
	}
	return []string{"off"}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// DefaultConfigPath is ~/.config/fsttm-live/config.yaml.
func DefaultConfigPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config", "fsttm-live", "config.yaml")
}

// Context is silent context for the voice session: she knows it and says nothing; a newer line
// with the same key replaces the older.
func (n *Dialogue) Context(key, line string) { n.Mind.ContextKey(key, line) }

// SetGain sets her voice's loudness (1: as recorded), e.g. from the person's distance.
func (n *Dialogue) SetGain(g float64) { n.spk.SetGain(g) }

// SetLevels: the floor (dBFS; 0 off) and the barge-in margin (dB of the reference, where there is one; 0 none) from
// the next utterance on, as the host knows its microphone now (an array's own processing set or not). Called before Run, they
// are the first utterance's too; never called, the config's stay, as ever. Safe from any goroutine.
func (n *Dialogue) SetLevels(floor, margin float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.levels == nil {
		n.levels = audio.NewLevels(floor, margin)
		return
	}
	n.levels.Set(floor, margin)
}

// SetReach is the person's distance in metres (the radar): with a calibrated level (audio.level)
// her voice is aimed at them, within the bubble (prefs.bubble).
func (n *Dialogue) SetReach(m float64) { n.spk.SetReach(m) }

// Loudness is the level her speech is aimed at now, dBFS RMS on the speakers' feed (the
// calibrated level at the radius: the person within the bubble); 0 uncalibrated.
func (n *Dialogue) Loudness() float64 {
	if n.spk.Level == 0 {
		return 0
	}
	l := n.spk.Level + n.spk.Gain(n.spk.Radius())
	if n.spk.Ducked() { // a person over her: she is lower, and the music under her with her (live, 2026-11-25:
		// the radio stayed 3-4 dB over her ducked voice)
		l += 20 * math.Log10(audio.DuckGain)
	}
	return l
}

// Volume is her voice's level at the knob (the bubble's edge), dBFS RMS on the speakers' feed;
// 0 uncalibrated. The music follows it (the one knob).
func (n *Dialogue) Volume() float64 {
	if n.spk.Level == 0 {
		return 0
	}
	b := n.Prefs().Bubble
	if b <= 0 {
		b = 1
	}
	return n.spk.Level + n.spk.Gain(b)
}

// Knob moves the one sound knob a step (+1 louder, -1 quieter: the bubble times or over the
// square root of 2, 3 dB), within 0.5 to MaxBubble metres; her voice and the music follow.
func (n *Dialogue) Knob(step int) error {
	_, err := n.SetPrefs(func(p *config.Prefs) {
		b := p.Bubble
		if b <= 0 {
			b = 1
		}
		b *= math.Pow(math.Sqrt2, float64(step))
		p.Bubble = math.Round(math.Max(0.5, math.Min(n.spk.MaxBubble(), b))*100) / 100
	})
	return err
}

// Here is the distance calibration's point: at d metres the knob now is comfortable. The slope
// (dB per doubling) is fitted to all the points through the minimum (1 m, 0 dB), and the bubble
// set to d: the room's space is hers to that distance.
func (n *Dialogue) Here(d float64) error {
	if d < 0.5 || d > 12 {
		return fmt.Errorf("bubble_here: %v m (0.5 to 12)", d)
	}
	g := n.spk.Gain(n.spk.Radius())
	if b := n.Prefs().Bubble; b > 0 {
		g = n.spk.Gain(b)
	}
	_, err := n.SetPrefs(func(p *config.Prefs) {
		p.BubblePoints = append(append([][2]float64{}, p.BubblePoints...), [2]float64{d, math.Round(g*10) / 10})
		p.BubbleSlope, p.BubbleOffset = FitBubble(p.BubblePoints, firstNonZero(p.BubbleSlope, 6))
		max := math.Pow(2, (audio.MaxGain-p.BubbleOffset)/p.BubbleSlope)
		p.Bubble = math.Round(math.Max(0.5, math.Min(d, max))*100) / 100
	})
	n.Log("bubble", map[string]any{"here": d, "gain_db": g, "prefs": n.Prefs()})
	return err
}

// FitBubble fits the distance calibration to its points [metres, dB over the minimum]: the slope (dB
// a doubling, 2 to 9) and the offset (dB at 1 m), so that each point's loudness is kept at its distance.
// Points spread over less than a doubling (one, or all at about one distance) keep the slope given and
// set the offset alone: the last point's loudness exactly.
func FitBubble(pts [][2]float64, slope float64) (float64, float64) {
	if len(pts) == 0 {
		return slope, 0
	}
	var sx, sy float64
	for _, q := range pts {
		sx += math.Log2(q[0])
		sy += q[1]
	}
	n := float64(len(pts))
	mx, my := sx/n, sy/n
	var sxx, sxy float64
	for _, q := range pts {
		x := math.Log2(q[0]) - mx
		sxx += x * x
		sxy += x * (q[1] - my)
	}
	r1 := func(v float64) float64 { return math.Round(v*10) / 10 }
	if n >= 2 && sxx/n >= 0.25 {
		slope = math.Max(2, math.Min(9, sxy/sxx))
		return r1(slope), r1(math.Max(-audio.MaxGain, math.Min(audio.MaxGain, my-slope*mx)))
	}
	last := pts[len(pts)-1]
	return r1(slope), r1(math.Max(-audio.MaxGain, math.Min(audio.MaxGain, last[1]-slope*math.Log2(last[0]))))
}

func firstNonZero(a, b float64) float64 {
	if a != 0 {
		return a
	}
	return b
}

// RemoteMic: a remote microphone (her screen on a phone: the user, 2026-11-25, talk from the phone while the room's is
// off, or from the room) is what she hears while on; off: the room's microphone again (as its switch says).
// It switches the microphone only (the maintainer, 2026-12-05: "mic on/off cleaned my request", "it's also impacting
// the state"): she is not woken or put to sleep by it, and nothing heard is dropped. Turned off, what it sent last
// is ended as a pause would end it (MicOffTail of silence), so a request already heard, or still being said, goes on
// to her as heard so far.
func (n *Dialogue) RemoteMic(on bool) {
	if n.termMic.Load() == on {
		return
	}
	if !on {
		n.endRemote()
	}
	n.termMic.Store(on)
	n.remoteMic.Store(on || n.homeMic.Load())
	n.Ev.Ev("remote", map[string]any{"mic": on})
}

// HomeMic: the device's own microphone, which reaches her through its application (a phone app's: HomeFrame), is on
// or off. It is the room's microphone of such a device: what she hears whenever no terminal holding her floor has its
// own on (a terminal that leaves gives her back to it: the emulator, 2026-12-19, a lab terminal closed left the phone
// deaf and mute until the app started again). The switch only, as RemoteMic.
func (n *Dialogue) HomeMic(on bool) {
	if n.homeMic.Load() == on {
		return
	}
	if !on && !n.termMic.Load() {
		n.endRemote()
	}
	n.homeMic.Store(on)
	n.remoteMic.Store(on || n.termMic.Load())
	n.Ev.Ev("home", map[string]any{"mic": on})
}

// MicOffTail: the silence that ends the remote microphone's last utterance when it is switched off (longer than the
// endpointer's hang).
var MicOffTail = 1500 * time.Millisecond

// endRemote: the remote microphone's last part frame and MicOffTail of silence, given to the endpointer while it is
// still the one heard (each frame waited for a moment: the tail is not dropped as a full queue's frames are).
func (n *Dialogue) endRemote() {
	const fb = audio.FrameLen * 2
	n.fmu.Lock()
	defer n.fmu.Unlock()
	pcm := make([]byte, len(n.rbuf)+int(MicOffTail/(20*time.Millisecond))*fb)
	copy(pcm, n.rbuf)
	n.rbuf = nil
	if n.fclosed || n.frames == nil {
		return
	}
	for len(pcm) >= fb {
		f := audio.Frame{PCM: pcm[:fb:fb]}
		pcm = pcm[fb:]
		select {
		case n.frames <- f:
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

// RemoteFrame is the remote microphone's sound (a terminal's): s16le mono 16 kHz, any length.
func (n *Dialogue) RemoteFrame(pcm []byte) {
	if !n.termMic.Load() {
		return
	}
	n.hear(pcm)
}

// HomeFrame is the device's own microphone's sound (HomeMic), heard while no terminal's microphone has her ear: never
// mixed with a terminal's.
func (n *Dialogue) HomeFrame(pcm []byte) {
	if !n.homeMic.Load() || n.termMic.Load() {
		return
	}
	n.hear(pcm)
}

// hear: a remote microphone's sound into her frames, 20 ms at a time.
func (n *Dialogue) hear(pcm []byte) {
	n.fmu.Lock()
	defer n.fmu.Unlock()
	if n.fclosed || n.frames == nil {
		return
	}
	n.rbuf = append(n.rbuf, pcm...)
	const fb = audio.FrameLen * 2
	for len(n.rbuf) >= fb {
		f := audio.Frame{PCM: append([]byte(nil), n.rbuf[:fb]...)}
		n.rbuf = n.rbuf[fb:]
		select {
		case n.frames <- f:
		default:
		}
	}
}

// RemoteVoice sends her voice to a remote listener (sink: 24 kHz s16le chunks; nil a cut) instead
// of the room's speakers, from her next reply on; nil: the speakers again. While a listener has
// it, she speaks even with the room's voice switched off.
func (n *Dialogue) RemoteVoice(sink func([]byte)) {
	n.mu.Lock()
	n.termVoice = sink != nil
	var over func()
	if sink == nil {
		sink, over = n.homeSink, n.homeOver // the device's own speaker again, where its application has one
	}
	n.mu.Unlock()
	n.spk.SetRemoteOver(over)
	n.voiceTo(sink)
}

// HomeVoice: her voice to the device's own speaker through its application (a phone app's), whenever no terminal has
// it: the room's speakers of such a device (nil: none). See HomeMic.
func (n *Dialogue) HomeVoice(sink func([]byte)) {
	n.mu.Lock()
	n.homeSink = sink
	term := n.termVoice
	n.mu.Unlock()
	if !term {
		n.voiceTo(sink) // who is told of a reply's end is with her speaker already (HomeVoiceOver, RemoteVoice)
	}
}

// HomeVoiceOver: the device's application is told (over) when the last piece of a reply of hers has gone to its
// speaker (HomeVoice's sink), the silence that ends it included: nothing of that reply follows, so the application
// knows the reply's end without guessing it from a pause. Not told of a reply that is cut (the sink's nil says that),
// nor of one that a terminal hears. nil: nobody is told.
func (n *Dialogue) HomeVoiceOver(over func()) {
	n.mu.Lock()
	n.homeOver = over
	term := n.termVoice
	n.mu.Unlock()
	if !term {
		n.spk.SetRemoteOver(over)
	}
}

// HomeMissedStart: the device's application says that what its microphone hears now began before it could hear (it
// was shut, and opened in the middle of a sound). The person's turn that this sound becomes, if it becomes one,
// carries "missed_start" in its event (dialog.Engine.MissedStart). See HomeMic.
func (n *Dialogue) HomeMissedStart() {
	n.Engine.Ctl <- func(e *dialog.Engine) { e.MissedStart() }
}

// deaf: this machine's microphone not heard (switched off, or aside), and no remote screen's microphone in its place.
func (n *Dialogue) deaf() bool { return (n.muted.Load() || n.aside.Load()) && !n.remoteMic.Load() }

// asideUntil: aside for d, then back by herself unless told again (d 0: no end kept; on and off are for good)
func (n *Dialogue) asideUntil(d time.Duration) {
	n.asideMu.Lock()
	defer n.asideMu.Unlock()
	if n.asideFor != nil {
		n.asideFor.Stop()
		n.asideFor = nil
	}
	if d == 0 {
		return
	}
	n.setAside(true)
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		n.asideMu.Lock()
		mine := n.asideFor == t
		if mine {
			n.asideFor = nil
		}
		n.asideMu.Unlock()
		if mine {
			n.setAside(false)
		}
	})
	n.asideFor = t
}

// setAside: aside or not; going aside, what she was hearing is let go (as the microphone switched off) and her voice
// is silent here; back, her voice as her preference says.
func (n *Dialogue) setAside(on bool) {
	if n.aside.Swap(on) == on {
		return
	}
	if on && n.Ears != nil && !n.remoteMic.Load() {
		n.Ears.Close()
	}
	silent := (!n.Prefs().Voice || on) && !n.spk.Remote()
	n.Engine.Ctl <- func(e *dialog.Engine) {
		e.SetSilent(silent)
		if on {
			e.Dictate(false, "aside") // nothing is heard here now: no field is dictated to
		}
	}
	n.Ev.Ev("aside", map[string]any{"on": on})
}

func (n *Dialogue) voiceTo(sink func([]byte)) {
	if (sink != nil) == n.spk.Remote() {
		n.spk.SetRemote(sink) // a new listener in its place
		return
	}
	n.spk.SetRemote(sink)
	silent := (!n.Prefs().Voice || n.aside.Load()) && sink == nil
	n.Engine.Ctl <- func(e *dialog.Engine) { e.SetSilent(silent) }
	n.Ev.Ev("remote", map[string]any{"voice": sink != nil})
}

// Calibrated: her loudness is the calibrated level's (audio.level), the bubble and the reach.
func (n *Dialogue) Calibrated() bool { return n.spk.Level != 0 }

// Note is a NOTE to the floor at a level (info, important, urgent; with +asleep, said while she sleeps; with +ask, a
// question to the person, which the narration knob never holds): said when the floor is free and the knob lets it
// through; filtered, it becomes context.
func (n *Dialogue) Note(level, text string) error {
	note, ok := dialog.ParseNote(level)
	if !ok || note.Level == dialog.Off || text == "" {
		return fmt.Errorf("note: level info, important or urgent (+asleep, +ask), and a text")
	}
	note.Text = text
	n.Engine.Notes <- note
	return nil
}

// A note's turn says what it is in fields of its event, never for a host to read from its words: "note": true, "level"
// (its urgency), "kind" ("ask" or "tell") and "keys" (NoteKey's, of the notes said in it).
//
// NoteKey is Note with the host's handle on it: Withdraw(key) takes it back while it waits, or would be retried, and
// as the silent line it became when filtered (a question the person answered another way: never said or known after).
func (n *Dialogue) NoteKey(key, level, text string) error {
	note, ok := dialog.ParseNote(level)
	if !ok || note.Level == dialog.Off || text == "" {
		return fmt.Errorf("note: level info, important or urgent (+asleep, +ask), and a text")
	}
	note.Text, note.Key = text, key
	n.Engine.Notes <- note
	return nil
}

// Withdraw takes back the notes given with key (NoteKey), in the dialog's goroutine.
func (n *Dialogue) Withdraw(key string) {
	n.Engine.Ctl <- func(e *dialog.Engine) { e.Withdraw(key) }
}

// sampleLine: what she says for the bubble's replay when she has said nothing yet
const sampleLine = "This is how loud I am from here. Is it comfortable?"

// sample lets the person hear the bubble's level: her last words again, or with "ask", and when there are none, sampleLine.
// The line is read to its end (Engine.Read): it is what they are to listen to.
func (n *Dialogue) sample(arg string) {
	if arg != "ask" && (n.Engine.Status().Speaking || n.spk.Sample()) {
		return // what she is saying is heard at the new level itself
	}
	n.Engine.Do(func(e *dialog.Engine) { e.Read(sampleLine) })
}

// linger: how long her session stays open asleep (10 min unless set).
func linger(d time.Duration) time.Duration {
	if d <= 0 {
		return 10 * time.Minute
	}
	return d
}

// prefWake is the spotter for this start: the config's wake, or, when the wake word is the person's choice
// (wake.pref) and they chose it, that mode with its spotter, asleep at the start and after wake.asleep_after;
// a spotter that does not load leaves the config's mode (her name is the transcriber's, she listens as before).
// It changes cfg's dialog (wake.mode, start_asleep, awake_for) in memory, for this start only: SavePrefs writes
// only the prefs block; a save of the whole config would have to write the file's own values, not these.
func (n *Dialogue) prefWake(cfg *config.Config, ev func(string, map[string]any)) dialog.Spotter {
	w := &cfg.Dialog.Wake
	n.wakeBase.mode, n.wakeBase.awakeFor, n.wakeBase.startAsleep = w.Mode, cfg.Dialog.AwakeFor, cfg.Dialog.StartAsleep
	if w.Pref == "" || !cfg.Prefs.WakeWord {
		return n.spotter(cfg, ev)
	}
	mode := w.Mode
	w.Mode = w.Pref
	sp := n.spotter(cfg, ev)
	if sp == nil {
		w.Mode = mode
		return n.spotter(cfg, ev)
	}
	n.wakeOn.Store(true)
	cfg.Dialog.StartAsleep = true
	if w.AsleepAfter > 0 {
		cfg.Dialog.AwakeFor = w.AsleepAfter
	}
	return sp
}

// loadStops: the interrupter set (dialog.wake.stops) over the wake word's shared models, whatever the wake word's
// switch; nil when there is none, or it does not load (said: her stop is then the transcript's alone).
func (n *Dialogue) loadStops(cfg *config.Config, ev func(string, map[string]any)) *oww.Stops {
	w := cfg.Dialog.Wake
	if w.Engine != "oww" || (len(w.Stops.Words) == 0 && !w.Stops.Name) || !oww.Available() {
		return nil // none, or no ONNX runtime on this device (a 32-bit tablet's lean build): the transcript's alone
	}
	var models, says []string
	for _, x := range w.Stops.Words {
		models, says = append(models, cfg.Expand(x.Model)), append(says, x.Say)
	}
	n.stopWords = append([]string(nil), models...)
	n.stopName = w.Stops.Name && w.Word != ""
	if w.Stops.Name && w.Word != "" {
		models, says = append(models, cfg.Expand(w.Word)), append(says, "") // "": her name (the engine's)
	}
	d, err := oww.NewWords(cfg.Expand(w.Model), models)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stops: did not load (%v): a stop over her voice is the transcript's alone\n", err)
		ev("stops_error", map[string]any{"err": err.Error()})
		return nil
	}
	th := w.Stops.Threshold
	if th <= 0 {
		th = 0.5
	}
	labels := make([]string, len(models))
	for i, m := range models {
		labels[i] = strings.TrimSuffix(filepath.Base(m), ".onnx")
	}
	say := map[string]string{}
	for i, l := range labels {
		say[l] = says[i]
	}
	ev("stops_ready", map[string]any{"words": labels, "threshold": th})
	st := oww.NewStops(d, labels, th, func(label string, score float32) {
		ev("stop_heard", map[string]any{"word": label, "score": score})
		s := say[label]
		n.Engine.Ctl <- func(e *dialog.Engine) { e.StopWord(s) }
	})
	st.Peak = func(labels []string, peaks []float32, frames, dropped int) {
		m := map[string]any{"frames": frames, "dropped": dropped, "riding": n.stopsRide.Load()}
		for i, l := range labels {
			if i < len(peaks) {
				m[l] = math.Round(float64(peaks[i])*1000) / 1000
			}
		}
		ev("stops_peak", m)
	}
	return st
}

// wakeDetector: her wake word's detector for word, carrying the stop words too where there are any (their scores
// given to the stop set: rideStops); a detector of the word alone if they do not load with it.
func (n *Dialogue) wakeDetector(model, word string) (*oww.Detector, bool, error) {
	if n.stops != nil && len(n.stopWords) > 0 {
		d, err := oww.NewWords(model, append([]string{word}, n.stopWords...))
		if err == nil {
			return d, true, nil
		}
		fmt.Fprintf(os.Stderr, "wake: the stop words did not load with her name (%v): their own detector\n", err)
	}
	d, err := oww.New(model, word)
	return d, false, err
}

// rideStops: one frame's scores of her wake word's detector (her name's, then the stop words') to the stop set, in its
// words' order, while her voice plays or is paused.
func (n *Dialogue) rideStops(scores []float32) {
	if !n.stopsHear() {
		return
	}
	n.stops.Ride(stopOrder(scores, len(n.stopWords), n.stopName))
}

// stopsHear: the stop set takes scores now: there is one, and her voice plays or is paused (as its own detector hears
// only then). Her wake word's detector scores the stop words only then (SetRide's when): their classifiers, whose
// scores were let go while she was silent (asleep or awake), are not run then.
func (n *Dialogue) stopsHear() bool { return n.stops != nil && n.voicing() }

// stopOrder: a detector's scores (her name's first, then k stop words') in the stop set's order (the stop words', then
// her name's when it is one of them).
func stopOrder(scores []float32, k int, name bool) []float32 {
	if len(scores) < 1+k {
		return nil
	}
	out := append([]float32(nil), scores[1:1+k]...)
	if name {
		out = append(out, scores[0])
	}
	return out
}

// tapFrame: one frame of her microphone to her wake word's stream and her stop words, as each wants it now.
func (n *Dialogue) tapFrame(pcm []byte) {
	hearing := !n.deaf()
	if s := n.stream(); s != nil && n.wakeHear.Load() && hearing && n.wakeWanted() {
		s.Hear(pcm)
	}
	// the stop words: her wake word's detector's scores while it hears (rideStops), else their own detector's, while
	// her voice plays or is paused (one detector at a time)
	if n.stops != nil && hearing && n.voicing() && !(n.wakeHear.Load() && n.stopsRide.Load() && n.stream() != nil) {
		n.stops.Hear(pcm)
	}
	// the spotter's stop words: every frame while her voice plays or is paused (it never waits: a frame it is behind
	// for is dropped, counted in stops_peak)
	if n.kwsStops != nil && hearing && n.voicing() {
		n.kwsStops.Hear(pcm)
	}
}

// loadKWSStops: the stop words heard by sherpa's spotter (dialog.wake.stops.keywords), on the model her name is heard
// with; nil when none is asked for (as before), or there is no spotter, or they do not load (said: the stop words she
// has otherwise stay hers).
func (n *Dialogue) loadKWSStops(cfg *config.Config, ev func(string, map[string]any)) *kws.Stops {
	st := cfg.Dialog.Wake.Stops
	if st.Keywords == "" {
		return nil
	}
	file := cfg.Expand(st.Keywords)
	s, err := kws.NewStops(n.sherpa, file, func(label string) {
		ev("stop_heard", map[string]any{"word": label, "engine": "kws"})
		say := labelSay(label, st.Say)
		n.Engine.Ctl <- func(e *dialog.Engine) { e.StopWord(say) }
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "stops: the spotter's did not load (%v): a stop over her voice is the level's and the transcript's\n", err)
		ev("stops_error", map[string]any{"err": err.Error(), "engine": "kws"})
		return nil
	}
	s.Peak = func(frames, dropped, heard int) {
		ev("stops_peak", map[string]any{"engine": "kws", "frames": frames, "dropped": dropped, "heard": heard})
	}
	ev("stops_ready", map[string]any{"engine": "kws", "keywords": filepath.Base(file)})
	return s
}

// labelSay: the turn a spotter's stop label means: the config's, else its words ("HOLD_ON": "Hold on.").
func labelSay(label string, say map[string]string) string {
	if s, ok := say[label]; ok {
		return s
	}
	w := strings.ToLower(strings.ReplaceAll(label, "_", " "))
	if w == "" {
		return ""
	}
	return strings.ToUpper(w[:1]) + w[1:] + "."
}

// asleep: she is not awake (her engine's word). Her wake word's own classifier runs only then (the owner, 2026-12-28:
// "wake word stays off while she's awake"; the user, 2026-12-27: "when she is awake, we don't need wake up word").
func (n *Dialogue) asleep() bool {
	if n.awakeNow != nil { // a test's
		return !n.awakeNow()
	}
	return n.Engine == nil || !n.Engine.Status().Awake
}

// wakeWanted: her wake word's stream is fed now: she is asleep (her name), or her voice plays and the stop words ride
// on its detector (stopsHear). Awake and silent, nothing of it runs: no mel spectrogram, no embedding, no classifier.
func (n *Dialogue) wakeWanted() bool { return n.asleep() || n.stopsRide.Load() && n.stopsHear() }

// voicing: her voice is playing or paused (a reply is under way on the speaker).
func (n *Dialogue) voicing() bool {
	_, written := n.spk.Position()
	return written > 0
}

// stream: her openWakeWord stream (nil: none loaded).
// dumpDir: where her wake word's sound is kept around each utterance (prefs.mic_dump, a debug switch), "" not kept.
func (n *Dialogue) dumpDir(p config.Prefs) string {
	if !p.MicDump {
		return ""
	}
	return n.Cfg.Expand("~/debug/mic")
}

func (n *Dialogue) stream() *oww.Stream {
	n.wakeMu.Lock()
	defer n.wakeMu.Unlock()
	return n.wake
}

// setWake: her wake word switched on or off by the person, at once (the controller, 2026-12-16: a switch turned on
// that then reads off is a bug to them; it took effect at her next start). On: wake.pref's mode and its spotter,
// asleep until her name, asleep again after wake.asleep_after, as prefWake at a start; off: the start's own mode
// and spotter (the cloud's: none), awake_for, and awake unless the start's config has her start asleep. The
// config's dialog changes in memory only, as prefWake's.
func (n *Dialogue) setWake(on bool) error {
	n.wakeMu.Lock() // one switch at a time (stream and spotter take the lock themselves: released below)
	busy := n.switching
	n.switching = true
	n.wakeMu.Unlock()
	if busy {
		return fmt.Errorf("wake_word: already switching")
	}
	defer func() { n.wakeMu.Lock(); n.switching = false; n.wakeMu.Unlock() }()
	w := &n.Cfg.Dialog.Wake
	base := n.wakeBase
	if on {
		w.Mode = w.Pref
		sp := n.spotter(n.Cfg, n.Ev.Ev)
		if sp == nil {
			w.Mode = base.mode
			return fmt.Errorf("wake_word: her wake word did not load")
		}
		awake := base.awakeFor
		if w.AsleepAfter > 0 {
			awake = w.AsleepAfter
		}
		n.wakeOn.Store(true)
		n.earsLocal.Store(w.Mode == "local")
		mode := w.Mode
		n.Engine.Ctl <- func(e *dialog.Engine) { e.SetWake(mode, sp, awake); e.Sleep() }
		return nil
	}
	n.wakeHear.Store(false)
	n.wakeOn.Store(false)
	w.Mode = base.mode
	sp := n.spotter(n.Cfg, n.Ev.Ev) // the start's own (a stream again, hearing, where its mode is local)
	n.earsLocal.Store(sp != nil && w.Mode == "local")
	mode := w.Mode
	n.Engine.Ctl <- func(e *dialog.Engine) {
		e.SetWake(mode, sp, base.awakeFor)
		if !base.startAsleep {
			e.Wake()
		}
	}
	return nil
}

// wakeAvailable: this device can hear her name itself (the config offers the choice, and the wake word's
// models and the ONNX runtime are here).
func (n *Dialogue) wakeAvailable() bool {
	w := n.Cfg.Dialog.Wake
	if w.Pref == "" || w.Engine != "oww" {
		return false
	}
	for _, p := range []string{n.Cfg.Expand(w.Word), filepath.Join(n.Cfg.Expand(w.Model), "melspectrogram.onnx"), filepath.Join(n.Cfg.Expand(w.Model), "embedding_model.onnx")} {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return false
		}
	}
	return oww.Available()
}

// spotter loads the local wake word unless the mode is the cloud's; a model that does not load
// leaves the cloud's.
func (n *Dialogue) spotter(cfg *config.Config, ev func(string, map[string]any)) dialog.Spotter {
	w := cfg.Dialog.Wake
	if w.Mode == "" || w.Mode == "cloud" {
		return nil
	}
	if w.Engine == "oww" {
		word, th, label, want := n.wordNow(cfg)
		d, heads, err := n.wakeDetector(cfg.Expand(w.Model), word)
		if err != nil && want { // its word does not load: the config's, said
			fmt.Fprintf(os.Stderr, "wake: %s did not load (%v): the config's word\n", word, err)
			word, th, label = cfg.Expand(w.Word), w.Threshold, w.Label
			d, heads, err = n.wakeDetector(cfg.Expand(w.Model), word)
		}
		if err != nil {
			ev("kws_error", map[string]any{"err": err.Error()})
			fmt.Fprintf(os.Stderr, "wake: openWakeWord did not load (%v): her name is the transcriber's\n", err) // before the log's subscribers
			return nil
		}
		if th <= 0 {
			th = 0.5
		}
		if label == "" {
			label = "NINA"
		}
		s := oww.NewStream(d, label, th, ev)
		s.SetDump(n.dumpDir(n.prefs))
		s.SetWord(n.asleep)
		if heads {
			s.SetRide(n.rideStops, n.stopsHear)
		}
		n.stopsRide.Store(heads)
		n.wakeMu.Lock()
		n.wake = s
		n.wakeMu.Unlock()
		n.wakeHear.Store(true)
		ev("kws_ready", map[string]any{"mode": w.Mode, "engine": "oww", "threshold": th, "word": filepath.Base(word), "label": label})
		if w.KWS != "" { // sherpa's spotter too, per utterance: her name before a sentence
			kt := w.KWSThreshold
			if kt <= 0 {
				kt = 0.25
			}
			k, err := kws.New(cfg.Expand(w.KWS), cfg.Expand(w.Keywords), kt)
			if err != nil {
				fmt.Fprintf(os.Stderr, "wake: sherpa's spotter did not load (%v): openWakeWord alone\n", err)
			} else {
				n.sherpa = k
				fmt.Fprintf(os.Stderr, "wake: openWakeWord, %s (%s), threshold %.2f, listening continuously; and sherpa's spotter per utterance (threshold %.2f)\n", word, label, th, kt)
				return dialog.Spotters{s, k}
			}
		}
		fmt.Fprintf(os.Stderr, "wake: openWakeWord, %s (%s), threshold %.2f, listening continuously\n", word, label, th)
		return s
	}
	k, err := kws.New(cfg.Expand(w.Model), cfg.Expand(w.Keywords), w.Threshold)
	if err != nil {
		ev("kws_error", map[string]any{"err": err.Error()})
		return nil
	}
	ev("kws_ready", map[string]any{"mode": w.Mode})
	return k
}

// SetPersona makes her another persona (persona-plugin s-76e348cd) without a restart of the process: her system
// prompt (the voice session opened anew at the next turn), the names that wake her, her voice ("" as it is: a pref,
// kept); her memory, world and log are the app's and stay.
func (n *Dialogue) SetPersona(system string, names []string, voice string) error {
	if strings.TrimSpace(system) == "" {
		return fmt.Errorf("persona: an empty system prompt")
	}
	if m, ok := n.Mind.(interface{ SetSystem(string) }); ok {
		m.SetSystem(system)
	} else {
		return fmt.Errorf("persona: this mind cannot change its system prompt")
	}
	// queued, not waited for: at her start the engine's loop does not run yet (a persona kept from before her start,
	// applied then: waiting here held her start for good, Pascal 2026-12-06); it takes it as it begins
	n.Engine.Ctl <- func(e *dialog.Engine) { e.SetNames(names) }
	// her ears' hints: none (models.name_hints off), or this persona's names only (config.go)
	n.Ears.SetVocab(n.nameHints(names))
	n.Ev.Ev("persona_switch", map[string]any{"names": names, "voice": voice})
	if voice != "" {
		return n.SetVoiceName(voice)
	}
	return nil
}

// AddTools declares tools to her mind while she runs (a plugin installed or turned on), from its next turn on: her
// voice's session is replaced between turns and resumed, so the conversation goes on and she is not started again.
// A name she has is replaced. An error when her mind takes no tools while it runs.
func (n *Dialogue) AddTools(t Tools) error {
	m, ok := n.Mind.(interface {
		AddTools([]*genai.FunctionDeclaration, map[string]live.ToolFunc)
	})
	if !ok {
		return fmt.Errorf("tools: this mind takes no tools while it runs")
	}
	var decls []*genai.FunctionDeclaration
	var names []string
	for _, g := range t.Decls {
		for _, d := range g.FunctionDeclarations {
			decls = append(decls, d)
			names = append(names, d.Name)
		}
	}
	if len(decls) == 0 {
		return nil
	}
	m.AddTools(decls, t.Funcs)
	n.Ev.Ev("tools_added", map[string]any{"names": names})
	return nil
}

// SetWakeWord: the word her own wake word listens for (another persona's openWakeWord classifier, its label and
// threshold; model "" the config's own): the microphone's listener swapped in place. Nothing on a device that does
// not listen for her name itself (her names in the cloud's transcript still wake her: SetPersona).
func (n *Dialogue) SetWakeWord(model, label string, threshold float64) error {
	// kept: a persona applied before her microphone's listener is made (at her start, or with her wake word off) has
	// its own word on it when it is made (spotter), not the config's (the controller, 2026-12-17: Elio active across
	// an update, the mic had the first persona's word, and she was another persona: neither name woke her)
	n.wakeMu.Lock()
	n.wantWord = wakeWord{model: model, label: label, threshold: threshold}
	s := n.wake
	n.wakeMu.Unlock()
	if s == nil {
		fmt.Fprintf(os.Stderr, "wake: %s kept for her microphone's listener, when it is made\n", firstNonEmpty(filepath.Base(model), "the config's word"))
		return nil
	}
	w := n.Cfg.Dialog.Wake
	if model == "" {
		model, label, threshold = n.Cfg.Expand(w.Word), w.Label, float64(w.Threshold)
	}
	if threshold <= 0 {
		threshold = 0.5
	}
	if label == "" {
		label = "NINA"
	}
	d, heads, err := n.wakeDetector(n.Cfg.Expand(w.Model), model)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wake: %s did not load (%v): her microphone keeps its word\n", model, err)
		return fmt.Errorf("wake word %s: %w", model, err)
	}
	if heads {
		s.SetRide(n.rideStops, n.stopsHear)
	} else {
		s.SetRide(nil, nil)
	}
	s.Swap(d, label, float32(threshold))
	n.stopsRide.Store(heads)
	fmt.Fprintf(os.Stderr, "wake: openWakeWord, %s (%s), threshold %.2f, on her microphone now\n", model, label, threshold)
	n.Ev.Ev("kws_ready", map[string]any{"mode": w.Mode, "engine": "oww", "threshold": threshold, "word": filepath.Base(model), "label": label})
	return nil
}

// SetVoiceName: her Live voice (a pref, kept), as the panel's prefs set it.
func (n *Dialogue) SetVoiceName(voice string) error {
	_, err := n.SetPrefs(func(p *config.Prefs) { p.VoiceName = voice })
	return err
}

// StartPlugins starts the plugins the config enables, on this dialogue as their host: those the program registered by
// importing them (pkg/plugins/web: her panel; pkg/plugins/gpio: the buttons). The dialogue registers none itself; a
// plugin the config names that the program did not import is refused here ("no such plugin"), never quietly left out.
func (n *Dialogue) StartPlugins(ctx context.Context) error { return plugin.Start(ctx, n.Cfg, n) }

// PluginEnded: a plugin that stopped while the dialogue still ran (Err: why; nil, it returned without one).
type PluginEnded = plugin.Ended

// StartPluginsWatched is StartPlugins, and tells the program of each plugin that ends while ctx still runs: a program
// whose plugin is its only door (her panel, a car's core on gRPC alone) ends with it rather than run on unreachable.
func (n *Dialogue) StartPluginsWatched(ctx context.Context) (<-chan PluginEnded, error) {
	return plugin.StartWatched(ctx, n.Cfg, n)
}

// textMind: a mind without a voice, models.mind as PROVIDER:MODEL[,FALLBACK…]: openrouter (its key
// default ~/.config/nina/openrouter.env), google (Gemini's OpenAI-compatible endpoint, the AI Studio key:
// models.mind_key, else the config's key) or openai (any OpenAI-compatible server at models.mind_url: a local model, a
// test's fake; its key models.mind_key, "" none). models.mind_url names another endpoint for any of them. Anything else
// is a Live model.
func textMind(cfg *config.Config) (url, key string, models []string, ok bool) {
	p, m, found := strings.Cut(cfg.Models.Mind, ":")
	if !found {
		return "", "", nil, false
	}
	switch p {
	case "openrouter":
		url, key = "https://openrouter.ai/api/v1/chat/completions", "~/.config/nina/openrouter.env"
	case "google":
		url, key = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", cfg.Key
	case "openai":
		if cfg.Models.MindURL == "" {
			return "", "", nil, false
		}
	default:
		return "", "", nil, false
	}
	if cfg.Models.MindURL != "" {
		url = cfg.Models.MindURL
	}
	if cfg.Models.MindKey != "" {
		key = cfg.Models.MindKey
	}
	for _, x := range strings.Split(m, ",") {
		if x = strings.TrimSpace(x); x != "" {
			models = append(models, x)
		}
	}
	return url, key, models, len(models) > 0
}

// replyTimeout: dialog.reply_timeout, else 10 s, as it was before it could be set.
func replyTimeout(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return 10 * time.Second
}

// defaultName: the name hinted to the transcriber when the config names none (fsttm-live-generic phase A: the
// default of before; a host states its own in dialog.names).
const defaultName = "Nina"

// namesOr: the config's names, else defaultName.
func namesOr(names []string) []string {
	if len(names) > 0 {
		return names
	}
	return []string{defaultName}
}

// nameHints: the transcriber's customVocabulary for the persona running now, called names: its names where
// models.name_hints is on, else none (the default: no hint at all; the maintainer, 2026-12-10)
func (n *Dialogue) nameHints(names []string) []string {
	if !n.Cfg.Models.NameHints {
		return nil
	}
	var out []string
	for _, v := range names {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// SetOthers: the names of the other personas she knows (installed here): a call to one of them is not hers (no
// wake, no reply; logged "not_hers"), compared here, never through the transcriber
func (n *Dialogue) SetOthers(names []string) {
	n.Engine.Ctl <- func(e *dialog.Engine) { e.SetOthers(names) }
}

// wakeWord: a persona's own wake word (its openWakeWord classifier, label, threshold); model "": the config's.
type wakeWord struct {
	model, label string
	threshold    float64
}

func firstNonEmpty(a, b string) string {
	if a != "" && a != "." {
		return a
	}
	return b
}

// wordNow: the word her microphone's listener is made with: a persona's own, set before it was made (SetWakeWord;
// persona true), else the config's.
func (n *Dialogue) wordNow(cfg *config.Config) (word string, th float32, label string, persona bool) {
	w := cfg.Dialog.Wake
	n.wakeMu.Lock()
	want := n.wantWord
	n.wakeMu.Unlock()
	if want.model != "" {
		return want.model, float32(want.threshold), want.label, true
	}
	return cfg.Expand(w.Word), w.Threshold, w.Label, false
}

// SetClock: the day and time her turns are told (their NOW line), when the host's clock is not the machine's (a
// harness's simulated day: her voice was told the machine's day and the host's at once, and put "tomorrow" on the
// machine's); nil: the machine's. Her timing keeps the machine's clock. Set before her voice starts: one clock for
// the process, as its host has one.
func SetClock(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	live.Clock = now
}

// stopHeardIn: a keyword spotter names a stop word at most this long after it was said.
const stopHeardIn = 1200 * time.Millisecond

func (n *Dialogue) levelsNow() *audio.Levels {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.levels
}
