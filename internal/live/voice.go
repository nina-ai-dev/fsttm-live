package live

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"
)

// MindEvent is what the voice session gives back for one turn.
type MindKind int

const (
	MindAudio       MindKind = iota // PCM: 24 kHz s16le mono
	MindSaid                        // Text: a piece of the output transcript
	MindDone                        // the turn is complete
	MindInterrupted                 // the server interrupted the turn (a newer turn arrived)
	MindTool                        // Text: a tool call, for the log
	MindToolQuiet                   // Text: a tool whose result owes the person nothing (Quiet), sent before its result
	MindClosed                      // the session ended (it resumes on the next turn)
	MindWordless                    // what came of the turn is nothing to say (a call written as text, twice): the host's words for a silent mind; MindDone follows
	MindFailed                      // Err: nothing of hers came of the turn, the mind failed: what is said of it, and what becomes of the turn, are the engine's; MindDone follows
)

type MindEvent struct {
	Turn int // the id Turn returned
	Kind MindKind
	PCM  []byte
	Text string
	Err  error // MindFailed: why
}

// ToolFunc answers one function call (synchronous tools: 3.1 Flash Live waits for them). Its result is the model's to
// read, with two fields the engine reads too: "status" and "text" by convention, and "quiet" (Quiet).
type ToolFunc func(ctx context.Context, args map[string]any) map[string]any

// QuietField: a tool result's field that says, when true, that the call owes the person nothing: no word of hers is
// due for it (a call refused because it was not hers to make, that its result tells her to leave unsaid). A turn whose
// every call was quiet and that said nothing is a silent turn by right: the engine asks the model for no follow-up.
const QuietField = "quiet"

// Quiet: is the result marked quiet (QuietField true)?
func Quiet(res map[string]any) bool {
	q, _ := res[QuietField].(bool)
	return q
}

type voiceSession interface {
	SendClientContent(genai.LiveClientContentInput) error
	SendToolResponse(genai.LiveToolResponseInput) error
	Receive() (*genai.LiveServerMessage, error)
	Close() error
}

// Now is the clock her timing reads (a test sets it).
var Now = time.Now

// Clock is the day and time her turns carry (NOW): the machine's, or a host's own (dialogue.SetClock: a harness's
// simulated day). Apart from Now: a host's clock may jump (a harness's world loaded), and her timing must not.
var Clock = time.Now

// nowLine: the NOW line every turn of hers starts with (2026-11-26, pero: "what time is it?" was a web search
// answered in UTC). One clock with the host's: a harness's day told as the machine's had her put "tomorrow" on
// the machine's (2026-12-19).
func nowLine() string {
	return "NOW (the local time, for you; say it only when it is asked for or needed): " + Clock().Format("Monday, 2 January 2006, 15:04:05")
}

// Voice is the voice+mind: a native-audio Live session given text turns only (what the ears
// heard and our attention passed, or a NOTE from SOURCES). Every event carries the id of the
// turn it belongs to: the server answers turns in order and closes each with turnComplete
// (a turn sent while the previous is still generating interrupts it, which closes it too).
// Cancel stops delivering a turn's output (the speaker was cut); its tail is discarded here.
// The session resumes with its handle when it ends, so the conversation's context survives.
// Reported: the default heading over what was reported since the model's last turn (Voice.Reported): a home's.
const Reported = "HOME (reported by the home's systems since your last turn; for you, not to announce):"

// reported: the heading a host gave, or the default.
func reported(heading string) string {
	if h := strings.TrimSpace(heading); h != "" {
		return h
	}
	return Reported
}

type Voice struct {
	Client    *genai.Client
	Open      func(context.Context) (*genai.Client, error) // instead of Client: for each session, so that a new key is used
	Model     string
	VoiceName string
	System    string
	Tools     []*genai.Tool
	Funcs     map[string]ToolFunc
	// Offer: whether a tool is declared to the session opened now (nil: every one): a host's tool that is there only
	// while something provides it (a plugin installed, taken away while she runs) is declared from the next session
	// on, never one with nothing behind it.
	Offer func(name string) bool
	// Ordered: the tools whose calls in one message run one after another, in the model's order (a call may read
	// what the one before it told); every other call runs at once, in a goroutine of its own
	Ordered map[string]bool
	// Window: the conversation's tokens kept beyond the setup (her system instruction and the tools offered): the
	// sliding window starts above the setup by this much and cuts back to half of it, so the setup's growth never eats
	// the conversation (0: no window, the server's own limit). The user, 2026-12-20: her voice was a goldfish; a fixed
	// 24 000-token trigger, set when the setup was small, sat at the setup's size after her tools grew to 19 000, and
	// every turn cut the conversation back to the setup and the turn.
	Window int64
	// Reported: the heading over what the place's systems reported since the model's last turn, told with the next
	// turn (config.Words.Reported: a host that is no home says its own place's word). "": Reported, the default.
	Reported string
	Out      chan<- MindEvent
	Log      func(string, map[string]any)

	mu     sync.Mutex
	fmu    sync.RWMutex // Funcs, as AddTools replaces it while she runs (taken after mu, never before it)
	wmu    sync.Mutex   // one write at a time on the session's websocket: a turn and the tool answers (gorilla panics on two)
	sess   voiceSession
	gen    int
	handle string
	goAway bool
	// forgot: the newest session (its gen) of a conversation forgotten (Forget); its resumption updates after the reset
	// are not taken. forgets: how many times; a session warming across one is not taken (warmTakes).
	forgot  int
	forgets int
	offered string // the tools the open session was given (offeredKey): another set offered now replaces it between turns
	nextID  int
	open    []*turnRec // sent and not yet closed, oldest first
	// leftover: a generation of the model's that no open turn owns (output after its turn completed: a late call,
	// Pocket 213, 2026-12-22); everything up to its own completion is its, the interruption a newer turn causes
	// included, so a newer turn is never closed by it. leftoverCut: it was interrupted (its completion may never come:
	// the next output is the newer turn's).
	leftover, leftoverCut bool
	ctxq                  []ctxLine // what SOURCES reported since the last turn: sent with the next one
	// warming: a session being opened by Warm (closed when it is in place or failed); the lock is
	// not held while it dials (the dialog must not wait on the network: pero, 2026-11-26, 5.4 s)
	warming chan struct{}
	warmErr error // the last Warm's failure (nil once a session is in place)
	// net: the last dial failed for the network and none has gone through since: the session is tried by itself
	net redial
	// Dial, for a test: a session in place of the client's
	Dial  func(context.Context, *genai.LiveConnectConfig) (VoiceSession, error)
	setup string // the setup logged last (voice_setup: what it costs, setup_sizes.go)
	// ConnectWait: how long a turn waits for its session to open (0: 8 s). The dial has no deadline of its own (genai's
	// Connect ignores its context): a turn that waits longer is an error, and the dial goes on in the background
	// (the user, 2026-11-30: a DNS failure left her name 25 s unanswered).
	ConnectWait time.Duration
}

type turnRec struct {
	id        int
	words     string
	cancelled bool
	finished  bool
	got       bool // any output of the model's was its (a call, sound, words)
	tools     toolActivity
	work      context.Context
	cancel    context.CancelFunc
}

func (t *turnRec) stopWork() {
	if t.cancel != nil {
		t.cancel()
	}
}

func (v *Voice) config() *genai.LiveConnectConfig {
	tools := Offered(v.Tools, v.Offer)
	cfg := &genai.LiveConnectConfig{
		ResponseModalities:       []genai.Modality{genai.ModalityAudio},
		OutputAudioTranscription: &genai.AudioTranscriptionConfig{},
		SystemInstruction:        &genai.Content{Parts: []*genai.Part{{Text: v.System}}},
		Tools:                    tools,
		SessionResumption:        &genai.SessionResumptionConfig{Handle: v.handle},
	}
	if v.Window > 0 {
		tr, tg := windowOf(setupTokens(v.System, tools), v.Window)
		cfg.ContextWindowCompression = &genai.ContextWindowCompressionConfig{TriggerTokens: &tr,
			SlidingWindow: &genai.SlidingWindow{TargetTokens: &tg}}
	}
	if v.VoiceName != "" {
		cfg.SpeechConfig = &genai.SpeechConfig{VoiceConfig: &genai.VoiceConfig{
			PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: v.VoiceName}}}
	}
	return cfg
}

// connect opens the session (or resumes it). Called with v.mu held.
func (v *Voice) connect(ctx context.Context) error {
	t := time.Now()
	open, err := v.opener(ctx)
	if err != nil {
		return err
	}
	cfg := v.config()
	s, err := open(cfg)
	if err != nil && v.handle != "" {
		// the handle expired (or the setup changed too much to resume): a fresh session
		v.Log("voice_resume_failed", map[string]any{"err": err.Error()})
		v.handle = ""
		cfg = v.config()
		s, err = open(cfg)
	}
	if err != nil {
		v.dialled(err)
		return err
	}
	v.dialled(nil)
	v.gen++
	v.sess, v.goAway, v.open, v.offered = s, false, nil, offeredKey(cfg.Tools)
	v.Log("voice_connected", map[string]any{"ms": time.Since(t).Milliseconds(), "model": v.Model, "resumed": v.handle != ""})
	logSetup(v.Log, &v.setup, v.System, cfg.Tools, cfg.ContextWindowCompression)
	go v.receive(ctx, s, v.gen)
	return nil
}

// Warm opens the session ahead of a turn (her name heard: the turn follows in a second), in the
// background and without holding the lock while it dials; Turn waits for it. A session already
// open, or being opened, is left as it is.
func (v *Voice) Warm(ctx context.Context) {
	v.mu.Lock()
	if v.sess != nil || v.warming != nil {
		v.mu.Unlock()
		return
	}
	done := make(chan struct{})
	v.warming = done
	cfg, resumed, forgets := v.config(), v.handle != "", v.forgets
	v.mu.Unlock()
	go func() {
		defer close(done)
		t := time.Now()
		var s voiceSession
		open, err := v.opener(ctx)
		if err == nil {
			s, err = open(cfg)
		}
		if err != nil && resumed && open != nil {
			v.Log("voice_resume_failed", map[string]any{"err": err.Error(), "warm": true})
			v.mu.Lock()
			v.handle = ""
			cfg, resumed = v.config(), false
			v.mu.Unlock()
			s, err = open(cfg)
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.warming = nil
		v.dialled(err)
		if err != nil {
			v.warmErr = err
			v.Log("voice_warm_failed", map[string]any{"err": err.Error()})
			return
		}
		v.warmErr = nil
		if v.sess != nil || !v.warmTakes(resumed, forgets) { // opened meanwhile, or the conversation it resumes forgotten
			s.Close()
			return
		}
		v.gen++
		v.sess, v.goAway, v.open, v.offered = s, false, nil, offeredKey(cfg.Tools)
		v.Log("voice_connected", map[string]any{"ms": time.Since(t).Milliseconds(), "model": v.Model, "resumed": resumed, "warm": true})
		logSetup(v.Log, &v.setup, v.System, cfg.Tools, cfg.ContextWindowCompression)
		go v.receive(ctx, s, v.gen)
	}()
}

// warmTakes: a session Warm opened is put in place unless it resumes a conversation forgotten since it began dialling
// (forgets then); a fresh one is always taken. Called with v.mu held.
func (v *Voice) warmTakes(resumed bool, forgets int) bool {
	return !resumed || v.forgets == forgets && v.handle != ""
}

func (v *Voice) Connect(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.connect(ctx)
}

// VoiceSession: a Live session (Voice.Dial).
type VoiceSession = voiceSession

// opener: what opens a session with a config.
func (v *Voice) opener(ctx context.Context) (func(*genai.LiveConnectConfig) (voiceSession, error), error) {
	if v.Dial != nil {
		return func(cfg *genai.LiveConnectConfig) (voiceSession, error) { return v.Dial(ctx, cfg) }, nil
	}
	c, err := client(ctx, v.Client, v.Open)
	if err != nil {
		return nil, err
	}
	return func(cfg *genai.LiveConnectConfig) (voiceSession, error) {
		s, err := c.Live.Connect(ctx, v.Model, cfg)
		if err != nil {
			return nil, err
		}
		return s, nil
	}, nil
}

// dialled: what a try at a session says of the network. Called with v.mu held.
func (v *Voice) dialled(err error) {
	if err != nil && dialFailed(err) {
		v.net.lost(err, v.try)
		return
	}
	v.net.found() // opened, or the server answered and said no
}

// try: one dial of a session while the network is gone.
func (v *Voice) try(ctx context.Context) error {
	v.Warm(context.WithoutCancel(ctx)) // the session it opens outlives the tries
	v.mu.Lock()
	w := v.warming
	v.mu.Unlock()
	if w != nil {
		select {
		case <-w:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sess == nil && v.warmErr != nil && dialFailed(v.warmErr) {
		return v.warmErr
	}
	return nil
}

// Turn sends one text turn and returns its id. While the last dial failed and none has gone through since, the turn of
// a person waits PersonWait for one try (WithByPerson) and any other fails at once.
func (v *Voice) Turn(ctx context.Context, text string) (int, error) {
	// the session: the one open, else one Warm opens (now, or already dialling), waited for at most ConnectWait
	wait := v.ConnectWait
	if wait <= 0 {
		wait = 8 * time.Second
	}
	v.mu.Lock()
	down := v.sess == nil
	v.mu.Unlock()
	if off := v.net.err(); off != nil && down {
		if byPerson(ctx) {
			off = v.net.await(ctx, v.try)
		} else {
			v.net.keep(v.try)
		}
		if off != nil {
			return 0, off
		}
	}
	deadline, dialled := time.NewTimer(wait), false
	defer deadline.Stop()
	for {
		v.mu.Lock()
		if v.sess != nil && len(v.open) == 0 && v.warming == nil && (v.goAway || v.offerChanged()) {
			// a session told to go away, or given tools other than those offered now (a plugin turned on or off), is
			// replaced between turns (the handle keeps the context); its receiver ends without a voice_closed
			v.closeLocked()
		}
		if v.sess != nil && v.warming == nil {
			break // held: the turn goes out below
		}
		if v.warming == nil {
			if dialled { // Warm finished and nothing is in place: it failed
				err := v.warmErr
				v.mu.Unlock()
				if err == nil {
					err = fmt.Errorf("voice: no session")
				}
				return 0, err
			}
			v.mu.Unlock()
			v.Warm(ctx)
			dialled = true
			continue
		}
		w := v.warming
		v.mu.Unlock()
		dialled = true
		select {
		case <-w:
		case <-deadline.C:
			v.Log("voice_unreachable", map[string]any{"waited_s": wait.Seconds()})
			err := fmt.Errorf("voice: not reached within %s", wait)
			v.net.lost(err, v.try) // the dial is still out: its end says how the network is
			return 0, err
		}
	}
	defer v.mu.Unlock()
	v.nextID++
	tc := true
	turns := []*genai.Content{}
	// the clock, with every turn: she had none (2026-11-26, pero: "what time is it?" was a web
	// search answered in UTC; a timer's time left reckoned wrong)
	now := nowLine()
	if len(v.ctxq) > 0 {
		// silent context: what the home's systems reported meanwhile, ahead of the turn
		var ls []string
		for _, c := range v.ctxq {
			ls = append(ls, c.text)
		}
		turns = append(turns, &genai.Content{Role: "user", Parts: []*genai.Part{{Text: now + "\n" + reported(v.Reported) + "\n" + strings.Join(ls, "\n")}}})
		v.Log("voice_context", map[string]any{"lines": len(v.ctxq)})
		v.ctxq = nil
	} else {
		turns = append(turns, &genai.Content{Role: "user", Parts: []*genai.Part{{Text: now}}})
	}
	turns = append(turns, &genai.Content{Role: "user", Parts: []*genai.Part{{Text: text}}})
	v.wmu.Lock()
	err := v.sess.SendClientContent(genai.LiveClientContentInput{Turns: turns, TurnComplete: &tc})
	v.wmu.Unlock()
	if err != nil {
		return 0, err
	}
	work, cancel := context.WithCancel(ctx)
	v.open = append(v.open, &turnRec{id: v.nextID, words: ToolTurnWords(ctx), work: work, cancel: cancel})
	return v.nextID, nil
}

// Cancel stops delivering the output of turn id (the speaker was cut).
func (v *Voice) Cancel(id int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, t := range v.open {
		if t.id == id {
			t.cancelled = true
			t.stopWork()
		}
	}
}

// Expire waits for tools up to their batch deadline, then grants a reply budget from the
// last result sent. A timeout retires the ordered session and cancels its tool contexts.
func (v *Voice) Expire(id int, sent time.Time, budget time.Duration) (time.Duration, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, t := range v.open {
		if t.id == id {
			waited, expired := t.tools.expiry(sent, budget)
			if expired {
				v.Log("voice_timeout_reset", map[string]any{"turn": id, "open_turns": len(v.open), "tool_timeout": t.tools.running > 0, "discarded_resume_context": v.handle != ""})
				// Resumption may replay unfinished output without a local turn identifier.
				v.handle = ""
				v.closeLocked()
			}
			return waited, expired
		}
	}
	// An open session that has settled this turn has already queued its completion event.
	waited := Now().Sub(sent)
	expired := v.sess == nil && budget > 0 && waited >= budget
	if expired {
		v.handle = ""
	}
	return waited, expired
}

func (v *Voice) receive(ctx context.Context, s voiceSession, gen int) {
	for {
		m, err := s.Receive()
		v.mu.Lock()
		if gen != v.gen {
			v.mu.Unlock()
			return
		}
		var evs []MindEvent
		if err != nil {
			v.gen++
			v.sess = nil
			v.leftover, v.leftoverCut = false, false
			v.Log("voice_closed", map[string]any{"err": err.Error(), "open_turns": len(v.open)})
			for _, t := range v.open {
				t.stopWork()
				if !t.cancelled {
					evs = append(evs, MindEvent{Turn: t.id, Kind: MindClosed, Text: err.Error(), Err: err})
				}
			}
			v.open = nil
			v.mu.Unlock()
			for _, e := range evs {
				v.Out <- e
			}
			return
		}
		// a forgotten conversation's session still open (her next turn replaces it) gets the server's update after the
		// reset, at about reply_done: not taken, or the next session resumes what was forgotten (Pocket 204, 12-20)
		if u := m.SessionResumptionUpdate; u != nil && u.Resumable && u.NewHandle != "" && gen > v.forgot {
			v.handle = u.NewHandle
		}
		if m.GoAway != nil {
			v.goAway = true
			v.Log("voice_go_away", map[string]any{"left": m.GoAway.TimeLeft.String()})
		}
		var cur *turnRec
		if len(v.open) > 0 {
			cur = v.open[0]
		}
		if v.leftover && v.leftoverCut && output(m) {
			v.leftover, v.leftoverCut = false, false // its completion never came: this is the newer turn's
		}
		if output(m) && cur == nil && !v.leftover {
			v.leftover = true
			v.Log("voice_leftover", nil)
		}
		if v.leftover {
			cur = nil // the leftover generation's: no open turn's (its calls answered as nobody's)
		}
		// a turn cut before anything of it came (her own follow-up, cut by the person's next turn 0.1 s later) yields to
		// the newer turn behind it at the first output: the model answers what it holds last, once (the harness,
		// 2026-12-19: "Previous one." typed into her follow-up; its screen call was counted the cut turn's, answered
		// "This turn has ended", and the person's turn never closed). A cut turn whose output had begun keeps the rest.
		if output(m) {
			for cur != nil && cur.cancelled && !cur.got && len(v.open) > 1 {
				cur.finished = true
				cur.stopWork()
				v.open = v.open[1:]
				v.Log("voice_turn_closed", map[string]any{"turn": cur.id, "cancelled": true, "yielded_to": v.open[0].id})
				cur = v.open[0]
			}
			if cur != nil {
				cur.got = true
			}
		}
		deliver := func(e MindEvent) {
			if cur != nil && !cur.cancelled {
				e.Turn = cur.id
				evs = append(evs, e)
			}
		}
		if tc := m.ToolCall; tc != nil {
			if cur != nil {
				cur.tools.start(len(tc.FunctionCalls))
			}
			for _, fc := range tc.FunctionCalls {
				// a tool she was not given is no tool used: nothing was done, and nothing is hers to tell (the user,
				// 2026-12-14: "TV: play" in her narration, then "tell the person what you did", where there is no TV)
				if v.fn(fc.Name) != nil {
					deliver(MindEvent{Kind: MindTool, Text: fc.Name})
				}
			}
			call := func(fc *genai.FunctionCall) { v.callTool(ctx, s, gen, cur, fc) }
			dispatch(tc.FunctionCalls, v.Ordered, call)
		}
		if m.UsageMetadata != nil {
			v.Log("voice_usage", map[string]any{"prompt": m.UsageMetadata.PromptTokenCount, "total": m.UsageMetadata.TotalTokenCount})
		}
		if sc := m.ServerContent; sc != nil {
			if sc.ModelTurn != nil {
				for _, p := range sc.ModelTurn.Parts {
					if p.InlineData != nil && len(p.InlineData.Data) > 0 {
						deliver(MindEvent{Kind: MindAudio, PCM: p.InlineData.Data})
					}
				}
			}
			if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
				deliver(MindEvent{Kind: MindSaid, Text: sc.OutputTranscription.Text})
			}
			if sc.Interrupted && v.leftover {
				v.leftoverCut = true
			} else if sc.Interrupted {
				deliver(MindEvent{Kind: MindInterrupted})
			}
			if sc.TurnComplete && v.leftover {
				v.leftover, v.leftoverCut = false, false
				v.Log("voice_turn_closed", map[string]any{"turn": nil, "leftover": true, "open_turns": len(v.open)})
			} else if sc.TurnComplete {
				deliver(MindEvent{Kind: MindDone})
				if cur != nil {
					v.Log("voice_turn_closed", map[string]any{"turn": cur.id, "cancelled": cur.cancelled, "interrupted": sc.Interrupted})
					cur.finished = true
					cur.stopWork()
					v.open = v.open[1:]
				} else {
					v.Log("voice_turn_closed", map[string]any{"turn": nil})
				}
			}
		}
		v.mu.Unlock()
		for _, e := range evs {
			v.Out <- e
		}
	}
}

// output: the message carries something of the model's answer: a call, sound or its words (not an interruption, not
// a completion alone)
func output(m *genai.LiveServerMessage) bool {
	if m.ToolCall != nil && len(m.ToolCall.FunctionCalls) > 0 {
		return true
	}
	sc := m.ServerContent
	if sc == nil {
		return false
	}
	if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
		return true
	}
	if sc.ModelTurn != nil {
		for _, p := range sc.ModelTurn.Parts {
			if p.InlineData != nil && len(p.InlineData.Data) > 0 {
				return true
			}
		}
	}
	return false
}

func (t *turnRec) personWords() string {
	if t == nil || t.cancelled {
		return ""
	}
	return t.words
}

// dispatch: a message's function calls, off the receive loop. Each runs at once in a goroutine of its own, but the
// calls to an ordered tool run one after another in the order the model gave them, as the text mind runs every call:
// "the air is stale" and "I'd like it fresh" in one turn are two consider calls, and the wish is weighed against the
// level the first one said (rules-run-on step 5, claudia: each in a goroutine of its own, the wish was read before the
// statement had landed, and fell through to the old path).
func dispatch(calls []*genai.FunctionCall, ordered map[string]bool, call func(*genai.FunctionCall)) {
	var inOrder []*genai.FunctionCall
	for _, fc := range calls {
		if ordered[fc.Name] {
			inOrder = append(inOrder, fc)
			continue
		}
		go call(fc)
	}
	if len(inOrder) > 0 {
		go func() {
			for _, fc := range inOrder {
				call(fc)
			}
		}()
	}
}

func (v *Voice) callTool(ctx context.Context, s voiceSession, gen int, turn *turnRec, fc *genai.FunctionCall) {
	v.mu.Lock()
	if gen != v.gen || turn != nil && turn.finished {
		v.mu.Unlock()
		return
	}
	active := turn != nil && !turn.cancelled
	words := turn.personWords()
	v.mu.Unlock()
	t := time.Now()
	var res map[string]any
	if !active {
		res = map[string]any{"status": "cancelled", "text": "This turn has ended."}
	} else if f := v.fn(fc.Name); f != nil && (v.Offer == nil || v.Offer(fc.Name)) {
		if turn.work != nil {
			ctx = turn.work
		}
		ctx = withToolTrace(WithToolTurnWords(ctx, words), turn.id)
		res = f(ctx, fc.Args)
	} else {
		res = map[string]any{"status": "error", "text": "no such tool here: " + fc.Name + ": nothing was done"} // as the text mind's
	}
	v.Log("tool", toolLogFields(ctx, map[string]any{"name": fc.Name, "args": fc.Args, "result": res, "ms": time.Since(t).Milliseconds()}))
	v.mu.Lock()
	if gen != v.gen || turn != nil && turn.finished {
		v.mu.Unlock()
		return
	}
	if turn != nil && turn.cancelled {
		res = map[string]any{"status": "cancelled", "text": "This turn has ended."}
	}
	quiet := turn != nil && !turn.cancelled && Quiet(res)
	v.mu.Unlock()
	if quiet { // before its result: the model's turn ends only after it, so the engine knows it by then
		v.Out <- MindEvent{Turn: turn.id, Kind: MindToolQuiet, Text: fc.Name}
	}
	// one write at a time: several calls of one message answer in their own goroutines, and a turn may be sent meanwhile
	// (2026-12-05, the SITL: "get the flat ready for the night" called two cards at once, and the process panicked: concurrent
	// write to websocket connection)
	v.wmu.Lock()
	err := s.SendToolResponse(genai.LiveToolResponseInput{FunctionResponses: []*genai.FunctionResponse{
		{ID: fc.ID, Name: fc.Name, Response: res}}})
	sent := Now()
	v.wmu.Unlock()
	if turn != nil {
		v.mu.Lock()
		if err != nil {
			sent = time.Time{}
		}
		turn.tools.finish(sent)
		v.mu.Unlock()
	}
}

// Close ends the session now (asleep); the next turn resumes it with the handle.
func (v *Voice) Close() {
	v.net.stop()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closeLocked()
}

func (v *Voice) closeLocked() {
	if v.sess != nil {
		v.gen++ // its receiver exits without reporting
		for _, t := range v.open {
			t.stopWork()
		}
		v.sess.Close()
		v.sess = nil
		v.open = nil
		v.leftover, v.leftoverCut = false, false
		v.Log("voice_session_closed", map[string]any{"handle": v.handle != ""})
	}
}

// offerChanged: the tools offered now are not those the open session was given. Called with v.mu held.
func (v *Voice) offerChanged() bool {
	return v.Offer != nil && offeredKey(Offered(v.Tools, v.Offer)) != v.offered
}

func (v *Voice) Connected() bool { v.mu.Lock(); defer v.mu.Unlock(); return v.sess != nil }

// SetVoiceName takes effect at the next turn: the session is replaced between turns and
// resumed with the new voice.
func (v *Voice) SetVoiceName(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if name == v.VoiceName {
		return
	}
	v.VoiceName = name
	v.goAway = true
}

// SetSystem replaces her system prompt (another persona, persona-plugin s-76e348cd): the session is replaced between
// turns and opened anew, not resumed: a resumed session keeps the instructions it began with, and the conversation
// before was another persona's.
func (v *Voice) SetSystem(text string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if text == v.System {
		return
	}
	v.System, v.handle, v.goAway = text, "", true
}

// Forget starts a new conversation: nothing said before is resumed. The session is replaced between turns and opened
// anew with no handle (as SetSystem does, its instructions kept); a session warming meanwhile on the old handle is
// not taken (Warm). The silent context's keyed lines are the host's, not the conversation's, and stay.
func (v *Voice) Forget() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.handle, v.goAway = "", true
	v.forgot, v.forgets = v.gen, v.forgets+1
}

type ctxLine struct{ key, text string }

// Context queues a line SOURCES reported; it reaches the session with the next turn (a
// content sent alone would leave a turn open, and one sent while she speaks would cut her).
func (v *Voice) Context(line string) { v.ContextKey("", line) }

// ContextKey queues a keyed line (an entity's state): a newer one replaces the older.
func (v *Voice) ContextKey(key, line string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if key != "" {
		for i, c := range v.ctxq {
			if c.key == key {
				v.ctxq = append(v.ctxq[:i], v.ctxq[i+1:]...)
				break
			}
		}
	}
	v.ctxq = append(v.ctxq, ctxLine{key, line})
	if len(v.ctxq) > 80 {
		v.ctxq = v.ctxq[len(v.ctxq)-80:]
	}
}
