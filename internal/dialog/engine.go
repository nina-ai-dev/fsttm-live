// Package dialog is the floor: FSTTM's turn-taking machine (N09-1071) and attention layer,
// driven by our endpointer, the ears' text and the voice session. It alone decides who holds
// the floor, whether an utterance was meant for Nina, and when a NOTE from SOURCES may be
// spoken. The models are never asked.
//
//	VAD start ─▶ user G      FREE → USER          (or, while Nina holds the floor: tentative)
//	VAD end   ─▶ user R      USER → FREEu
//	final text, addressed ─▶ system G  FREEu → SYSTEM, the turn goes to the voice
//	reply played ─▶ system R  SYSTEM → FREEs
//	novel words while SYSTEM ─▶ barge-in: cut locally, user G (BOTHs), system R (USER)
package dialog

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/attention"
	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

type Ears interface {
	Begin(seq int)
	Audio(pcm []byte)
	End()
}

type Mind interface {
	Turn(ctx context.Context, text string) (int, error)
	Cancel(turn int)
	Context(line string) // silent: she knows it, with her next turn
	Close()              // asleep: the Live API has no sleep, so the session is closed (it resumes on the next turn)
	Connected() bool
}

// Models with tools decide deadlines atomically with dispatch and result delivery.
// A zero reply budget leaves only the tool deadline active.
// keyedMind: a mind whose silent lines have keys (one per key, the newest; an empty line drops it).
type keyedMind interface {
	ContextKey(key, line string)
}

type expiringMind interface {
	Expire(turn int, sent time.Time, budget time.Duration) (waited time.Duration, expired bool)
}

type Speaker interface {
	Write(pcm []byte)
	Finish() bool
	Cut() (heard, written time.Duration)
}

type TTS interface {
	Say(text string) ([]byte, error)
}

// Level of a NOTE from SOURCES (the narration port's quantisation).
type Level int

const (
	Info Level = iota
	Important
	Urgent
	Off // as a knob: no NOTE is spoken
)

func (l Level) String() string { return [...]string{"info", "important", "urgent", "off"}[l] }

func ParseLevel(s string) (Level, bool) {
	switch strings.ToLower(s) {
	case "info":
		return Info, true
	case "important":
		return Important, true
	case "urgent":
		return Urgent, true
	case "off":
		return Off, true
	}
	return Info, false
}

// ParseNote is a note's level and marks as hosts send them: LEVEL, with +asleep (Note.Asleep) and/or +ask (Note.Ask),
// in any order. Its Text is the caller's.
func ParseNote(s string) (Note, bool) {
	var n Note
	parts := strings.Split(strings.ToLower(strings.TrimSpace(s)), "+")
	for _, m := range parts[1:] {
		switch m {
		case "asleep":
			n.Asleep = true
		case "ask":
			n.Ask = true
		default:
			return n, false
		}
	}
	l, ok := ParseLevel(parts[0])
	n.Level = l
	return n, ok
}

type Note struct {
	Level Level
	Text  string
	// Asleep: said while she sleeps (the host's mark for what her rules say is to be said now: an office greeting).
	// It passes the filter asleep, is spoken with the microphone as it is (closed: nothing goes upstream unless her
	// name or the radar wakes her) and leaves her asleep; the narration knob still holds it. Unmarked notes below
	// urgent are filtered asleep, as always.
	Asleep bool
	// Ask: a question the host puts to the person now (a choice it holds open for their answer): speech to them, not
	// narration, so the narration knob (off included) never filters it. The rule for asleep holds as for any note.
	Ask bool
	// Key: the host's handle on it ("": none). Withdraw(key) takes it back while it waits, after a turn that did not
	// deliver it (it would be retried), and as the silent line it became when filtered: what it said is over (a
	// question answered another way), so it is never said or known after.
	Key string
}

type Config struct {
	// HeardEcho: an utterance that was her own voice heard back, and how loud: the host's levels learn it
	// (audio.Levels.HeardEcho). OnlyEcho: nothing louder than her echo was heard just now (audio.Levels.OnlyEcho). nil:
	// not known (a canceller, a reference).
	HeardEcho func(audio.Loudest)
	OnlyEcho  func() bool
	// FollowUp: while awake, an utterance without Nina's name is meant for her only this long
	// after she last spoke (a conversation's next turn); 0 takes every utterance while awake.
	FollowUp time.Duration
	AwakeFor time.Duration // asleep again after this long without a turn
	// Asking: a question of hers is open (the host's card and hold book; nil: none ever). While she is awake and it is
	// open, the person's words are hers past FollowUp, and she does not fall asleep for want of a turn (AwakeFor,
	// HushedAwakeFor); it closes when it is answered or lapses by its own kind. Asleep (a hush, do-not-disturb, quiet
	// hours, her sleep) it changes nothing (2026-12-19: a yes 30 s after her question was taken as an aside).
	Asking       func() bool
	ReplyTimeout time.Duration // no audio this long after a turn: the floor is released
	// ReplySilence: once a reply's sound began: nothing new from her mind and nothing left to hear for this long, and
	// the reply is ended as cut and the floor released (stalled; 0: 8 s; negative: never). A tool that runs has its
	// own deadline; after its result the silence counts from there.
	ReplySilence time.Duration
	// Fallback: a local voice for when her own cannot be reached (nil: none). Whatever voice the person chose, she
	// says at once that she can't reach her voice (the user, 2026-11-30: a DNS failure left her name unanswered).
	Fallback TTS
	// Unreachable: her words when her mind cannot be reached, from what the host knows (no key yet, and where her
	// setup asks for it); "" or nil: UnreachableWords With no voice to say them, they are
	// shown: the reply's words all the same (nina-controller, 2026-12-10: a line typed in setup mode got an empty reply).
	Unreachable func(err error) string
	// NoReply: the host's words when the reply timeout ends a turn somebody waits for (a typed or heard one, never
	// a note or a reminder) and nothing of hers came: said once, as her "can't reach my voice" words are (say), in
	// place of her silence (2 January 2027: a local model's long reasoning, 5 turns of 46 with no word). called: a tool
	// was called in this turn, and its deed may be done: words that ask for it again would do it twice. Also where her
	// mind ended such a turn and had nothing that can be said (live.MindWordless). nil or "": her own sentence.
	NoReply func(called bool) string
	// NoAnswer: the host's words by the reason no answer came (noAnswer); asked false: it has none of its own, and
	// Unreachable or NoReply is asked as before.
	NoAnswer func(why live.NoAnswer, called bool, err error) (words string, asked bool)
	Knob     Level         // the lowest NOTE level spoken while awake (urgent also asleep; Off: none)
	NoteGap  time.Duration // a NOTE waits until the floor has been free this long
	// DictationSilence: dictation goes off by itself after this long with nothing final heard (0: 8 s; dictation.go)
	DictationSilence time.Duration
	// Spoken: the mind answers in sound (a Live model; not a text one, whose replies have none). A whole reply of its
	// that has words and no sound is asked for once more.
	Spoken      bool
	LocalVoice  bool // speak the mind's transcript with TTS, not its audio
	Silent      bool // her sound off: replies are shown, not played
	StartAsleep bool
	// Outlast: an utterance that began in her voice and ended this long after her reply did is
	// the person's (they answered over her tail): its words after her echo are a turn.
	Outlast time.Duration
	// ProgramListen: while program audio plays, after a reply to her name alone ("Nina" → "Yes?") she listens this
	// long for what the name was for, without the name again (0: programListen).
	ProgramListen time.Duration
	// Wake: who hears her name. "" or "cloud": the transcriber, every utterance streamed;
	// "shadow": the transcriber, and the local spotter alongside (its hits logged: a test);
	// "local": asleep, an utterance reaches the transcriber only once the spotter heard her
	// name in it (the room's talk stays on the machine).
	Wake    string
	Spotter Spotter
	// HushedAwakeFor: while something is hushed (stopped for the exchange), she goes to sleep after this long without a
	// turn, and it continues (default 30 s; the phone's awake_for is 12 h). Nothing hushed: AwakeFor as always.
	HushedAwakeFor time.Duration
	// MindLinger: asleep, her session stays open this long before it is closed (a wake soon after
	// needs no new one: a session's setup took 0.5 s, now and then 5.4 s); 0: closed at once.
	// Only text turns go over it: nothing of the room.
	MindLinger time.Duration
	// StopDone: a bare stop ("Stop.", "Wait.", "Hold on", with her name, "please" or "now" at most) that cut her voice,
	// a reply or a narration, with nothing playing or hushed for the talk, has done what it was for: it is the panel's
	// stop button by voice (Stop): no turn to her mind, no tool, no word from her; she stays awake and listens. The
	// next turn tells her mind how far she was heard, after the button too. Off: the word is her turn, as before
	// (a persona whose charter answers a stop with "Okay.").
	StopDone bool
	// Names: the names that wake her, the first the bare name's (SetNames at the start). Empty: attention's defaults
	// and bareName, as before.
	Names []string
	// Words: the lines told to the model (config.Words; empty fields keep config.DefaultWords).
	Words config.Words
}

// Spotter is the local wake word (kws): an utterance's audio in, a keyword's label out.
type Spotter interface {
	Begin()
	Feed(pcm []byte) string
	End() string
}

// Spotters: several spotters, the first one's keyword (openWakeWord hears a bare name warm, sherpa's
// spotter her name before a sentence: 2026-11-26, pero, "Nina, what time is it?" 0.02 to the first).
// A fuller one heard in the same frame wins (fuller).
type Spotters []Spotter

// fuller: a keyword that says more of the call than another: its label has more words ("HEY_NAME" over "NAME"; the
// first spotter knows only the name, the second the greeting before it too).
func fuller(h, than string) bool {
	return h != "" && (than == "" || strings.Count(h, "_") > strings.Count(than, "_"))
}

func (s Spotters) Begin() {
	for _, k := range s {
		k.Begin()
	}
}

func (s Spotters) Feed(pcm []byte) string {
	hit := ""
	for _, k := range s {
		if h := k.Feed(pcm); fuller(h, hit) {
			hit = h
		}
	}
	return hit
}

func (s Spotters) End() string {
	hit := ""
	for _, k := range s {
		if h := k.End(); fuller(h, hit) {
			hit = h
		}
	}
	return hit
}

// lateHearer is a spotter that goes on listening after an utterance: a keyword since then, and its highest score.
type lateHearer interface{ Late() (string, float32) }

// Late asks those of them that go on listening.
func (s Spotters) Late() (hit string, peak float32) {
	for _, k := range s {
		if l, ok := k.(lateHearer); ok {
			h, p := l.Late()
			if hit == "" {
				hit = h
			}
			peak = max(peak, p)
		}
	}
	return hit, peak
}

type Engine struct {
	cfg  Config
	Turn *fsm.Model
	Attn *attention.Attention
	ears Ears
	mind Mind
	spk  Speaker
	tts  TTS
	Log  func(string, map[string]any)

	Vad     chan audio.Event
	Heard   chan live.Heard
	MindEv  chan live.MindEvent
	SpkDone chan bool
	Notes   chan Note
	Typed   chan string
	Ctl     chan func(*Engine) // a plugin's action, run in the dialog's goroutine

	ctx context.Context

	// the utterance being heard
	seq     int
	open    bool
	uttT    time.Time
	outlast map[int]bool // tentative utterances that went on after her reply ended
	kwsHit  string       // the spotter's keyword in the open utterance
	holding bool         // asleep, local wake: the open utterance's audio is held, not sent
	held    [][]byte
	voiced  map[int]time.Duration
	pitched map[int]time.Duration
	heardV  map[int]bool // the neural detector heard a voice in the utterance (audio.Event.Confirmed)
	spotV   map[int]bool // her own wake word heard her name in the utterance (the spotter's keyword)
	// per utterance: its interims seen, and whether one of them wrote her name in its own words (not read back in
	// quotes); a bare name's final with interims and none of them hers is not her name (the Pixel, 2026-12-10)
	interims map[int]int
	namedIn  map[int]bool
	others   []string // the other personas' names she knows here: a call to one of them is not hers
	uttEnd   time.Time
	tent     map[int]bool // seq → started while the voice held the floor (echo until proven otherwise)
	// A device whose microphone was shut and opened in the middle of a sound says so (MissedStart): the utterance
	// that is open then, or begins within missedStartWithin, lacks its beginning, and the turn its words become
	// says that ("missed_start"). missedAt: when it was said and no utterance has begun since; missed: seq → such an
	// utterance; missedNow: the final being handled is one's (onHeard).
	missedAt  time.Time
	missed    map[int]bool
	missedNow bool
	// the hearing's owner (dictation.go): whose it is; since when nothing final was dictated; until when it is
	// nobody's unless asked again; seq → what an utterance begun under another owner than her is
	hearer      Hearer
	dictAt      time.Time
	dictSaid    time.Time // the key, or the last final words: where the silence counts from when a sound brought no words
	nobodyUntil time.Time
	dict        map[int]int
	linger      int            // the asleep close armed last (a wake disarms it)
	told        bool           // asleep because she was told (a sleep phrase, Sleep): the attention event says so
	after       string         // words that came with a bare name while she answered it: her next turn
	direction   DirectionFunc  // where a voice came from, where the host knows it (direction.go); nil: nothing of it
	dirs        map[int]*asked // seq → the host's answer for it
	from        heading        // where the words being handled came from (onHeard, and the queued ones' turn)
	afterFrom   []heading      // the same of each piece of after
	bare        map[int]bool   // seq → her name alone, woken to at its end (its transcript adds only the rest)
	lone        map[int]bool   // seq → her name alone, by its sound, while she was awake (for a transcript with no words)
	called      map[int]string // seq → what she was called, by the spotter's keyword (calledBy), when it was her name alone
	echoOf      map[int]string // seq → what the voice was saying when its barge-in was confirmed
	interim     string
	// interimAt: when the open (or last) utterance's words last came as an interim not yet final (interimSeq): her
	// listening window waits for its final (the maintainer, 2026-12-05)
	interimAt  time.Time
	interimSeq int
	// lastInterim: the last interim words of utterance lastInterimSeq (kept past its final, unlike interimSeq)
	lastInterim    string
	lastInterimSeq int
	// stopHeard: utterances whose interim words were a stop for the program audio, her name said or awaited: the
	// last interim words taken so, by utterance. A final that lost the stop gives way to them.
	stopHeard map[int]string
	// namedHeard: utterances whose interim words called her by name and said more, while program audio played: the last
	// such words, by utterance. A final that is her name alone gives way to them.
	namedHeard map[int]string
	stopSaid   map[int]string // seq → the stop word heard on the device over her voice in that utterance (StopWord)
	// stopHold: a stop word heard with no utterance open, its turn held for stopJoin (an utterance that opens then is
	// the same sentence: it joins it); its echo (her words then), and the hold's generation (a timer's own)
	stopHold, stopHoldEcho string
	stopHoldGen            int
	cutBy                  map[int]bool // seq → its voice cut hers (a barge-in, a stop word, her narration's cut): StopDone
	hushProgram            bool         // program audio played when this talk hushed (StopDone: then the stop is for it)
	stoppedAt              time.Time    // StopDone: her voice stopped by the person (a bare stop, the button)

	// the reply
	replying bool // a turn is out to the mind and its reply not yet played
	turnID   int  // the mind's id of that turn
	mindDone bool
	audioOut bool
	toolUsed bool // this reply called a tool
	// byPerson: a person who just spoke or typed started this turn (set where the turn is made). Only such a turn is
	// answered with words when it fails: her reachability is a state the host shows, never news she tells by herself.
	byPerson bool
	// toolCalls, toolQuiet: this reply's tool calls, and those whose result owed the person nothing (live.Quiet): a
	// silent reply whose every call was quiet is silent by right, and has no follow-up
	toolCalls, toolQuiet int
	wordless             bool  // this reply's mind had nothing that can be said (live.MindWordless)
	failed               error // why this reply's mind failed (live.MindFailed); nil: it did not

	// hush: every other sound stops while the person and she talk (the maintainer, 2026-12-05, build 61: ducking did not
	// work; "when her name is detected, ALL sound output from any source STOPS"), and continues after the exchange
	hush      func(on bool, why string)
	hushed    bool
	hushT     time.Time
	hushAwake bool // she was awake during this hush: her going to sleep ends the exchange
	doneT     time.Time

	// her explanation, read by her second voice connection (Narrator), beside her main session (the maintainer,
	// 2026-12-05: "move narration explanation to the secondary connection, make it unblocking")
	narrator  Narrator
	NarrEv    chan NarrEvent
	narrQ     string // the explanation waiting for a free floor
	narrID    int
	narrText  string // the one being read
	narrStop  func() // set while it is read
	narrFloor bool   // her explanation holds the floor (SYSTEM) while it is read: every voice of hers takes the floor

	// echo: her echo canceller loaded (true) or unloaded; on is what it is now (ecSync)
	echo        func(on bool) error
	ecOn        bool
	heardSeq    int  // the utterance whose words dispatch has (0: typed, or her name's own turn)
	narrAudio   bool // its sound has started
	narrFinish  bool // all of it given: the speaker plays it out (SpkDone)
	narrWhole   bool // read to its end over what the microphone hears (Read)
	swallowDone int  // speaker Done events of cut readings, not a reply's
	nudged      bool // this reply is the follow-up of a silent tool call: no second one
	nudgeNext   bool // send() is the follow-up's
	whole       bool // the mind ended this reply itself: not closed, interrupted or given up on
	cutShort    bool // the mind said this reply was interrupted
	sentT       time.Time
	shownT      time.Time // the last piece of a shown reply's text (shown): its reply is under way
	timedOut    bool      // the reply timeout ended this reply (no_reply)
	newsT       time.Time // this reply: when her mind last sent anything (sound, words, a tool's call)
	heardT      time.Time // this reply: when her speaker last had something of it still to play
	firstT      time.Time
	said        strings.Builder
	prevSaid    string          // the reply before: a cut reply's tail may still be in the room
	localBuf    strings.Builder // LocalVoice: text not yet spoken
	cutNote     string
	lastSpoke   time.Time
	freeT       time.Time // when the floor last became free

	pending        []Note
	notesInTurn    []Note
	notePlayed     bool
	noteRetryAt    time.Time
	noteRetryDelay time.Duration

	awake     bool
	addressed time.Time // until then an utterance is meant for her without her name (a button's talk)
	// program: program audio plays (a video with its sound, the radio): what the mic hears may be its words, not the
	// person's (the user, 2026-11-29: "it's the song lyrics"). Every turn then needs her name (no follow-up window),
	// she sleeps after each reply, and words without her name while she replies are dropped, not queued.
	program bool
	// wakeAsk: the turn being answered was her name alone; listening: program audio plays and she waits for the
	// words her name announced (ProgramListen), listenGen its timer's generation (the user, 2026-11-30: "the wake
	// word reached her, but stop the music she didn't hear": asleep right after her "Yes, here.").
	wakeAsk   bool
	listening bool
	listenAt  time.Time
	listenGen int
	// keepAsk: the words queued after her "Yes?" may be her own name miswritten: their reply keeps the listening.
	keepAsk bool
	// nameShape: the utterance before, held back asleep, had a name's length of voice; follows: utterances whose
	// opening the spotter's keyword for such a name came in: the name is not in their sound (onVad).
	nameShape bool
	follows   map[int]bool
	heeding   bool // what heed last logged
	heededSeq int  // the utterance whose name woke her
	status    atomic.Value

	idle      atomic.Bool           // for the test driver: the floor free, nothing heard or said
	speaking  atomic.Int64          // unix ms when the current reply's audio started, 0 if none
	duckSeq   int                   // the utterance her voice is paused for (Barge), 0 none
	pausedAt  time.Time             // when it was paused
	level     map[int]audio.Loudest // the last utterances' loudest voice (End)
	weakStop  map[int]string        // a stop word no louder than her echo, heard in this utterance: its words decide
	wentOn    int                   // the utterance she went on after, its words her own: late ones may still be the person's
	pauseTail string                // her words heard last before the pause: all of her that can be in that utterance
	name      string                // the persona's name now (SetNames; "": bareName)
	nameWords map[string]bool       // its words, lower case: filler in a barge-in (bargeIn)
}

func New(cfg Config, ears Ears, mind Mind, spk Speaker, tts TTS, log func(string, map[string]any)) *Engine {
	cfg.Words = cfg.Words.Or(config.DefaultWords)
	e := &Engine{cfg: cfg, ears: ears, mind: mind, spk: spk, tts: tts, Log: log,
		Turn:    fsm.New(),
		Attn:    attention.New(true, nil, nil, cfg.StartAsleep),
		Vad:     make(chan audio.Event, 256),
		Heard:   make(chan live.Heard, 256),
		MindEv:  make(chan live.MindEvent, 1024),
		SpkDone: make(chan bool, 8),
		Notes:   make(chan Note, 64),
		Typed:   make(chan string, 16),
		Ctl:     make(chan func(*Engine), 16),
		NarrEv:  make(chan NarrEvent, 1024),
		tent:    map[int]bool{}, dict: map[int]int{}, missed: map[int]bool{},
		bare: map[int]bool{}, lone: map[int]bool{}, cutBy: map[int]bool{}, called: map[int]string{}, follows: map[int]bool{},
		echoOf:  map[int]string{},
		outlast: map[int]bool{},
		voiced:  map[int]time.Duration{},
		pitched: map[int]time.Duration{},
		heardV:  map[int]bool{},
		spotV:   map[int]bool{},
		freeT:   time.Now(),
	}
	e.Attn.AwakeFor = cfg.AwakeFor
	e.awake = e.Attn.Awake()
	e.status.Store(Status{Floor: string(e.Turn.State), Awake: e.awake})
	e.Turn.OnChange = func(ev string, src, dst fsm.State) {
		e.Log("floor", map[string]any{"event": ev, "from": string(src), "to": string(dst)})
		if dst == fsm.FreeU || dst == fsm.FreeS {
			e.freeT = time.Now()
		}
		e.ecSync()
	}
	if len(cfg.Names) > 0 { // the host's names, not attention's defaults
		e.SetNames(cfg.Names)
	}
	return e
}

// SetEcho gives the engine her echo canceller's switch (nil: none). It is loaded when she takes the floor (SYSTEM:
// a reply, a note, her explanation; every voice of hers takes it first) and stays while she is awake; it is unloaded
// once she is asleep and the floor is not hers (the user, 2026-12-08). Called in the engine's goroutine, in step
// with the floor: loaded before the first sound of what took it.
func (e *Engine) SetEcho(f func(on bool) error) { e.echo = f }

// ecSync: her echo canceller as the floor and her attention say: on while the floor is hers, kept on while she is
// awake, off once she is asleep and the floor is not hers.
func (e *Engine) ecSync() {
	if e.echo == nil {
		return
	}
	on := e.Turn.IsSystem() || e.ecOn && e.awake
	if on == e.ecOn {
		return
	}
	t := time.Now()
	err := e.echo(on)
	f := map[string]any{"on": on, "floor": string(e.Turn.State), "awake": e.awake, "ms": time.Since(t).Milliseconds()}
	if err != nil {
		f["err"] = err.Error()
	} else {
		e.ecOn = on
	}
	e.Log("echo_cancel", f)
}

// Idle: the floor is free and nothing is being heard or said (the test driver waits on it).
func (e *Engine) Idle() bool { return e.idle.Load() }

// SpeakingSince: when the current reply's audio started (zero if Nina is silent).
func (e *Engine) SpeakingSince() time.Time {
	if ms := e.speaking.Load(); ms != 0 {
		return time.UnixMilli(ms)
	}
	return time.Time{}
}

func (e *Engine) Run(ctx context.Context) {
	e.ctx = ctx
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		e.tryNote()
		e.tryNarrate()
		e.idle.Store(!e.replying && !e.open && e.isFree())
		e.heed()
		e.tellStatus()
		select {
		case <-ctx.Done():
			return
		case f := <-e.Ctl:
			f(e)
		case ev := <-e.Vad:
			e.onVad(ev)
		case h := <-e.Heard:
			e.onHeard(h)
		case m := <-e.MindEv:
			e.onMind(m)
		case ok := <-e.SpkDone:
			e.onSpkDone(ok)
		case ne := <-e.NarrEv:
			e.onNarr(ne)
		case n := <-e.Notes:
			e.onNote(n)
		case t := <-e.Typed:
			e.onTyped(t)
		case <-tick.C:
			e.onTick()
		}
	}
}

func (e *Engine) isFree() bool { return e.Turn.State == fsm.FreeU || e.Turn.State == fsm.FreeS }

// ---- hearing -------------------------------------------------------------------------

func (e *Engine) onVad(ev audio.Event) {
	switch ev.Kind {
	case audio.Start:
		e.seq++
		if !e.missedAt.IsZero() {
			if time.Since(e.missedAt) <= missedStartWithin {
				e.missed[e.seq] = true
			}
			e.missedAt = time.Time{}
		}
		if e.narrStop != nil { // the person speaks: her explanation's reading stops at once (what it heard of her: an echo)
			e.echoOf[e.seq] = e.narrText
			if !e.narrWhole { // a line read whole (Read) goes on: where nothing takes her voice out of the microphone, the sound is hers
				e.cutNarration("barge_in")
				e.cutBy[e.seq] = true
			}
		}
		e.open, e.uttT, e.interim = true, time.Now(), ""
		if e.replying {
			e.tent[e.seq] = true // Nina holds the floor: her own voice until words say otherwise
		} else {
			_ = e.Turn.UserAction('G')
		}
		e.kwsHit, e.holding, e.held = "", false, nil
		if own := e.hearingBegins(e.seq); own != 0 { // not hers: no name is listened for
			e.nameShape = false
			if own != dictNobody { // a field's: all of it is transcribed; nobody's: its sound goes nowhere
				e.ears.Begin(e.seq)
				e.ears.Audio(ev.PCM)
			}
			e.Log("vad_start", map[string]any{"seq": e.seq, "tentative": e.tent[e.seq], "floor": string(e.Turn.State), "ref": ev.Ref,
				"confirmed": ev.Confirmed, "confirm_ms": ev.ConfirmAt.Milliseconds(), "hearer": e.hearer.String()})
			return
		}
		if k := e.cfg.Spotter; k != nil {
			k.Begin()
			e.spotted(k.Feed(ev.PCM))
		}
		// a continuous detector can finish with a name after the name's utterance has ended (the user's phone,
		// 2026-12-01, the radio on: "Nina", then "What is the weather tomorrow?", dropped as having no name in
		// it). Its keyword, there as this one opens just after a name's length of voice, is that one's: these
		// words are what it was for, and they cannot deny a name that is not in their sound
		if e.kwsHit != "" && e.nameShape && !e.tent[e.seq] && !e.Attn.Awake() && time.Since(e.uttEnd) < lateName {
			e.follows[e.seq] = true
			e.Log("name_before", map[string]any{"seq": e.seq, "ended_ms": time.Since(e.uttEnd).Milliseconds()})
		}
		e.nameShape = false
		e.joinStop(e.seq)
		if e.cfg.Wake == "local" && e.cfg.Spotter != nil && !e.Attn.Awake() && e.kwsHit == "" {
			e.holding, e.held = true, [][]byte{ev.PCM}
		} else {
			e.ears.Begin(e.seq)
			e.ears.Audio(ev.PCM)
		}
		e.Log("vad_start", map[string]any{"seq": e.seq, "tentative": e.tent[e.seq], "floor": string(e.Turn.State), "ref": ev.Ref,
			"confirmed": ev.Confirmed, "confirm_ms": ev.ConfirmAt.Milliseconds()})
	case audio.Audio:
		if !e.open {
			return
		}
		if k := e.cfg.Spotter; k != nil && e.kwsHit == "" && e.dict[e.seq] == 0 {
			e.spotted(k.Feed(ev.PCM))
		}
		switch {
		case e.dict[e.seq] == dictNobody: // nobody hears: its sound goes nowhere
		case e.holding:
			e.held = append(e.held, ev.PCM)
			if e.kwsHit != "" {
				e.release()
			}
		default:
			e.ears.Audio(ev.PCM)
		}
	case audio.Barge: // a voice over hers, above her echo: she stops at once (a pause, her place kept), the words decide
		if !e.firstT.IsZero() && time.Since(e.firstT) < bargeGrace {
			// her reply's first moments: a software canceller re-learns her echo after a silence (pero,
			// 2026-11-26: -32 dBFS in a reply's first 0.5 s, then under -55): no telling it from a person
			e.Log("barge_onset_ignored", map[string]any{"seq": e.seq, "since_audio_ms": time.Since(e.firstT).Milliseconds()})
			return
		}
		if e.program { // a voice over hers may be the song's: only her name, in the words, stops her
			e.Log("program_barge_onset", map[string]any{"seq": e.seq})
			return
		}
		// FSTTM's barge-in (the user, 2026-12-19: "When users speak, it's barge in. then speech recognition"; "it
		// shouldn't be ducking, it should be a hard stop for speech"): her voice stops now, so the transcriber hears the
		// person alone; no words, and she goes on from where she stopped (resume); words, and they are her next turn
		if p, ok := e.spk.(interface{ Pause(bool) }); ok && e.open && e.tent[e.seq] && e.speaking.Load() != 0 && e.duckSeq == 0 {
			p.Pause(true)
			e.duckSeq, e.pausedAt, e.pauseTail = e.seq, time.Now(), e.heardTail()
			// the person claims the floor while she keeps it: SYSTEM →(K,G) BOTHs (N09-1071), until the words decide
			// (takeBarge: →(R,K) USER) or none come (unduck: →(K,R) SYSTEM)
			_ = e.Turn.UserAction('G')
			e.Log("barge_pause", map[string]any{"seq": e.seq, "ref": ev.Ref})
			seq := e.seq
			time.AfterFunc(maxPause, func() { e.Ctl <- func(e *Engine) { e.unduck(seq, "bound") } })
		}
	case audio.Noise: // opened by WebRTC's detector, never heard as a voice (Confirm): nothing went out
		e.Log("vad_noise", map[string]any{"dur_s": ev.Dur.Seconds(), "voiced_s": ev.Voiced.Seconds(), "pitched_s": ev.Pitched.Seconds(),
			"forced": ev.Forced})
		if say, ok := e.stopSaid[e.seq]; ok { // a stop word heard in it: no words will come, the word is the turn
			delete(e.stopSaid, e.seq)
			delete(e.echoOf, e.seq)
			if !e.stopDone(e.seq, say, e.cutBy[e.seq]) {
				e.dispatch(say, false)
			}
		}
	case audio.End:
		if !e.open {
			return
		}
		if e.duckSeq == e.seq { // she goes on if the words do not say otherwise soon (their final, or none)
			seq := e.seq
			time.AfterFunc(pauseAfterEnd, func() { e.Ctl <- func(e *Engine) { e.unduck(seq, "timeout") } })
		}
		if k := e.cfg.Spotter; k != nil && e.dict[e.seq] == 0 {
			e.spotted(k.End()) // the first hit wakes; a fuller one later only says more of what was said
		}
		named := e.kwsHit != "" && e.cfg.Wake == "local" && !e.tent[e.seq] && !e.follows[e.seq] &&
			ev.Voiced <= maxBareName && (ev.Voiced >= minNameVoiced && ev.Pitched >= minNamePitched || ev.Confirmed)
		// (the neural detector's "a voice" needs no length of counted voice: a quiet call on a phone's plain mic had
		// 0.06-0.22 s of it with her wake word at 0.9, and woke her three times of eight: the Pixel, 2026-12-07)
		if named {
			e.called[e.seq] = e.calledBy(e.kwsHit)
		}
		delete(e.called, e.seq-20)
		if named && e.Attn.Awake() {
			e.lone[e.seq] = true // awake, the transcript decides; if it has no words, this does (onHeard)
		} else if named {
			// her name alone (the spotter's, a name's length of voice), asleep: she wakes at its end,
			// not when the transcriber has written it (a bare "Nina" it finalises ~1.5 s after the
			// end, waiting for more); its text, when it comes, adds only what is not the name
			e.bare[e.seq] = true
			e.Log("bare_name", map[string]any{"seq": e.seq, "voiced_s": ev.Voiced.Seconds(), "keyword": e.kwsHit})
		}
		unsent := e.holding && e.kwsHit == "" // asleep and no name in it: no words of it will come
		switch {
		case e.dict[e.seq] == dictNobody: // nothing of it was sent
		case e.holding && e.kwsHit != "":
			e.release()
			e.ears.End()
		case e.holding:
			// asleep and no name heard: nothing of it leaves the machine
			e.holding, e.held = false, nil
			e.nameShape = ev.Voiced >= minNameVoiced && ev.Voiced <= maxBareName && ev.Pitched >= minNamePitched
			e.Log("asleep_local", map[string]any{"seq": e.seq, "voiced_s": ev.Voiced.Seconds(), "pitched_s": ev.Pitched.Seconds()})
		default:
			e.ears.End()
		}
		e.open, e.uttEnd = false, time.Now()
		if !unsent {
			e.askDirection(e.seq, e.uttT.Add(-ev.ConfirmAt))
		}
		if e.hearer == HearField && e.dict[e.seq] == dictField { // the person spoke for the field until now: not silence
			e.dictAt = e.uttEnd // (K5) it counts from here, and the words that come after are the field's; a sound that brings none: heardDictated
		}
		e.voiced[e.seq], e.pitched[e.seq], e.heardV[e.seq] = ev.Voiced, ev.Pitched, ev.Confirmed
		delete(e.voiced, e.seq-20)
		delete(e.pitched, e.seq-20)
		delete(e.heardV, e.seq-20)
		if e.kwsHit != "" {
			e.spotV[e.seq] = true
		}
		delete(e.spotV, e.seq-20)
		delete(e.lone, e.seq-20)
		delete(e.follows, e.seq-20)
		delete(e.cutBy, e.seq-20)
		if e.tent[e.seq] && !e.replying && e.cfg.Outlast > 0 && e.lastSpoke.After(e.uttT) &&
			time.Since(e.lastSpoke) >= e.cfg.Outlast {
			e.outlast[e.seq] = true
		}
		if !e.tent[e.seq] {
			_ = e.Turn.UserAction('R')
		}
		if e.level == nil {
			e.level = map[int]audio.Loudest{}
		}
		e.level[e.seq] = ev.Loudest
		delete(e.level, e.seq-20)
		delete(e.weakStop, e.seq-20)
		e.Log("vad_end", map[string]any{"seq": e.seq, "level_db": ev.Level, "dur_s": ev.Dur.Seconds(), "voiced_s": ev.Voiced.Seconds(), "pitched_s": ev.Pitched.Seconds(),
			"forced": ev.Forced, "ref": ev.Ref, "aec_ref": ev.Ref > 0, "confirmed": ev.Confirmed, "confirm_ms": ev.ConfirmAt.Milliseconds()})
		if e.bare[e.seq] {
			// what it means, for her: after a "go to sleep" a bare "Nina" was taken for more of the
			// goodbye ("Okay, call me when you need me" again; pero, 2026-11-26)
			e.cutNote = e.cfg.Words.Woken
			e.dispatch(e.calledAs(e.seq), false) // the floor is free now: her turn
		}
	}
}

func (e *Engine) onHeard(h live.Heard) {
	if e.heardDictated(h) { // an utterance begun under dictation: its words are a field's, or nobody's (dictation.go)
		return
	}
	if !h.Final {
		if h.Seq == e.seq {
			e.interim = h.Text
		}
		if strings.TrimSpace(h.Text) != "" {
			e.interimAt, e.interimSeq = time.Now(), h.Seq
			e.lastInterim, e.lastInterimSeq = h.Text, h.Seq
			e.noteInterim(h.Seq, h.Text)
			if h.Seq == e.seq && e.open && !e.tent[h.Seq] && !readBack(h.Text) {
				e.hushFor(h.Text)
			}
		}
		if e.program && e.stopCall(h.Text) {
			if e.stopHeard == nil {
				e.stopHeard = map[int]string{}
			}
			e.stopHeard[h.Seq] = h.Text
		}
		if e.program && !readBack(h.Text) && e.addressesHer(h.Text) && !e.nameOnly(h.Text) {
			if e.namedHeard == nil {
				e.namedHeard = map[int]string{}
			}
			e.namedHeard[h.Seq] = h.Text
		}
		if !e.tent[h.Seq] {
			e.Log("interim", map[string]any{"seq": h.Seq, "text": h.Text})
		}
		if e.tent[h.Seq] {
			e.checkBarge(h.Seq, h.Text)
		}
		return
	}
	if e.missed[h.Seq] { // a turn these words become, now, says that their beginning was not heard (send)
		e.missedNow = true
		defer func() { e.missedNow = false }()
		delete(e.missed, h.Seq)
	}
	since := time.Duration(0)
	if !e.uttEnd.IsZero() {
		since = time.Since(e.uttEnd)
	}
	if e.direction != nil { // the turn these words become, now, says where they came from (send)
		e.from = e.cameFrom(h)
		defer func() { e.from = heading{} }()
	}
	e.Log("heard", map[string]any{"seq": h.Seq, "text": h.Text, "late": h.Late, "after_end_ms": since.Milliseconds(),
		"tentative": e.tent[h.Seq], "interim": h.Interim})
	if h.Late {
		if novel := Novel(h.Text, e.echoSaid(h.Seq)); h.Seq == e.duckSeq && e.pausedWords(novel) ||
			h.Seq == e.wentOn && e.replying && since < pauseAfterEnd && e.bargeIn(novel) {
			// she is still paused for it (barge_hold) and its words came late: the person's turn
			said := e.echoSaid(h.Seq)
			e.takeBarge(h.Seq, h.Text, novel)
			if e.duckSeq == 0 {
				if rest := StripEcho(h.Text, said); rest != "" {
					e.Log("late_barge", map[string]any{"seq": h.Seq, "heard": h.Text, "kept": rest})
					if !e.stopDone(h.Seq, rest, e.cutBy[h.Seq]) {
						e.dispatch(rest, false)
					}
				}
			}
		}
		return // the turn was taken (or dropped) on the final; logged for the measurements
	}
	if h.Seq == e.interimSeq {
		e.interimSeq = 0
	}
	if stop, ok := e.stopHeard[h.Seq]; ok {
		// a stop for the program audio heard in the interim words, her name said (or awaited), that the final lost (the
		// maintainer, 2026-12-05: closing the radio by voice was "almost impossible"): the words that were heard as the
		// stop go to her, with her name, in whatever language; what is to be stopped is hers to tell
		delete(e.stopHeard, h.Seq)
		if e.program && !e.stopCall(h.Text) {
			e.Log("program_stop", map[string]any{"seq": h.Seq, "heard": h.Text, "interim": stop})
			h.Text = e.withName(stop)
		}
	}
	if said, ok := e.namedHeard[h.Seq]; ok {
		// the words after her name lost by the final, whatever they meant, in whatever language: only that the final is
		// the name alone and an interim of the same sound was not
		delete(e.namedHeard, h.Seq)
		if e.program && e.nameOnly(h.Text) {
			e.Log("name_alone_final", map[string]any{"seq": h.Seq, "heard": h.Text, "interim": said})
			h.Text = said
		}
	}
	if h.Seq == e.lastInterimSeq && !e.Attn.Awake() && !readBack(e.lastInterim) && e.lostName(e.lastInterim, h.Text) {
		e.Log("name_kept", map[string]any{"seq": h.Seq, "heard": h.Text, "interim": e.lastInterim})
		h.Text = e.lastInterim
	}
	lone := e.lone[h.Seq]
	delete(e.lone, h.Seq) // the first final decides, with words or without: a second one is no second call
	if e.tent[h.Seq] {
		if novel := Novel(h.Text, e.echoSaid(h.Seq)); h.Seq == e.duckSeq && !e.bargeIn(novel) && e.pausedWords(novel) {
			e.takeBarge(h.Seq, h.Text, novel)
		} else {
			e.checkBarge(h.Seq, h.Text)
		}
		if e.tent[h.Seq] {
			delete(e.tent, h.Seq)
			out := e.outlast[h.Seq]
			delete(e.outlast, h.Seq)
			said := e.echoSaid(h.Seq)
			// over her "Yes?" to her name alone, the radio playing: new words are what the name was for
			woken := e.program && e.wakeAsk && e.bargeIn(Novel(h.Text, said))
			if rest := StripEcho(h.Text, said); (out || woken) && rest != "" {
				e.Log("outlasted", map[string]any{"seq": h.Seq, "heard": h.Text, "kept": rest})
				if !e.phantomName(h.Seq, rest) {
					e.dispatch(rest, false)
				}
				return
			}
			e.Log("echo", map[string]any{"seq": h.Seq, "text": h.Text})
			hers := len(words(h.Text)) >= 2 && len(Novel(h.Text, said)) == 0
			if db, ok := e.level[h.Seq]; ok && hers && !e.program && e.cfg.HeardEcho != nil {
				e.cfg.HeardEcho(db)
			}
			if h.Seq == e.duckSeq && hers {
				// all of it her own words: she goes on now (the car, 2026-12-31: 3.4 s of silence in the middle of her
				// sentence, twice in one reply). An empty transcript still holds her, below
				e.wentOn = h.Seq
				e.unduck(h.Seq, "echo")
				return
			}
			if h.Seq == e.duckSeq && !e.uttEnd.IsZero() && time.Since(e.uttEnd) < pauseAfterEnd {
				// no words of the person's yet: she stays paused till the bound after its end (its timer), for a late
				// transcript (the Pixel, 2026-12-19: she resumed on the first, empty one, ~1.5 s after the end)
				e.Log("barge_hold", map[string]any{"seq": h.Seq, "left_ms": (pauseAfterEnd - time.Since(e.uttEnd)).Milliseconds()})
				return
			}
			e.unduck(h.Seq, "echo")
			return
		}
	}
	delete(e.tent, h.Seq)
	delete(e.outlast, h.Seq)
	text := h.Text
	if e.bare[h.Seq] {
		delete(e.bare, h.Seq)
		var rest []string
		written := false
		for _, w := range words(text) {
			if ok, _ := e.Attn.MatchWake(w); ok {
				written = true
			} else if !greeting[w] {
				rest = append(rest, w)
			}
		}
		if len(rest) == 0 {
			return // the name she already woke to
		}
		// her name nowhere in the words of a sound no longer than it: they are her name, miswritten (the user's
		// phone, 2026-12-01: "Hey Nina" as "嘿, 你呢?"), not a request to answer after her "Yes?"
		if !written && e.voiced[h.Seq] <= maxNameAlone {
			e.Log("bare_miswritten", map[string]any{"seq": h.Seq, "text": text, "voiced_s": e.voiced[h.Seq].Seconds()})
			return
		}
		text = strings.Join(rest, " ")
		if e.replying { // her "Yes?" is under way: the words are her next turn, not dropped as busy
			e.keepAsk = !written && e.wakeAsk // they may still be her name: she goes on listening after their reply
			e.after = strings.TrimSpace(e.after + " " + text)
			e.afterFrom = append(e.afterFrom, e.from)
			e.Log("bare_rest_queued", map[string]any{"seq": h.Seq, "text": text})
			return
		}
	}
	lead := "" // a stop word the transcript's new words lack: theirs too, before them (one turn, all its words)
	if say, ok := e.stopSaid[h.Seq]; ok {
		// a stop word heard over her on the device (StopWord): the transcript's words if they are new, else the word
		delete(e.stopSaid, h.Seq)
		if !e.bargeIn(Novel(text, e.echoOf[h.Seq])) {
			delete(e.echoOf, h.Seq)
			e.Log("stop_word_turn", map[string]any{"seq": h.Seq, "heard": text, "say": say})
			text = say
		} else {
			lead = say
		}
	}
	if said, ok := e.echoOf[h.Seq]; ok {
		// a barge-in over her voice (or an utterance she spoke into): only the words she was
		// not saying are the person's
		delete(e.echoOf, h.Seq)
		if said == "" {
			said = e.said.String() + " " + e.prevSaid
			if !e.bargeIn(Novel(text, said)) {
				e.Log("echo", map[string]any{"seq": h.Seq, "text": text, "overlap": true})
				return
			}
		}
		text = StripEcho(text, said)
		e.Log("echo_stripped", map[string]any{"seq": h.Seq, "heard": h.Text, "kept": text})
	}
	if lead != "" && !hasAll(words(text), words(lead)) {
		text = lead + " " + text
		e.Log("stop_word_lead", map[string]any{"seq": h.Seq, "say": lead})
	}
	if strings.TrimSpace(text) == "" {
		// the transcriber refused what was said to her (awake, or her name in it): she asks for it
		// again, rather than nothing at all (2026-11-26: "Nina, show me the album Nina's gallery.")
		if h.Refused && !e.replying && (e.Attn.Awake() || (h.Seq == e.seq && e.kwsHit != "")) {
			if !e.Attn.Awake() {
				e.Attn.OnUtterance(strings.ToLower(e.nameWord()))
			}
			e.Log("unclear", map[string]any{"seq": h.Seq})
			e.cutNote = e.cfg.Words.Unclear
			e.send("", true)
			e.awakeChanged()
		} else if !h.Refused && strings.TrimSpace(h.Text) == "" && lone && e.Attn.Awake() && !e.replying {
			// her name alone, which the wake word heard and the transcriber wrote nothing of: it had no answer (the
			// user, 2026-12-01). By its sound as when she is asleep, and only with no words at all
			e.Log("name_unwritten", map[string]any{"seq": h.Seq})
			e.cutNote = e.cfg.Words.Named
			e.dispatch(e.calledAs(h.Seq), false)
		}
		return
	}
	if e.notHers(h.Seq, text) || e.phantomName(h.Seq, text) {
		return
	}
	if !e.replying && !e.lastSpoke.IsZero() && time.Since(e.lastSpoke) < lateEcho && len(words(text)) >= 3 &&
		StripEcho(text, e.said.String()+" "+e.prevSaid) == "" {
		// her reply's words, in her order, just after it: its echo, cut into the next utterance
		// by the transcriber (its text arrives late; this utterance's own sound was a click)
		e.Log("late_echo", map[string]any{"seq": h.Seq, "text": text})
		return
	}
	if e.follows[h.Seq] && !e.Attn.Awake() { // her name came just before these words (onVad)
		e.Attn.OnUtterance(strings.ToLower(e.nameWord()) + " " + text)
		e.awakeChanged()
		e.sendWords(text, true)
		return
	}
	if e.stopDone(h.Seq, text, e.cutBy[h.Seq]) {
		return
	}
	e.heardSeq = h.Seq // the utterance's number for what dispatch logs (her screens drop its bubble when ignored)
	e.dispatch(text, false)
	e.heardSeq = 0
}

// phantomName: her name alone ("Nina.", "Hey Nina.") from a sound too short or too long to be
// someone saying it. The transcriber's vocabulary bias writes "Nina" for a knock, a cough or
// speech it can't make out; a spoken name has 0.3–0.7 s of voice, most of it with a pitch.
func (e *Engine) phantomName(seq int, text string) bool {
	var rest []string
	for _, w := range words(text) {
		if !greeting[w] {
			rest = append(rest, w)
		}
	}
	if len(rest) != 1 {
		return false
	}
	if ok, _ := e.Attn.MatchWake(rest[0]); !ok {
		return false
	}
	// a second witness: the transcriber's own interims, where it gave some. With interims and none of them her name
	// in its own words, and her wake word silent, the final's lone name was not heard but supplied (the Pixel,
	// 2026-12-10: 'Hey Teodor' -> interims 'Nao entendi.' and "'Nina'", final 'Nina', woken twice). With no interim at
	// all the sound's shape below decides, as before.
	if n := e.interims[seq]; n > 0 && !e.namedIn[seq] && !e.spotV[seq] {
		e.Log("phantom_name", map[string]any{"seq": seq, "text": text, "interims": n, "why": "no interim wrote it"})
		return true
	}
	v, ok := e.voiced[seq]
	pv, heard := e.pitched[seq], e.heardV[seq]
	// a pitch, or the neural detector's "a voice" (through an echo canceller the pitch tracker can lose a real
	// "Nina": the user, 2026-11-30, two of three dropped were the person calling her), and a name's length of it
	if !ok || v >= minNameVoiced && (v <= maxNameVoiced && pv >= minNamePitched || v <= maxHeardName && heard) {
		return false
	}
	// her own wake word heard the name in this sound, and the transcriber wrote it: two witnesses, whatever the
	// detector counted of its voice (a phone's plain mic, 2026-12-07: a "Nina" scored 0.70 with 0.12 s voiced, was
	// written "Nina", and was dropped: "not always answered but seen")
	if e.spotV[seq] && v <= maxNameVoiced {
		return false
	}
	e.Log("phantom_name", map[string]any{"seq": seq, "text": text, "voiced_s": v.Seconds(), "pitched_s": pv.Seconds(), "heard": heard})
	return true
}

// spotted logs the spotter's keyword in the open utterance (the first).
func (e *Engine) spotted(hit string) {
	if hit == "" {
		return
	}
	if e.kwsHit != "" {
		if fuller(hit, e.kwsHit) { // the same call, heard whole by the second spotter: only what she was called changes
			e.kwsHit = hit
			e.Log("kws_fuller", map[string]any{"seq": e.seq, "keyword": hit})
		}
		return
	}
	e.kwsHit = hit
	e.Log("kws", map[string]any{"seq": e.seq, "keyword": hit, "held": e.holding, "since_start_ms": time.Since(e.uttT).Milliseconds()})
	e.heed() // at once: the music down before the name has ended
	e.Hush("name")
	if w, ok := e.mind.(interface{ Warm(context.Context) }); ok && e.holding {
		w.Warm(e.ctx) // her session opens while the utterance ends (it had closed asleep: ~0.5 s, now and then 5.4)
		if e.cfg.MindLinger > 0 {
			e.closeAsleep() // a name the words then deny: closed again later
		}
	}
}

// heed: she attends from the moment her name is heard (the spotter, before the words are in and she is awake) for as
// long as she is awake; a name the words then deny holds heedWait after its utterance. Its edges are logged
// ("heeding"): the music and her screens' videos stay down while it holds, not up and down with every turn's gap
// (the user, 2026-11-30: "the volume fluctuated on wake/asleep, and from the wake word to awake the music bursts").
func (e *Engine) heed() {
	awake := e.Attn.Peek()
	if awake {
		e.heededSeq = e.seq // the name has woken her: from now on her being awake holds it
	}
	h := awake || e.replying || (e.kwsHit != "" && e.heededSeq != e.seq && (e.open || time.Since(e.uttEnd) < heedWait))
	if h != e.heeding {
		e.heeding = h
		e.Log("heeding", map[string]any{"on": h})
	}
}

// heedWait: how long her name, heard, holds the music down while the words come (and may deny it).
const heedWait = 3 * time.Second

// release: her name was heard in a held utterance: it goes to the transcriber from its start.
func (e *Engine) release() {
	e.ears.Begin(e.seq)
	for _, p := range e.held {
		e.ears.Audio(p)
	}
	e.holding, e.held = false, nil
}

const lateEcho = 10 * time.Second

const minNameVoiced, maxNameVoiced = 250 * time.Millisecond, 2 * time.Second

// maxHeardName: the voice of a lone name the neural detector heard (an echo canceller's residue around it counts)
const maxHeardName = 3 * time.Second

// maxBareName: the voice of a name said alone ("Nina", "Hey Nina"); longer, the words go to the transcriber
// pauseAfterEnd: how long after the person's utterance ends she waits, paused, for its words (the transcriber's final
// comes within ~1.5 s); maxPause: the longest pause however long the sound goes on (a television, a long cough).
const (
	pauseAfterEnd = 2500 * time.Millisecond
	maxPause      = 8 * time.Second
)

// bargeGrace: no pause this long after her reply's first audio (her echo while the canceller adapts)
const bargeGrace = 700 * time.Millisecond

// stopJoin: how long a stop word heard with no utterance open waits for one to open (StopWord): the device's spotter
// hears "Wait" from her microphone's stream, and the endpointer may open only on the words after it, once her voice is
// cut ("Wait, what about the news?": one turn, not "Wait." and a second one)
const stopJoin = time.Second

const maxBareName = 800 * time.Millisecond // names alone: 0.34-0.56 s; "Nina, what time is it?" from Paradee 1.0 s

// maxNameAlone: a sound no longer than this, in which her name was heard, has room for nothing else ("Nina": 0.3-0.6 s).
const maxNameAlone = 600 * time.Millisecond

// lateName: how soon after a name's utterance the words it was for begin, for its late keyword to be theirs.
const lateName = 1500 * time.Millisecond

// bareName: what a bare name is taken to have said (she wakes on it)
const bareName = "Nina"

// programListen: how long she waits, the program audio playing, for the words after her name (Config.ProgramListen);
// listenWords: how long an ended utterance's words may take to come.
const (
	programListen = 15 * time.Second // 8 s was too short with the radio on (the maintainer, 2026-12-05, build 60)
	listenWords   = 2 * time.Second
)

// addressesHer: her name in the words is a call to her: first (after a greeting or a word such as "so" at most), last,
// or set off by a comma or a question or exclamation mark ("…, Nina, what time is it?"). Not: "I told my friend that
// Nina is sleeping".
func (e *Engine) addressesHer(text string) bool {
	ws := words(text)
	lead := 0
	for i, w := range ws {
		if ok, _ := e.Attn.MatchWake(w); ok {
			if i == lead || i == len(ws)-1 {
				return true
			}
			if setOff(text, w) {
				return true
			}
			continue
		}
		if i == lead && (greeting[w] || opener[w]) && lead < 2 {
			lead++
		}
	}
	return false
}

// opener: a word before her name that still makes it a call ("So Nina, …", "And Nina …", "Please Nina …").
var opener = map[string]bool{"so": true, "and": true, "please": true, "well": true, "now": true, "yes": true, "no": true, "dear": true}

// setOff: the word is followed by a comma, a question or an exclamation mark in the text (a vocative).
func setOff(text, w string) bool {
	low := strings.ToLower(text)
	for i := 0; ; {
		j := strings.Index(low[i:], w)
		if j < 0 {
			return false
		}
		k := i + j + len(w)
		if k < len(low) && strings.ContainsRune(",?!", rune(low[k])) {
			return true
		}
		i = k
	}
}

// nameOnly: the words are her name, with a greeting at most ("Hey Nina.").
func (e *Engine) nameOnly(text string) bool {
	for _, w := range words(text) {
		if ok, _ := e.Attn.MatchWake(w); !ok && !greeting[w] {
			return false
		}
	}
	return strings.TrimSpace(text) != ""
}

// a spoken "Nina" is voiced throughout (n-i-n-a): ~0.4 s with a pitch; clicks have none
const minNamePitched = 150 * time.Millisecond

var greeting = map[string]bool{"hey": true, "hi": true, "hello": true, "ok": true, "okay": true, "oh": true}

// weakStopped: a stop word no louder than her echo was heard in seq (StopWord), and the utterance's words have it, not
// hers: it was the person's.
func (e *Engine) weakStopped(seq int, novel []string) bool {
	say, ok := e.weakStop[seq]
	return ok && hasAll(novel, words(say))
}

// checkBarge: words in a tentative utterance that Nina is not saying are the person's.
func (e *Engine) checkBarge(seq int, text string) {
	novel := Novel(text, e.echoSaid(seq))
	if !e.bargeIn(novel) && !e.weakStopped(seq, novel) {
		return
	}
	e.takeBarge(seq, text, novel)
}

// pausedWords: the final words of an utterance she is paused for say something of the person's: one word of theirs
// is enough (not hers, not a filler; the user, 2026-12-19: "When it's recognized as word, it goes straight to her";
// on the Pixel a question over her came back as "How is it?", and she went on). Two are needed while she speaks on.
func (e *Engine) pausedWords(novel []string) bool {
	for _, w := range novel {
		if !isFiller(w) && !e.nameWords[w] {
			return true
		}
	}
	return false
}

// takeBarge: words over her voice are the person's: her voice ends (cut, or the paused voice dropped), the floor theirs.
func (e *Engine) takeBarge(seq int, text string, novel []string) {
	if named, _ := e.Attn.MatchWake(text); e.program && !named { // words over hers while a song plays: its, maybe
		return
	}
	delete(e.tent, seq)
	e.echoOf[seq] = e.said.String() + " " + e.prevSaid
	e.Log("barge_in", map[string]any{"seq": seq, "heard": text, "novel": novel, "replying": e.replying})
	if e.replying || e.duckSeq != 0 {
		e.cutBy[seq] = true
	}
	if e.replying {
		e.cut()
	} else if e.duckSeq != 0 { // her reply's turn over, its voice still paused here: the person's words, not it, go on
		e.duckSeq = 0
		e.spk.Cut()
		if e.Turn.State == fsm.BothS { // she yields: BOTHs →(R,K) USER
			_ = e.Turn.SystemAction('R')
		}
	}
	if !e.replying && seq == e.seq && e.open {
		_ = e.Turn.UserAction('G') // she had finished: the utterance is simply the person's
	}
	if seq == e.seq && !e.open {
		_ = e.Turn.UserAction('R') // it has already ended
	}
}

// pauseTailWords, pauseAheadWords: how much of her, about the pause, can be in the person's utterance as her echo:
// about four seconds of her speech before it (the detector's pre-roll and the moment before the onset), and a few words
// past the speaker's reckoning of what was heard (its position is an estimate, the words' timing a proportion).
const pauseTailWords, pauseAheadWords = 12, 6

// heardTail: her words about the moment she was paused (the speaker's position in her reply, as HeardPart reads it);
// "" when it cannot be told (then all she said stands, as before).
func (e *Engine) heardTail() string {
	sp, ok := e.spk.(interface {
		Position() (time.Duration, time.Duration)
	})
	if !ok {
		return ""
	}
	heard, written := sp.Position()
	if written <= 0 {
		return ""
	}
	said := strings.TrimSpace(e.said.String())
	at := len(strings.Fields(strings.TrimSuffix(HeardPart(said, heard.Seconds()/written.Seconds()), " …")))
	w := strings.Fields(said)
	at = min(at, len(w))
	return strings.Join(w[max(0, at-pauseTailWords):min(len(w), at+pauseAheadWords)], " ")
}

// echoSaid: what of her can be echo in utterance seq: while she is paused for it, only her words heard just before the
// pause (she is silent since: the emulator, 2026-12-19, "What time is it?" said over her paused voice was taken for her
// echo of "what" and "time" earlier in her reply, and she went on); else all she said in this reply and the last.
func (e *Engine) echoSaid(seq int) string {
	if seq == e.duckSeq && e.pauseTail != "" {
		return e.pauseTail
	}
	return e.said.String() + " " + e.prevSaid
}

// StopWord: a word of the interrupter set heard on the device over her voice (her keyword spotter: say is the turn it
// means, "Stop."). While she speaks or is paused it ends her voice at once, the barge-in's taken path, without waiting
// for the transcript (the user, 2026-12-19: "the stop command is weak"; on the Pixel a "Stop" over her came back as
// Hindi "yes", and she resumed). The utterance under way, or ended and not yet transcribed, is the stop's: its final
// decides the words if they are new (the person said more), else the turn is say (StopWord's mark, read in onHeard).
// No utterance: say is the person's turn at once. Her own word, heard as she said it, is her echo (nothing done).
func (e *Engine) StopWord(say string) {
	if say == "" { // her name (the stop set's own word for her)
		say = e.nameWord() + "."
	}
	if !e.replying && e.duckSeq == 0 {
		e.Log("stop_word_idle", map[string]any{"say": say})
		return
	}
	tail := e.heardTail()
	if e.duckSeq != 0 && e.pauseTail != "" {
		tail = e.pauseTail
	}
	if tail == "" {
		tail = e.said.String()
	}
	if Novel(say, tail) == nil && len(words(say)) > 0 && hasAll(words(tail), words(say)) {
		e.Log("stop_word_echo", map[string]any{"say": say})
		return
	}
	seq := e.seq
	pending := e.open || e.tent[seq]
	if pending && e.cfg.OnlyEcho != nil && e.cfg.OnlyEcho() {
		// no louder than her own echo: the spotter may have it from her words ("part way" was heard as "wait": the car,
		// 2026-12-31). The utterance's words decide (weakStopped)
		if e.weakStop == nil {
			e.weakStop = map[int]string{}
		}
		e.weakStop[seq] = say
		e.Log("stop_word_weak", map[string]any{"say": say, "seq": seq})
		return
	}
	e.Log("stop_word", map[string]any{"say": say, "seq": seq, "pending": pending, "replying": e.replying})
	if pending {
		delete(e.tent, seq)
		e.echoOf[seq] = e.said.String() + " " + e.prevSaid
		if e.stopSaid == nil {
			e.stopSaid = map[int]string{}
		}
		e.stopSaid[seq] = say
		e.cutBy[seq] = true
	}
	if e.replying {
		e.cut()
	} else {
		e.duckSeq = 0
		e.spk.Cut()
	}
	switch {
	case !pending: // cut now; the turn once it is clear no utterance of the same sentence opens (joinStop)
		e.stopHoldGen++
		e.stopHold, e.stopHoldEcho = say, e.said.String()+" "+e.prevSaid
		gen := e.stopHoldGen
		time.AfterFunc(stopJoin, func() { e.Ctl <- func(e *Engine) { e.stopUnheld(gen) } })
	case e.open:
		_ = e.Turn.UserAction('G')
	default:
		_ = e.Turn.UserAction('R')
	}
}

// joinStop: an utterance seq opened while a stop word's turn is held (StopWord): the word is that utterance's, as if
// heard in it; its final makes the one turn.
func (e *Engine) joinStop(seq int) {
	if e.stopHold == "" {
		return
	}
	if e.stopSaid == nil {
		e.stopSaid = map[int]string{}
	}
	e.stopSaid[seq], e.echoOf[seq] = e.stopHold, e.stopHoldEcho
	e.cutBy[seq] = true // the held word cut her (StopWord)
	delete(e.tent, seq)
	e.Log("stop_word_joins", map[string]any{"seq": seq, "say": e.stopHold})
	e.stopHold, e.stopHoldEcho = "", ""
}

// stopUnheld: a held stop word's time is up with no utterance joining it: the word alone is the turn.
func (e *Engine) stopUnheld(gen int) {
	if gen != e.stopHoldGen || e.stopHold == "" {
		return
	}
	say := e.stopHold
	e.stopHold, e.stopHoldEcho = "", ""
	if e.stopDone(0, say, true) { // the word cut her (StopWord): no utterance, the device's word alone
		return
	}
	e.dispatch(say, false)
}

// goOnHer: StopDone, her voice stopped by the person just now (stopGoOn) with no program audio playing or hushed: "go
// on" is for her reply, a turn, not for what was playing (there was none: continueCall would put her to sleep).
func (e *Engine) goOnHer() bool {
	return e.cfg.StopDone && !e.stoppedAt.IsZero() && time.Since(e.stoppedAt) < stopGoOn && !e.program && !e.hushProgram
}

// stopGoOn: how long after she was stopped "go on" means her reply
const stopGoOn = 30 * time.Second

// bareStop: the words are a stop or a wait and nothing else: a stop (stopWords, "wait", "hold on", "shut up", or a
// stop word with what only her voice does: "stop talking"), and around it no word but her name and bareAround's
// ("Stop.", "Stop now.", "Wait, please.", "Hold on.", "Okay, stop.", "Stop it.", "That's enough, thanks.", "Be
// quiet.", "No, wait."). "Stop the radio", "stop, what about the news?", "wait, I meant Friday": more. "Okay" alone
// has no stop. The car, 2026-12-30: "Okay, stop." went on as a turn, and her mind called a tool to stop a sound.
func (e *Engine) bareStop(text string) bool {
	ws, stop := words(strings.ReplaceAll(text, "’", "'")), false
	for i := 0; i < len(ws); i++ {
		w, next := ws[i], ""
		if i+1 < len(ws) {
			next = ws[i+1]
		}
		switch {
		case (w == "hold" && next == "on") || (w == "shut" && next == "up"):
			stop = true
			i++
		case stopWords[w] || w == "wait":
			stop = true
			if stopWords[w] && herDoing[next] { // "stop talking": only her voice does that
				i++
			}
		case (w == "all" && next == "right") || (w == "thank" && next == "you"):
			i++
		case bareAround[w]:
		default:
			if ok, _ := e.Attn.MatchWake(w); !ok {
				return false
			}
		}
	}
	return stop
}

// bareAround: the words a bare stop may have around it (bareStop): "all right" and "thank you" are taken as pairs.
// herDoing: what a stop word stops that only her voice does.
var (
	bareAround = map[string]bool{"okay": true, "ok": true, "alright": true, "right": true, "so": true, "well": true,
		"now": true, "no": true, "yes": true, "oh": true, "ah": true, "hey": true, "please": true, "just": true,
		"thanks": true, "that's": true, "is": true, "be": true, "it": true, "that": true}
	herDoing = map[string]bool{"talking": true, "reading": true, "speaking": true}
)

// stopDone: StopDone's case, seq's words (seq 0: the device's word alone) a bare stop that cut her voice, nothing
// playing or hushed for the talk: done (stop_done). No turn, no tool, no word of hers: the floor free, she awake and
// listening; the cut's note (how far she was heard) stays for her next turn. Else false: the words go on as a turn.
func (e *Engine) stopDone(seq int, text string, cut bool) bool {
	if !e.cfg.StopDone || !cut || e.program || e.hushProgram {
		return false
	}
	if !e.bareStop(text) { // a turn: her mind is told her voice is already stopped (StopCut), for forms bareStop lacks
		delete(e.cutBy, seq)
		e.cutNote += e.cfg.Words.StopCut
		return false
	}
	delete(e.cutBy, seq)
	e.stoppedAt = time.Now()
	e.Log("stop_done", map[string]any{"seq": seq, "text": text, "why": "it cut her voice: the stop button by voice"})
	if (!e.open || seq == e.seq) && (e.Turn.State == fsm.User || e.Turn.State == fsm.BothS) { // no other utterance open
		_ = e.Turn.UserAction('R')
	}
	e.Attn.Touch()
	e.awakeChanged()
	return true
}

// hasAll: every word of want is in have.
func hasAll(have, want []string) bool {
	in := map[string]bool{}
	for _, w := range have {
		in[w] = true
	}
	for _, w := range want {
		if !in[w] {
			return false
		}
	}
	return true
}

// unduck: she goes on from where she stopped, after a pause for seq that was not a barge-in (no words, her own echo, or
// the pause's bound): the free floor again, her narration where it was.
func (e *Engine) unduck(seq int, why string) {
	if e.duckSeq != seq || seq == 0 {
		return
	}
	e.duckSeq = 0
	if p, ok := e.spk.(interface{ Pause(bool) }); ok {
		p.Pause(false)
		e.Log("barge_resume", map[string]any{"seq": seq, "why": why, "paused_ms": time.Since(e.pausedAt).Milliseconds()})
	}
	if e.Turn.State == fsm.BothS { // a failed interruption: the person withdrew, BOTHs →(K,R) SYSTEM (N09-1071)
		_ = e.Turn.UserAction('R')
	}
}

// cut is the local barge-in: the speaker stops now, the rest of the turn is dropped, the floor
// goes to the person (SYSTEM →(K,G) BOTHs →(R,K) USER), and the next turn tells the mind
// what was heard of its reply.
func (e *Engine) cut() {
	e.duckSeq = 0
	heard, written := e.spk.Cut()
	e.mind.Cancel(e.turnID)
	e.retryNotes()
	frac := 0.0
	if written > 0 {
		frac = heard.Seconds() / written.Seconds()
	}
	said := strings.TrimSpace(e.said.String())
	if part := HeardPart(said, frac); said != "" {
		e.cutNote = fmt.Sprintf("(You were interrupted; the person heard only: \"%s\")\n", part)
	}
	e.Log("cut", map[string]any{"heard_s": heard.Seconds(), "written_s": written.Seconds(), "said": said})
	e.replying, e.mindDone = false, false
	e.speaking.Store(0)
	_ = e.Turn.UserAction('G')
	_ = e.Turn.SystemAction('R')
	e.lastSpoke = time.Now()
}

// dispatch is the attention gate, then the turn. typed lines skip the name check.
func (e *Engine) dispatch(text string, typed bool) {
	if !e.Attn.Awake() {
		if ok, _ := e.Attn.MatchWake(text); !ok && !typed {
			e.Log("asleep_ignored", map[string]any{"text": text, "seq": e.heardSeq})
			return
		}
		if !typed && !e.addressesHer(text) { // her name in a sentence about her is not a call (the Pixel, 2026-12-05: "I
			// told my friend that Nina is sleeping" woke her)
			e.Log("asleep_ignored", map[string]any{"text": text, "why": "her name, not addressed", "seq": e.heardSeq})
			return
		}
		if !typed && e.continueCall(text) { // "Nina, continue playing": what was playing goes on; she sleeps on
			e.Continue("asked")
			return
		}
		e.Hush("name")
		e.hushAwake = true // a call she takes: the exchange ends when she sleeps again
		e.Attn.OnUtterance(text)
		e.awakeChanged()
		e.sendWords(text, true)
		return
	}
	named, _ := e.Attn.MatchWake(text)
	listened := e.listening
	if listened { // the words her name announced: the window is used
		e.listening = false
		e.listenGen++
	}
	// A wake by hand (Wake: the mic tapped, a line typed) is the person turning to her: its window counts while a
	// program plays too, and so does a stop for the program audio said to her awake (stopCall), which the interim
	// words already took for one (the car, 2026-12-29: the mic tapped over the music, "Stop music please." was put
	// aside as the song's and the music played on).
	addressed := time.Now().Before(e.addressed)
	followUp := listened || e.program && (e.wakeAsk || addressed || e.stopCall(text)) ||
		!e.program && (e.cfg.FollowUp == 0 || (!e.lastSpoke.IsZero() && time.Since(e.lastSpoke) < e.cfg.FollowUp) ||
			addressed || e.asking())
	if !named && !followUp && !typed {
		if e.program {
			e.Log("program_aside", map[string]any{"text": text})
			return
		}
		e.Log("aside", map[string]any{"text": text, "since_spoke_s": time.Since(e.lastSpoke).Seconds()})
		return
	}
	// a sleep phrase meant for her ("go to sleep" with her name, or in the conversation) puts
	// her to sleep after this reply; attention takes it only with the name, so it is given
	if !named {
		e.Attn.OnUtterance(strings.ToLower(e.nameWord()) + " " + text)
	} else {
		e.Attn.OnUtterance(text)
	}
	if !typed && e.continueCall(text) && !e.goOnHer() { // "continue playing": she goes to sleep and what was playing goes on (it plays only
		// while she sleeps: awake, she would take its words for the person's), no turn for it
		e.mind.Context(e.cfg.Words.Continued)
		if !e.replying {
			e.hushSleep("continue_asked")
		}
		e.Continue("asked")
		return
	}
	if !typed {
		e.Hush("turn")
	}
	e.told = e.awake && !e.Attn.Awake() // a sleep phrase (her screens close what they show; a timeout leaves it)
	e.sendWords(text, named || typed)   // first: a sleep phrase's goodbye is a reply, and her session stays for it
	e.awakeChanged()                    // closed after the goodbye has played (finishReply)
}

// sendWords is the person's words to the mind: while she still replies, they are queued and her next
// turn (joined in order), not dropped as busy. A paragraph the endpointer cut at its pauses lost every
// piece after the first (the Fire 7, 2026-11-28: only "an alarm at 8:00" of a narrated paragraph).
// While program audio plays, words without her name are dropped instead: they may be a song's.
func (e *Engine) sendWords(text string, named bool) {
	if e.replying && strings.TrimSpace(text) != "" {
		if e.program && !named && !e.wakeAsk {
			e.Log("program_busy", map[string]any{"text": text})
			return
		}
		e.after = strings.TrimSpace(e.after + " " + text)
		e.afterFrom = append(e.afterFrom, e.from)
		e.Log("busy_queued", map[string]any{"text": text, "queued": e.after})
		return
	}
	e.wakeAsk = e.nameOnly(text)
	e.send(text, true)
}

// send gives the floor to SYSTEM and the turn to the mind.
// Her own sentences when no answer came and the host has none: the last resort. UnreachableWords: her mind cannot be
// reached or would not answer; NoReplyWords: nothing that can be said came of a turn; UnsureWords: the same, after a
// tool was called (its deed may be done: words that ask for it again would do it twice).
const (
	UnreachableWords = "Sorry, I can't reach my voice right now."
	NoReplyWords     = "Sorry, I have no answer to that just now."
	UnsureWords      = "Sorry, I can't tell you how that went."
)

// noAnswer is the one owner of what is said when a person's turn has no answer, whatever the mind: the reason by its
// type, the host asked once for the words, her own sentence where it gives none. False: nothing is said (a turn no person
// started, a reply that began).
func (e *Engine) noAnswer(why live.NoAnswer, err error) bool {
	if !e.byPerson || strings.TrimSpace(e.said.String()) != "" {
		return false
	}
	called := e.toolCalls > 0
	words, asked := "", false
	if f := e.cfg.NoAnswer; f != nil {
		words, asked = f(why, called, err)
	}
	if !asked {
		switch why {
		case live.NoAnswerTimeout, live.NoAnswerWordless:
			if f := e.cfg.NoReply; f != nil {
				words = f(called)
			}
		default:
			if f := e.cfg.Unreachable; f != nil {
				words = f(err)
			}
		}
	}
	if words = strings.TrimSpace(words); words == "" {
		switch {
		case called:
			words = UnsureWords
		case why == live.NoAnswerTimeout || why == live.NoAnswerWordless:
			words = NoReplyWords
		default:
			words = UnreachableWords
		}
	}
	e.Log("no_reply_words", map[string]any{"why": string(why), "called": called})
	e.say(words)
	return true
}

func (e *Engine) send(text string, byPerson bool) {
	if e.replying {
		e.Log("busy", map[string]any{"text": text})
		return
	}
	if err := e.Turn.SystemAction('G'); err != nil {
		e.Log("floor_refused", map[string]any{"err": err.Error(), "text": text})
		return
	}
	e.narrFloor = false // her explanation's floor, if it held it, is the reply's now (cut below, not released)
	note := e.cutNote   // for her, not the person's words: the log's "context", not its "text" (her screens draw the text)
	turn := note + text
	e.cutNote = ""
	e.cutNarration("reply") // her main session has the floor first: her explanation's reading stops
	e.beginReply()
	e.byPerson = byPerson
	ctx := live.WithToolTurnWords(e.ctx, text)
	if byPerson {
		ctx = live.WithByPerson(ctx)
	}
	id, err := e.mind.Turn(ctx, turn)
	if err != nil {
		e.Log("mind_error", map[string]any{"err": err.Error(), "by_person": byPerson})
		if !e.noAnswer(live.WhyNoAnswer(err), err) {
			e.finishReply()
		}
		return
	}
	e.turnID = id
	e.sentT = time.Now()
	d := map[string]any{"turn": id, "text": text, "after_end_ms": time.Since(e.uttEnd).Milliseconds()}
	if e.missedNow {
		d["missed_start"] = true
	}
	if note != "" {
		d["context"] = strings.TrimSpace(note)
	}
	if e.from.ok && strings.TrimSpace(text) != "" {
		d[FromField] = e.from.deg
	}
	e.Log("turn", d)
}

func (e *Engine) beginReply() {
	if e.open && !e.tent[e.seq] {
		// an utterance still open when she takes the floor will carry her voice: what it
		// heard is checked against what she said, like a barge-in's
		e.echoOf[e.seq] = ""
	}
	e.replying, e.mindDone, e.audioOut = true, false, false
	e.whole, e.cutShort, e.timedOut = false, false, false
	e.shownT = time.Time{}
	e.newsT, e.heardT = time.Now(), time.Time{}
	e.notePlayed = false
	e.toolUsed, e.nudged, e.nudgeNext = false, e.nudgeNext, false
	e.toolCalls, e.toolQuiet, e.wordless, e.failed = 0, 0, false, nil
	e.sentT, e.firstT = time.Now(), time.Time{}
	if s := strings.TrimSpace(e.said.String()); s != "" {
		e.prevSaid = s
	}
	e.said.Reset()
	e.localBuf.Reset()
}

// say is a local phrase (TTS), used when the mind cannot be reached: the local voice, else the fallback.
func (e *Engine) say(text string) {
	tts := e.tts
	if tts == nil {
		tts = e.cfg.Fallback
	}
	if tts == nil {
		e.shownSay(text)
		return
	}
	pcm, err := tts.Say(text)
	if err != nil {
		e.Log("tts_error", map[string]any{"err": err.Error()})
		e.shownSay(text)
		return
	}
	e.said.WriteString(text)
	e.out(pcm)
	e.mindDone = true
	if !e.spk.Finish() {
		e.finishReply()
	}
}

// shownSay: her own words with no voice to say them: shown, as a reply's (her screens draw "said"; reply_done carries
// them), and the reply ends.
func (e *Engine) shownSay(text string) {
	e.said.WriteString(text)
	e.Log("said", map[string]any{"text": text})
	e.finishReply()
}

func (e *Engine) out(pcm []byte) {
	if e.cfg.Silent {
		return // shown, not played: the reply ends when the mind's turn does
	}
	if !e.audioOut {
		e.audioOut, e.firstT = true, time.Now()
		e.speaking.Store(e.firstT.UnixMilli())
		e.Log("first_audio", map[string]any{"after_turn_ms": e.firstT.Sub(e.sentT).Milliseconds(),
			"after_end_ms": e.firstT.Sub(e.uttEnd).Milliseconds()})
	}
	e.spk.Write(pcm)
}

// ---- the voice -----------------------------------------------------------------------

func (e *Engine) onMind(m live.MindEvent) {
	if !e.replying || m.Turn != e.turnID {
		return // an earlier turn's tail
	}
	e.newsT = time.Now()
	switch m.Kind {
	case live.MindAudio:
		if !e.cfg.LocalVoice {
			e.out(m.PCM)
		}
	case live.MindSaid:
		e.said.WriteString(m.Text)
		if e.shown() {
			e.shownT = time.Now()
		}
		e.Log("said", map[string]any{"text": m.Text})
		if e.cfg.LocalVoice {
			e.localBuf.WriteString(m.Text)
			e.speakLocal(false)
		}
	case live.MindTool:
		e.toolUsed = true
		e.toolCalls++
		e.Log("mind_tool", map[string]any{"name": m.Text})
	case live.MindToolQuiet:
		e.toolQuiet++
		e.Log("mind_tool_quiet", map[string]any{"name": m.Text})
	case live.MindInterrupted:
		e.cutShort = true
		e.Log("mind_interrupted", nil)
	case live.MindWordless:
		e.wordless = true
	case live.MindFailed:
		e.failed = m.Err
	case live.MindDone, live.MindClosed:
		if m.Kind == live.MindClosed {
			e.Log("mind_closed", map[string]any{"err": m.Text})
			if m.Err != nil && !e.audioOut && strings.TrimSpace(e.said.String()) == "" {
				e.failed = m.Err // the session broke with nothing of hers: as a text mind's failure
			}
		}
		if e.cfg.LocalVoice {
			e.speakLocal(true)
		}
		e.mindDone = true
		e.whole = m.Kind == live.MindDone && !e.cutShort
		if err := e.failed; err != nil {
			e.failed, e.whole, e.toolUsed = nil, false, false // nothing of hers came: no delivery, and no follow-up to wait for
			if e.noAnswer(live.WhyNoAnswer(err), err) {
				return
			}
		}
		if e.wordless {
			e.wordless = false
			if e.noAnswer(live.NoAnswerWordless, nil) {
				return
			}
		}
		if !e.spk.Finish() {
			e.finishReply() // nothing was played
		}
	}
}

// speakLocal sends whole sentences of the transcript to TTS (all of it when flush).
func (e *Engine) speakLocal(flush bool) {
	s := e.localBuf.String()
	cut := strings.LastIndexAny(s, ".?!")
	if flush {
		cut = len(s) - 1
	}
	if cut < 0 || strings.TrimSpace(s[:cut+1]) == "" {
		return
	}
	text := s[:cut+1]
	e.localBuf.Reset()
	e.localBuf.WriteString(s[cut+1:])
	pcm, err := e.tts.Say(strings.TrimSpace(text))
	if err != nil {
		e.Log("tts_error", map[string]any{"err": err.Error()})
		return
	}
	e.out(pcm)
}

func (e *Engine) onSpkDone(played bool) {
	if e.swallowDone > 0 { // a cut reading's player ending
		e.swallowDone--
		return
	}
	if e.narrFinish { // her explanation played out
		e.narrEnd(played)
		return
	}
	if !e.replying || !e.mindDone {
		return // a cut reply's player exiting
	}
	e.notePlayed = played
	e.finishReply()
}

// finishReply: the reply has been played; SYSTEM releases the floor.
func (e *Engine) finishReply() {
	wasNote := len(e.notesInTurn) > 0
	if wasNote {
		visible := e.shown() && strings.TrimSpace(e.said.String()) != ""
		// a shown reply's text is its delivery: one the timeout ended after its text stopped coming was
		// read, and is not said again (2026-12-10: a silent note's long reply, shown whole, was given up at
		// 10 s and said 7 times); a reply with nothing shown is retried
		if e.whole && (e.notePlayed || visible) || e.timedOut && visible {
			e.notesInTurn = nil
			e.noteRetryDelay = 0
		} else {
			e.retryNotes()
		}
	}
	e.replying = false
	e.speaking.Store(0)
	_ = e.Turn.SystemAction('R')
	e.Attn.Touch()
	e.lastSpoke = time.Now()
	total := time.Since(e.sentT)
	e.doneT = time.Now()
	e.Log("reply_done", map[string]any{"said": strings.TrimSpace(e.said.String()), "audio": e.audioOut, "total_s": total.Seconds()})
	if e.audioOut { // her voice played it: the reply reached the person (a screen that draws it says so itself: "shown")
		e.Log("delivered", map[string]any{"said": strings.TrimSpace(e.said.String()), "by": "voice"})
	}
	e.awakeChanged()
	if t := e.after; t != "" {
		keep := e.keepAsk
		e.after, e.keepAsk = "", false
		e.from, e.afterFrom = together(e.afterFrom...), nil
		e.dispatch(t, false)
		e.from = heading{}
		if keep && e.replying {
			e.wakeAsk = true
		}
		return
	}
	// words and no sound (the user's test, 2026-12-01: "Yes?" was shown and not heard; the mind's usage had no reply
	// tokens): once, the mind says it again, in its own voice and language. Its tools are done already
	if said := strings.TrimSpace(e.said.String()); !wasNote && e.cfg.Spoken && e.whole && said != "" && !e.audioOut && !e.cfg.Silent && !e.cfg.LocalVoice &&
		!e.nudged && !e.open && e.Attn.Awake() {
		e.Log("silent_reply", nil)
		e.cutNote = fmt.Sprintf("(Your last reply had no sound, and the person did not hear it. Say it again aloud, in the same words: %q. Use no tool for it.)\n", said)
		e.nudgeNext = true
		e.send("", false)
		return
	}
	// a tool called and nothing said (pero, 2026-11-26: the model closed its turn after the screen
	// tool's result, silent): once, she says what she did; not over the person, not asleep
	// silent by right: every call quiet and nothing said: the model is told so with the next turn (its empty reply is
	// no example to follow), and nothing is asked of it now
	if !wasNote && e.toolUsed && e.toolQuiet == e.toolCalls && strings.TrimSpace(e.said.String()) == "" && e.mind != nil {
		e.mind.Context(e.cfg.Words.ToolQuiet)
	}
	if !wasNote && e.toolUsed && e.toolQuiet < e.toolCalls && !e.nudged && !e.audioOut && strings.TrimSpace(e.said.String()) == "" && !e.open && e.Attn.Awake() {
		e.Log("silent_after_tool", nil)
		e.cutNote = e.cfg.Words.ToolSilent
		e.nudgeNext = true
		e.send("", false)
	}
	if e.program && !e.replying && e.Attn.Awake() {
		if e.wakeAsk {
			e.programListen()
			return
		}
		e.programRest()
	}
}

// programListen: her "Yes?" to her name alone has played over the program audio; she stays awake for the words the
// name was for. An utterance that began over her "Yes?" is the person's (its words after hers: echoOf). The first
// turn taken ends the window (asleep after its reply, as always while the program plays); none: asleep after it.
func (e *Engine) programListen() {
	d := e.cfg.ProgramListen
	if d <= 0 {
		d = programListen
	}
	e.listening, e.listenAt = true, time.Now()
	e.listenGen++
	e.Log("program_listen", map[string]any{"for_s": d.Seconds()})
	if e.tent[e.seq] { // spoken over her "Yes?": the person's, not her echo
		delete(e.tent, e.seq)
		delete(e.outlast, e.seq)
		e.echoOf[e.seq] = e.said.String() + " " + e.prevSaid
		_ = e.Turn.UserAction('G')
		if !e.open {
			_ = e.Turn.UserAction('R')
		}
		e.Log("listen_adopted", map[string]any{"seq": e.seq, "open": e.open})
	}
	e.listenCheck(e.listenGen, d)
}

// listenCheck: the window's end; an utterance still open, or one ended whose words are not in yet, waits for them.
func (e *Engine) listenCheck(gen int, d time.Duration) {
	time.AfterFunc(d, func() {
		e.Ctl <- func(e *Engine) {
			if gen != e.listenGen || !e.listening {
				return
			}
			if e.open || (e.uttEnd.After(e.listenAt) && time.Since(e.uttEnd) < listenWords) ||
				(e.interimSeq != 0 && e.interimAt.After(e.listenAt) && time.Since(e.interimAt) < listenWords) { // words heard, their final to come
				e.listenCheck(gen, 500*time.Millisecond)
				return
			}
			e.listening = false
			if e.program && !e.replying && e.Attn.Awake() {
				e.Log("program_listen_over", nil)
				e.programRest()
			}
		}
	})
}

// Program: program audio plays (on) or not. On while she is awake and silent, she sleeps now; while she replies,
// after the reply ("Playing jazz." is said, then she sleeps). Her name wakes her, as always.
func (e *Engine) Program(on bool) {
	if e.program == on {
		return
	}
	e.program = on
	e.listening = false
	e.listenGen++
	e.Log("program", map[string]any{"on": on})
	if on { // she knows it (Pascal, 2026-11-29: "Anything else?" and then asleep: the answer needed her name)
		e.mind.Context(e.cfg.Words.ProgramOn)
	} else {
		e.mind.Context(e.cfg.Words.ProgramOff)
	}
	if on && !e.replying && !e.open && e.Attn.Awake() {
		e.programRest()
	}
}

// programRest: asleep because program audio plays, not told: her screens keep what they show (the video).
func (e *Engine) programRest() {
	e.Attn.State = attention.Asleep
	e.listening, e.wakeAsk, e.keepAsk = false, false, false
	e.listenGen++
	e.addressed = time.Time{}
	e.told = false
	e.Log("program_sleep", nil)
	e.awakeChanged()
}

// ---- notes from SOURCES ----------------------------------------------------------------

func (e *Engine) onNote(n Note) {
	knob := !n.Ask && (e.cfg.Knob == Off || n.Level < Urgent && n.Level < e.cfg.Knob) // a question is not narration
	if knob || n.Level < Urgent && !e.Attn.Awake() && !n.Asleep {
		e.Log("note_filtered", map[string]any{"level": n.Level.String(), "text": n.Text, "awake": e.Attn.Awake(), "asleep_mark": n.Asleep, "ask": n.Ask})
		if km, ok := e.mind.(keyedMind); ok && n.Key != "" {
			km.ContextKey(n.Key, n.Text) // not spoken, still known, until it is withdrawn
		} else {
			e.mind.Context(n.Text) // not spoken, still known
		}
		return
	}
	e.pending = append(e.pending, n)
	e.Log("note_queued", map[string]any{"level": n.Level.String(), "text": n.Text, "asleep_mark": n.Asleep, "awake": e.Attn.Awake()})
}

// Withdraw takes back the notes with the host's key (Note.Key): those waiting, those of a turn that would be retried
// (one being said goes on, and is not said again), and the silent line one became when filtered.
func (e *Engine) Withdraw(key string) {
	if key == "" {
		return
	}
	keep := func(ns []Note) []Note {
		return slices.DeleteFunc(ns, func(n Note) bool { return n.Key == key })
	}
	before := len(e.pending) + len(e.notesInTurn)
	e.pending, e.notesInTurn = keep(e.pending), keep(e.notesInTurn)
	if km, ok := e.mind.(keyedMind); ok {
		km.ContextKey(key, "")
	}
	e.Log("note_withdrawn", map[string]any{"key": key, "notes": before - len(e.pending) - len(e.notesInTurn)})
}

// tryNote: a NOTE takes a free floor (transition 5, G from FREE), never the person's. An
// urgent one goes as soon as the floor is free; the others wait NoteGap, the person's chance
// to go on.
func (e *Engine) tryNote() {
	if len(e.pending) == 0 || e.replying || e.open || !e.isFree() || time.Now().Before(e.noteRetryAt) {
		return
	}
	if e.hearer == HearField { // the person dictates: a note waits, and is said when dictation is over
		return
	}
	n := e.pending[0]
	for _, p := range e.pending[1:] {
		n.Level = max(n.Level, p.Level)
	}
	if n.Level < Urgent && time.Since(e.freeT) < e.cfg.NoteGap {
		return
	}
	// what came together is said together: one turn for all that waits
	if len(e.pending) > 1 {
		var ts []string
		for _, p := range e.pending {
			ts = append(ts, p.Text)
		}
		n.Text = strings.Join(ts, "\n")
	}
	if err := e.Turn.SystemAction('G'); err != nil {
		return
	}
	e.notesInTurn, e.pending = e.pending, nil
	e.beginReply()
	e.byPerson = false
	turn := fmt.Sprintf("NOTE (%s): %s", n.Level, n.Text)
	id, err := e.mind.Turn(e.ctx, turn)
	if err != nil {
		e.Log("mind_error", map[string]any{"err": err.Error()})
		e.finishReply()
		return
	}
	e.turnID = id
	e.sentT = time.Now()
	e.uttEnd = e.sentT
	e.Log("turn", map[string]any{"turn": id, "text": turn, "note": true})
}

// Keep a note until the response is delivered. A short delay keeps failed connections from
// immediately taking the floor again and gives a person a chance to keep speaking.
func (e *Engine) retryNotes() {
	if len(e.notesInTurn) == 0 {
		return
	}
	e.noteRetryDelay = min(30*time.Second, max(time.Second, 2*e.noteRetryDelay))
	e.Log("note_retry", map[string]any{"count": len(e.notesInTurn), "retry_s": e.noteRetryDelay.Seconds()})
	e.pending = append(e.notesInTurn, e.pending...)
	e.notesInTurn = nil
	e.noteRetryAt = time.Now().Add(e.noteRetryDelay)
}

// ---- typed lines, the clock -------------------------------------------------------------

// onTyped: "/note LEVEL text" is a NOTE; "/say text" is spoken verbatim; anything else is the
// person's words (meant for Nina).
func (e *Engine) onTyped(t string) {
	t = strings.TrimSpace(t)
	switch {
	case t == "":
	case strings.HasPrefix(t, "/note "):
		f := strings.SplitN(t, " ", 3)
		lv, ok := ParseLevel(f[1])
		if !ok || len(f) < 3 {
			e.Log("typed_error", map[string]any{"line": t})
			return
		}
		e.onNote(Note{Level: lv, Text: f[2]})
	case strings.HasPrefix(t, "/say "):
		e.Wake() // her explanation: the person may answer it, by voice
		e.Narrate(strings.TrimPrefix(t, "/say "))
	default:
		if e.replying {
			e.cut()
		}
		if e.Turn.State != fsm.User {
			_ = e.Turn.UserAction('G')
		}
		_ = e.Turn.UserAction('R')
		e.uttEnd = time.Now()
		e.Log("typed", map[string]any{"text": t})
		e.Wake() // typing to her is talking to her (the user, 2026-11-24): awake for the follow-up, by voice too
		e.dispatch(t, true)
	}
}

// lateHit: her name alone, asleep, whose keyword comes only after its utterance has ended (nameShape): she wakes to
// it, as at the end of one whose keyword was in time. Too late for that, the score it reached is logged.
func (e *Engine) lateHit() {
	l, ok := e.cfg.Spotter.(lateHearer)
	if !e.nameShape || !ok || e.open || e.replying || e.Attn.Awake() {
		return
	}
	since := time.Since(e.uttEnd)
	hit, peak := l.Late()
	switch {
	case since > lateName:
		e.nameShape = false
		e.Log("name_unheard", map[string]any{"seq": e.seq, "peak": peak, "program": e.program})
	case hit != "":
		e.nameShape = false
		e.Log("name_late", map[string]any{"seq": e.seq, "keyword": hit, "peak": peak, "after_end_ms": since.Milliseconds(), "program": e.program})
		e.cutNote = e.cfg.Words.Woken
		e.dispatch(e.calledBy(hit), false)
	}
}

// shown: her replies are shown, not played (her sound off, or a mind without a voice): their text is the reply
func (e *Engine) shown() bool { return e.cfg.Silent || !e.cfg.Spoken && !e.cfg.LocalVoice }

func (e *Engine) onTick() {
	e.lateHit()
	e.dictationTick()
	if e.replying && !e.mindDone && e.cfg.ReplyTimeout > 0 {
		since := e.sentT // a shown reply's text still coming is its reply under way, as audio is a played one's
		if e.shownT.After(since) {
			since = e.shownT
		}
		waited, expired := time.Since(since), false
		if mind, ok := e.mind.(expiringMind); ok {
			budget := e.cfg.ReplyTimeout
			if e.audioOut {
				budget = 0
			}
			waited, expired = mind.Expire(e.turnID, since, budget)
		} else if !e.audioOut && waited > e.cfg.ReplyTimeout {
			e.mind.Cancel(e.turnID)
			e.mind.Close()
			expired = true
		}
		if expired {
			e.timedOut = true
			e.Log("no_reply", map[string]any{"waited_s": waited.Seconds()})
			if e.audioOut {
				e.spk.Cut()
			}
			e.toolUsed = false // no answer at all, not a silent one: no follow-up to wait for as well
			if !e.noAnswer(live.NoAnswerTimeout, nil) {
				e.finishReply()
			}
		}
	}
	e.stalled()
	if e.asking() { // her question open: no sleep for want of a turn (asleep, a touch wakes nothing)
		e.Attn.Touch()
	}
	e.awakeChanged()
	e.maybeContinue()
}

// defaultReplySilence: how long a reply that has begun may say nothing new with nothing left to hear.
// heardOut: a reply is heard to its end when less than this of it is left (her speaker counts what it played piece
// by piece, 20 ms each, and rounds each down: what is heard stays a hair under what was written for ever).
const (
	defaultReplySilence = 8 * time.Second
	heardOut            = 50 * time.Millisecond
)

// stalled: a reply whose sound began, and then her mind sent nothing more: no sound, no words, no call, no end. The
// reply timeout does not see it (it ends a reply that never began), so she held the floor silent until the person's
// next words cut her (a rehearsal of 25 December 2026: 0.82 s of sound, then 40 s of nothing). After
// ReplySilence with nothing new from her mind AND nothing of what it sent still to be heard, the reply is ended as
// cut: her speaker is stopped, her mind's turn retired as a timeout retires it, the floor released, and her log
// says why (reply_stalled). The silence counts from the later of the two, so a long answer that came in bursts
// ahead of her speaker, or one with pauses under the bound, is not cut; a speaker that is held (paused) is not
// silent; a tool that runs has its own deadline (the mind's Expire), and after its result the silence counts from
// there. Nothing is told to her mind about it.
func (e *Engine) stalled() {
	bound := e.cfg.ReplySilence
	if bound == 0 {
		bound = defaultReplySilence
	}
	if !e.replying || e.mindDone || !e.audioOut || bound < 0 {
		return
	}
	now := time.Now()
	if sp, ok := e.spk.(interface {
		Position() (time.Duration, time.Duration)
	}); ok {
		if heard, written := sp.Position(); written-heard > heardOut {
			e.heardT = now
		}
	}
	since := e.newsT
	if e.heardT.After(since) {
		since = e.heardT
	}
	waited, expired := now.Sub(since), false
	if mind, ok := e.mind.(expiringMind); ok {
		waited, expired = mind.Expire(e.turnID, since, bound)
	} else if waited > bound {
		e.mind.Cancel(e.turnID)
		e.mind.Close()
		expired = true
	}
	if !expired {
		return
	}
	heard, written := e.spk.Cut()
	e.cutShort = true
	e.Log("reply_stalled", map[string]any{"silent_s": waited.Seconds(), "heard_s": heard.Seconds(), "written_s": written.Seconds(),
		"said": strings.TrimSpace(e.said.String()), "why": "her mind sent nothing more after her reply's sound began"})
	e.toolUsed = false // as after a timeout: no follow-up to wait for as well
	e.finishReply()
}

func (e *Engine) awakeChanged() {
	if a := e.Attn.Awake(); a != e.awake {
		e.awake = a
		d := map[string]any{"awake": a}
		if !a && e.told {
			d["told"] = true
		}
		e.Log("attention", d)
		e.ecSync() // asleep, the floor not hers: her echo canceller unloaded
	}
	e.told = false
	if e.awake {
		e.linger++ // a close armed while asleep: not any more
		return
	}
	if !e.replying {
		e.closeAsleep()
	}
}

// closeAsleep: asleep and her goodbye played: her session is closed (the Live API has no sleep),
// after cfg.MindLinger; a wake or an urgent NOTE resumes it with its handle, the conversation's
// context intact.
func (e *Engine) closeAsleep() {
	e.linger++
	n := e.linger
	shut := func(e *Engine) {
		if n == e.linger && !e.Attn.Awake() && !e.replying && e.mind.Connected() {
			e.mind.Close()
			e.Log("mind_closed_asleep", nil)
		}
	}
	if e.cfg.MindLinger <= 0 {
		shut(e)
		return
	}
	time.AfterFunc(e.cfg.MindLinger, func() { e.Ctl <- shut })
}

// ---- control (plugins) ----------------------------------------------------------------

// Status is the snapshot plugins read (any goroutine).
type Status struct {
	Floor    string
	Awake    bool
	Heeding  bool // awake, or her name just heard (heed)
	Hearing  bool
	Replying bool
	Speaking bool
	Mind     bool
	Pending  int
	// Dictating: what is heard is text for a field, not a word to her; HeardNone: nobody hears (dictation.go)
	Dictating bool
	HeardNone bool
}

func (e *Engine) Status() Status { return e.status.Load().(Status) }

// tellStatus: her status as it is now, for whoever reads it (Status).
func (e *Engine) tellStatus() {
	e.status.Store(Status{Floor: string(e.Turn.State), Awake: e.Attn.Peek(), Hearing: e.open, Heeding: e.heeding,
		Replying: e.replying, Speaking: e.sounding(), Mind: e.mind.Connected(), Pending: len(e.pending),
		Dictating: e.hearer == HearField, HeardNone: e.hearer == HearNobody})
}

// sounding: her voice is heard now: a reply's audio under way and not paused for a voice over hers (her card's mouth
// follows it: the Pixel, 2026-12-19, "when she stops/pauses her lips still moving")
func (e *Engine) sounding() bool { return e.speaking.Load() != 0 && e.duckSeq == 0 }

// Do runs f in the dialog's goroutine and waits for it.
func (e *Engine) Do(f func(*Engine)) {
	done := make(chan struct{})
	e.Ctl <- func(e *Engine) { f(e); close(done) }
	<-done
}

// Wake: awake, and the next utterance is meant for her without her name.
func (e *Engine) Wake() {
	if !e.Attn.Awake() {
		e.Attn.OnUtterance(strings.ToLower(e.nameWord())) // the wake word, as if said
	}
	e.Attn.Touch()
	e.addressed = time.Now().Add(max(e.cfg.FollowUp, 8*time.Second))
	e.Log("wake", nil)
	e.awakeChanged()
}

// Beckon: someone beckoned her without a word (a wave at her camera; the user, 2026-12-19: "if somebody waving, that's
// wake up"): as her name said alone. Asleep, or the radio playing (she sleeps while it plays, and only her name reached
// her: "very hard to wake her up after she went to sleep when music playing"), what plays stops, she answers her name
// and listens for the words it was for (programListen, as for her name alone). Awake and nothing playing, she is kept
// awake (no "Yes?" at every wave). While she replies or hears an utterance, nothing: that conversation goes on.
func (e *Engine) Beckon() {
	if e.replying || e.open {
		e.Log("beckon_busy", map[string]any{"replying": e.replying, "hearing": e.open})
		return
	}
	if e.Attn.Awake() && !e.program {
		e.Attn.Touch()
		e.Log("beckon", map[string]any{"awake": true})
		return
	}
	e.Log("beckon", map[string]any{"awake": false, "program": e.program})
	e.heed()
	e.dispatch(e.nameWord(), false) // what plays stops with it (her turn's hush)
}

// Sleep: what she says is cut, attention asleep, her session closed.
func (e *Engine) Sleep() {
	e.cutNarration("sleep")
	if e.replying {
		e.cut()
		_ = e.Turn.UserAction('R')
	}
	e.told = e.awake
	e.Attn.State = attention.Asleep
	e.addressed = time.Time{}
	e.Log("sleep", nil)
	e.awakeChanged()
}

// Stop cuts what she is saying; the floor goes free.
func (e *Engine) Stop() {
	e.cutNarration("stop")
	if !e.replying {
		return
	}
	e.cut()
	if !e.cfg.StopDone {
		e.cutNote = "" // stopped on purpose: nothing to explain to her
	} else { // her next turn tells her how far she was heard ("Go on." makes sense)
		e.stoppedAt = time.Now()
	}
	_ = e.Turn.UserAction('R')
	e.Log("stop", nil)
}

// Talk is a button: stop her if she speaks, else wake her.
func (e *Engine) Talk() {
	if e.replying {
		e.Stop()
		return
	}
	e.Wake()
}

// missedStartWithin: an utterance that begins this long after a device said MissedStart is the sound it opened on:
// the local detector needs a moment of voice before it says that one began. Later, it is a new one, heard whole.
var missedStartWithin = time.Second

// MissedStart: a device says that what its microphone hears now began before it could hear: it was shut (for her
// own voice, where nothing cancels it) and opened in the middle of a sound. If that sound is a person speaking, the
// utterance lacks its beginning: the one open now, or the one that begins within missedStartWithin. The turn its
// words become carries "missed_start": true, for whoever decides what such a turn may do. A sound that brings no
// utterance in that time was no speech, and nothing is marked. In the dialog's goroutine.
func (e *Engine) MissedStart() {
	if e.open {
		e.missed[e.seq] = true
		return
	}
	e.missedAt = time.Now()
}

func (e *Engine) SetSilent(on bool) {
	if on && e.replying && e.audioOut {
		e.Stop()
	}
	e.cfg.Silent = on
}

// Silent: her voice kept from the room (SetSilent). In the dialog's goroutine.
func (e *Engine) Silent() bool { return e.cfg.Silent }

func (e *Engine) SetKnob(l Level) { e.cfg.Knob = l }

// SetLocal switches the voice between the mind's audio (tts nil) and a local TTS.
// SetWake: her wake mode, its spotter and her time awake without a turn, changed while she runs (her wake word
// switched on or off by the person: pkg/dialogue setWake). In the dialog's goroutine (Ctl).
func (e *Engine) SetWake(mode string, sp Spotter, awakeFor time.Duration) {
	e.cfg.Wake, e.cfg.Spotter, e.cfg.AwakeFor = mode, sp, awakeFor
	e.Attn.AwakeFor = awakeFor
	e.kwsHit = ""
}

func (e *Engine) SetLocal(tts TTS) {
	e.tts = tts
	e.cfg.LocalVoice = tts != nil
}

func (e *Engine) Note(n Note)       { e.onNote(n) }
func (e *Engine) TypeLine(t string) { e.onTyped(t) }

// ---- her explanation, by her second voice connection ----------------------------------

// Narrator reads a text aloud on a connection of its own (live.Narrator): out gets its sound, done its end (an error:
// it could not be read); stop ends it at once.
type Narrator interface {
	Speak(text string, out func([]byte), done func(error)) (stop func())
}

// NarrEvent is the narrator's sound or end, for reading id.
type NarrEvent struct {
	ID   int
	PCM  []byte
	Done bool
	Err  error
}

// SetNarrator gives her the second connection (nil: none; her explanation is shown, and her main session says so).
func (e *Engine) SetNarrator(n Narrator) { e.narrator = n }

// Narrate: her explanation, ready. It is on her screens at once (explanation), and read aloud by the narrator when
// the floor is free; her main session is never given it to say, and stays free to answer. A newer one replaces one
// not yet read.
func (e *Engine) Narrate(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	e.Log("explanation", map[string]any{"text": text})
	if e.narrator == nil {
		e.narrFallback(text)
		return
	}
	if e.narrStop != nil {
		e.cutNarration("newer")
	}
	e.narrQ, e.narrWhole = text, false
	e.tryNarrate()
}

// Read has the narrator read a line to its end now, whatever the microphone hears: the sound bubble's question, asked to
// be listened to. In a car with no echo canceller her own first words cut it after a second (31 December 2026). Her
// reply, a stop, sleep and a newer line still end it; it is not for her screens. It waits for no floor: a button asked
// for it, and the voice that is heard then is often her own, from the press before. False: she is replying herself, or
// has no narrator, and nothing is read.
func (e *Engine) Read(line string) bool {
	if e.narrator == nil || e.replying {
		return false
	}
	if e.narrStop != nil {
		e.cutNarration("newer")
	}
	e.narrQ, e.narrWhole = line, true
	e.narrFloor = e.isFree() && e.Turn.SystemAction('G') == nil
	e.beginNarr()
	return true
}

// tryNarrate starts the waiting explanation's reading when the floor is free: no reply, no utterance open.
func (e *Engine) tryNarrate() {
	if e.narrQ == "" || e.narrStop != nil || e.replying || e.open || !e.isFree() {
		return
	}
	if err := e.Turn.SystemAction('G'); err != nil { // her explanation is her voice: it takes the floor first
		return
	}
	e.narrFloor = true
	e.beginNarr()
}

// beginNarr gives the waiting text to the narrator.
func (e *Engine) beginNarr() {
	text := e.narrQ
	e.narrQ = ""
	e.narrID++
	id := e.narrID
	e.narrText, e.narrAudio, e.narrFinish = text, false, false
	ch := e.NarrEv
	e.narrStop = e.narrator.Speak(text,
		func(pcm []byte) { ch <- NarrEvent{ID: id, PCM: pcm} },
		func(err error) { ch <- NarrEvent{ID: id, Done: true, Err: err} })
	e.Log("narrator_start", map[string]any{"text": text})
}

func (e *Engine) onNarr(ev NarrEvent) {
	if ev.ID != e.narrID || e.narrStop == nil || e.narrFinish {
		return // a reading stopped already
	}
	switch {
	case !ev.Done:
		if !e.narrAudio {
			e.narrAudio = true
			e.speaking.Store(time.Now().UnixMilli())
		}
		e.spk.Write(ev.PCM)
	case ev.Err != nil && !e.narrAudio: // it could not be read at all
		text := e.narrText
		e.narrClear()
		e.Log("narrator_failed", map[string]any{"err": ev.Err.Error()})
		e.narrFallback(text)
	case ev.Err != nil:
		e.cutNarration("error: " + ev.Err.Error())
	default:
		e.narrFinish = true
		if !e.spk.Finish() {
			e.narrEnd(true)
		}
	}
}

// narrEnd: the reading played out: her main session knows what she explained (a follow-up "why that?" works).
func (e *Engine) narrEnd(played bool) {
	text := e.narrText
	e.narrClear()
	e.lastSpoke = time.Now() // the follow-up window, as after a reply
	e.Log("narrator_said", map[string]any{"text": text, "played": played})
	e.mind.Context(e.cfg.Words.ReadAloud + text)
}

// cutNarration stops the reading at once (the person spoke, her main session replies, she sleeps): not resumed; the
// screen keeps the text, and her main session knows it was shown, not spoken. A waiting one is dropped too.
func (e *Engine) cutNarration(why string) {
	if e.narrStop == nil {
		if e.narrQ != "" && why != "barge_in" && why != "reply" { // asleep, stopped: not read later
			e.narrQ = ""
		}
		return
	}
	text := e.narrText
	e.narrStop()
	if e.narrAudio {
		e.spk.Cut()
		e.swallowDone++
	}
	e.narrClear()
	e.Log("narrator_cut", map[string]any{"why": why, "text": text})
	e.mind.Context(e.cfg.Words.Cut(why) + text)
}

func (e *Engine) narrClear() {
	e.narrStop, e.narrText, e.narrAudio, e.narrFinish, e.narrWhole = nil, "", false, false, false
	if !e.replying {
		e.speaking.Store(0)
	}
	if e.narrFloor { // read, cut or failed: the floor it took is released (a reply that took it over keeps it)
		e.narrFloor = false
		_ = e.Turn.SystemAction('R')
	}
}

// narrFallback: no second connection, or it would not open: the explanation is on the screen, and her main session
// says so in a few words when the floor is free (its context has the text).
func (e *Engine) narrFallback(text string) {
	e.mind.Context(e.cfg.Words.ReadShown + text)
	if e.replying || e.open || !e.isFree() {
		return
	}
	e.cutNote = e.cfg.Words.ReadShownSay
	e.send("", false)
}

// stopWords: words that stop the program audio; stopRest: what may follow them ("stop the radio", "quiet please").
var (
	stopWords = map[string]bool{"stop": true, "quiet": true, "pause": true, "silence": true, "enough": true, "mute": true, "shush": true}
	stopRest  = map[string]bool{"the": true, "radio": true, "music": true, "it": true, "this": true, "that": true, "please": true,
		"now": true, "playing": true, "off": true, "song": true, "video": true, "film": true, "movie": true, "sound": true,
		"player": true, "podcast": true} // the car, 2026-12-29: "stop video" over a film
)

// stopCall: the words are a stop for the program audio meant for her: "stop", "stop the radio", "quiet" with her name
// before or after, or without it while she listens for the words her name announced or is awake.
func (e *Engine) stopCall(text string) bool {
	ws := words(text)
	named, k := false, 0
	var rest []string
	for i, w := range ws {
		if ok, _ := e.Attn.MatchWake(w); ok {
			named = true
			continue
		}
		if i == k && (greeting[w] || opener[w]) {
			k++
			continue
		}
		rest = append(rest, w)
	}
	if len(rest) == 0 || len(rest) > 5 || !stopWords[rest[0]] {
		return false
	}
	for _, w := range rest[1:] {
		if !stopRest[w] && !stopWords[w] {
			return false
		}
	}
	return named || e.listening || e.Attn.Peek()
}

// ---- hush: every other sound stops while the person and she talk ----------------------------

// SetHush gives the engine what hushes and continues the sounds of the house (the dialogue's hushers). Her own voice
// and her narrator are never hushed.
func (e *Engine) SetHush(f func(on bool, why string)) { e.hush = f }

// Hush: her name heard (the spotter, the transcript's first words), or awake, an utterance meant for her: every other
// sound stops. Once per exchange: hushed already, nothing.
func (e *Engine) Hush(why string) {
	if e.Attn.Peek() {
		e.hushAwake = true
	}
	if e.hushed {
		return
	}
	e.hushed, e.hushT, e.hushAwake, e.hushProgram = true, time.Now(), e.Attn.Peek(), e.program
	e.Log("hush", map[string]any{"why": why})
	if e.hush != nil {
		e.hush(true, why)
	}
}

// Continue: the exchange is over (or the person asked): what was playing goes on (each husher resumes only what it
// stopped, and only if nothing changed it since). Not hushed: nothing.
func (e *Engine) Continue(why string) {
	if !e.hushed {
		return
	}
	e.hushed, e.hushAwake, e.hushProgram = false, false, false
	e.Log("continue", map[string]any{"why": why})
	if e.hush != nil {
		e.hush(false, why)
	}
}

// hushFor: interim words of the open utterance: her name addressed in them, or awake, words meant for her (not an
// aside: no name, out of the follow-up window), hush.
func (e *Engine) hushFor(text string) {
	if named, _ := e.Attn.MatchWake(text); named && e.addressesHer(text) {
		e.Hush("name")
		return
	}
	if e.Attn.Peek() && e.meantForHer() {
		e.Hush("utterance")
	}
}

// meantForHer: awake, an utterance without her name is hers (dispatch's follow-up rule, without its effects).
func (e *Engine) meantForHer() bool {
	if e.listening || e.program && e.wakeAsk {
		return true
	}
	if e.program {
		return false
	}
	return e.cfg.FollowUp == 0 || (!e.lastSpoke.IsZero() && time.Since(e.lastSpoke) < e.cfg.FollowUp) || time.Now().Before(e.addressed) || e.asking()
}

// asking: a question of hers is open (Config.Asking)
func (e *Engine) asking() bool { return e.cfg.Asking != nil && e.cfg.Asking() }

// maybeContinue (each tick): what was hushed continues only once she sleeps (the maintainer, 2026-12-05: while she
// is awake it stays stopped; she would take its words for the person's): she went to sleep after being awake in this
// hush, or she never woke (her name denied by its words) and its utterance is over and its words are in. No time on
// the floor continues it. Hushed and awake, she sleeps after HushedAwakeFor without a turn (hushSleep).
func (e *Engine) maybeContinue() {
	if !e.hushed || e.open || e.replying || e.narrStop != nil || e.narrQ != "" {
		return
	}
	if e.Attn.Peek() {
		last := e.hushT
		for _, t := range []time.Time{e.doneT, e.uttEnd, e.sentT} {
			if t.After(last) {
				last = t
			}
		}
		d := e.cfg.HushedAwakeFor
		if d <= 0 {
			d = 30 * time.Second
		}
		if !e.listening && e.isFree() && time.Since(last) >= d && !e.asking() {
			e.hushSleep("hushed_awake")
		} else {
			return
		}
	}
	if e.hushAwake {
		e.Continue("asleep")
		return
	}
	// never woken in this hush: her name, then words that were not a call; continued once those words are in (the
	// final waits at most listenWords after the utterance's end)
	if (e.interimSeq != 0 || time.Since(e.uttEnd) < listenWords) && time.Since(e.hushT) < 10*time.Second {
		return
	}
	e.Continue("asleep")
}

// hushSleep: asleep (not told: no goodbye) so that what was hushed can go on.
func (e *Engine) hushSleep(why string) {
	if !e.Attn.Peek() {
		return
	}
	e.hushAwake = true
	e.Attn.State = attention.Asleep
	e.addressed = time.Time{}
	e.listening = false
	e.listenGen++
	e.Log("sleep", map[string]any{"why": why})
	e.awakeChanged()
}

// continueWords: "continue", "continue playing", "play again", "resume" (with her name, or meant for her).
var continueRest = map[string]bool{"playing": true, "the": true, "music": true, "radio": true, "it": true, "please": true,
	"video": true, "again": true, "on": true}

// continueCall: the words ask for what was playing to go on: "continue (playing)", "play again", "resume", "go on".
func (e *Engine) continueCall(text string) bool {
	ws := words(text)
	var rest []string
	k := 0
	for i, w := range ws {
		if ok, _ := e.Attn.MatchWake(w); ok {
			continue
		}
		if i == k && (greeting[w] || opener[w]) {
			k++
			continue
		}
		rest = append(rest, w)
	}
	if len(rest) == 0 || len(rest) > 4 {
		return false
	}
	switch {
	case rest[0] == "continue" || rest[0] == "resume" || rest[0] == "unpause":
	case rest[0] == "play" && len(rest) > 1 && rest[len(rest)-1] == "again":
	case rest[0] == "go" && len(rest) > 1 && rest[1] == "on":
	default:
		return false
	}
	for _, w := range rest[1:] {
		if !continueRest[w] {
			return false
		}
	}
	return true
}

// SetNames: the names that wake her (another persona's, persona-plugin s-76e348cd): each, and with hey, hi, hello
// before it; her attention now (awake or asleep, its time) kept. Run on the engine's loop (Ctl).
func (e *Engine) SetNames(names []string) {
	var words []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		words = append(words, n, "hey "+n, "hi "+n, "hello "+n)
	}
	if len(words) == 0 {
		return
	}
	e.name = strings.TrimSpace(names[0])
	e.nameWords = map[string]bool{}
	for _, n := range names {
		for _, w := range strings.Fields(strings.ToLower(n)) {
			e.nameWords[w] = true
		}
	}
	a := attention.New(true, words, nil, false)
	if e.Attn != nil {
		a.Enabled, a.State, a.AwakeFor, a.Now = e.Attn.Enabled, e.Attn.State, e.Attn.AwakeFor, e.Attn.Now
	}
	e.Attn = a
}

// bargeIn: BargeIn with her names as filler too: the transcriber invents a name in her echo as it does "for".
func (e *Engine) bargeIn(novel []string) bool {
	if len(e.nameWords) == 0 {
		return BargeIn(novel)
	}
	var rest []string
	for _, w := range novel {
		if !e.nameWords[w] {
			rest = append(rest, w)
		}
	}
	return BargeIn(rest)
}

// calledBy: what a keyword says she was called, with her name as nameWord writes it: a keyword of more words that ends
// in one of her names keeps the words before it ("HEY_NAME": "Hey" and her name; the car, 2026-12-30: called with "Hey"
// before her name, the chat showed the name alone); any other is her name alone.
func (e *Engine) calledBy(hit string) string {
	ws := strings.Split(hit, "_")
	if len(ws) < 2 {
		return e.nameWord()
	}
	if ok, _ := e.Attn.MatchWake(strings.ToLower(ws[len(ws)-1])); !ok {
		return e.nameWord()
	}
	var out []string
	for _, w := range ws[:len(ws)-1] {
		if w = strings.ToLower(w); w != "" {
			out = append(out, strings.ToUpper(w[:1])+w[1:])
		}
	}
	return strings.Join(append(out, e.nameWord()), " ")
}

// calledAs: what she was called in utterance seq, her name alone (calledBy), or nameWord when none was kept.
func (e *Engine) calledAs(seq int) string {
	if c := e.called[seq]; c != "" {
		return c
	}
	return e.nameWord()
}

// withName: the words with her name, as they are when it is in them, and else after it.
func (e *Engine) withName(text string) string {
	for _, w := range words(text) {
		if ok, _ := e.Attn.MatchWake(w); ok {
			return text
		}
	}
	return e.nameWord() + ", " + text
}

// nameWord: her name as a bare name stands for it (the turn sent when only her name was heard, the wake as if said):
// the persona's now (another persona's, persona-plugin s-76e348cd: "Hey Solenne" was sent to her as "Nina"), else Nina.
func (e *Engine) nameWord() string {
	if e.name != "" {
		return e.name
	}
	return bareName
}

// lostName: the transcriber's last interim called her by name, and its final is the same words but for the name, which
// it spells another way (1 of 12 spoken requests, 2026-12-23). Only a name it wrote itself counts: nothing is compared
// by sound. More than the name must have been said, and nothing else may differ.
func (e *Engine) lostName(interim, final string) bool {
	was, is := words(interim), words(final)
	if len(was) != len(is) || len(was) < 2 || !e.addressesHer(interim) {
		return false
	}
	lost := 0
	for i := range was {
		if hers, _ := e.Attn.MatchWake(is[i]); hers {
			return false // the final has it
		}
		if was[i] != is[i] {
			if hers, _ := e.Attn.MatchWake(was[i]); !hers {
				return false
			}
			lost++
		}
	}
	return lost == 1
}

// noteInterim: an interim of utterance seq; whether it wrote her name in its own words (a read-back in quotes is not).
func (e *Engine) noteInterim(seq int, text string) {
	if e.interims == nil {
		e.interims, e.namedIn = map[int]int{}, map[int]bool{}
	}
	e.interims[seq]++
	if readBack(text) {
		return
	}
	for _, w := range words(text) {
		if ok, _ := e.Attn.MatchWake(w); ok {
			e.namedIn[seq] = true
			return
		}
	}
	if len(e.interims) > 40 { // old utterances' entries go (as voiced's)
		for k := range e.interims {
			if k < seq-20 {
				delete(e.interims, k)
				delete(e.namedIn, k)
			}
		}
	}
}

// readBack: a transcriber's text that is wholly in quotes ("'Nina'", "“Nina.”"): its vocabulary read back, not
// words it heard.
func readBack(s string) bool {
	r := []rune(strings.TrimRight(strings.TrimSpace(s), ".!?,;: "))
	const q = "'\"‘’“”«»"
	return len(r) >= 3 && strings.ContainsRune(q, r[0]) && strings.ContainsRune(q, r[len(r)-1])
}

// SetOthers: the names of the other personas she knows here. An utterance that begins by calling one of them (after
// a greeting) is not hers: no wake, no reply, logged "not_hers" (the maintainer, 2026-12-10: compared here, never
// through the transcriber).
func (e *Engine) SetOthers(names []string) {
	e.others = nil
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			e.others = append(e.others, n)
		}
	}
}

// notHers: the utterance calls another persona by name, and not her.
func (e *Engine) notHers(seq int, text string) bool {
	if len(e.others) == 0 {
		return false
	}
	for _, w := range words(text) {
		if greeting[w] {
			continue
		}
		if ok, _ := e.Attn.MatchWake(w); ok {
			return false
		}
		for _, o := range e.others {
			if w == o {
				e.Log("not_hers", map[string]any{"seq": seq, "text": text, "name": o})
				return true
			}
		}
		return false // the first word that is not a greeting decides
	}
	return false
}
