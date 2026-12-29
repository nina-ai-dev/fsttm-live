package dialog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/attention"
	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

type fakeEars struct {
	begun []int
	audio int
	ended int
}

func (f *fakeEars) Begin(seq int) { f.begun = append(f.begun, seq) }
func (f *fakeEars) Audio([]byte)  { f.audio++ }
func (f *fakeEars) End()          { f.ended++ }

type fakeMind struct {
	turns       []string
	words       []string
	cancelled   int
	expired     []int
	toolRunning bool
	toolExpired bool
	toolSent    time.Time
	closed      int
	context     []string
	err         error // her voice unreachable: every turn fails
}

func (f *fakeMind) Turn(ctx context.Context, t string) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.turns = append(f.turns, t)
	f.words = append(f.words, live.ToolTurnWords(ctx))
	return len(f.turns), nil
}
func (f *fakeMind) Cancel(int) { f.cancelled++ }
func (f *fakeMind) Expire(id int, sent time.Time, budget time.Duration) (time.Duration, bool) {
	if f.toolSent.After(sent) {
		sent = f.toolSent
	}
	waited := time.Since(sent)
	if f.toolRunning && f.toolExpired {
		f.expired = append(f.expired, id)
		return 45 * time.Second, true
	}
	if f.toolRunning || budget == 0 || waited <= budget {
		return waited, false
	}
	f.expired = append(f.expired, id)
	return waited, true
}
func (f *fakeMind) Close()           { f.closed++ }
func (f *fakeMind) Context(l string) { f.context = append(f.context, l) }
func (f *fakeMind) Connected() bool  { return f.closed == 0 }

type fakeSpk struct {
	open    bool
	written int
	cuts    int
	paused  bool
	pauses  int
	pos     [2]time.Duration // Position's heard and written (zero: half)
}

// Position: what a test set (pos), else half her reply heard (a fake speaker plays nothing: Write counts it)
func (f *fakeSpk) Position() (time.Duration, time.Duration) {
	if f.pos[1] > 0 {
		return f.pos[0], f.pos[1]
	}
	return time.Second, 2 * time.Second
}

func (f *fakeSpk) Pause(on bool) {
	if on && !f.paused {
		f.pauses++
	}
	f.paused = on
}

func (f *fakeSpk) Write(p []byte) { f.open = true; f.written += len(p) }
func (f *fakeSpk) Finish() bool   { o := f.open; f.open = false; return o }
func (f *fakeSpk) Cut() (time.Duration, time.Duration) {
	f.cuts++
	f.open = false
	return time.Second, 2 * time.Second
}

type rig struct {
	e    *Engine
	ears *fakeEars
	mind *fakeMind
	spk  *fakeSpk
	evs  []string
	told []bool // each "attention" to asleep: whether she was told
	// each "turn" event's text (what her screens draw)
	turnTexts []string
	turnIDs   []string // each "turn" event's turn, and what it continues ("" none)
	continues []string
	dones     []string // each reply_done's said
	chunks    []string // each said event's text (her screens' live bubble)
	ignored   []any    // each asleep_ignored's seq
}

func newRig(t *testing.T, cfg Config) *rig {
	r := &rig{ears: &fakeEars{}, mind: &fakeMind{}, spk: &fakeSpk{}}
	r.e = New(cfg, r.ears, r.mind, r.spk, nil, func(k string, f map[string]any) {
		r.evs = append(r.evs, k)
		if k == "turn" {
			r.turnTexts = append(r.turnTexts, f["text"].(string))
			c := ""
			if f["continues"] != nil {
				c = fmt.Sprint(f["continues"])
			}
			r.turnIDs, r.continues = append(r.turnIDs, fmt.Sprint(f["turn"])), append(r.continues, c)
		}
		if k == "reply_done" {
			r.dones = append(r.dones, f["said"].(string))
		}
		if k == "said" {
			r.chunks = append(r.chunks, f["text"].(string))
		}
		if k == "asleep_ignored" {
			r.ignored = append(r.ignored, f["seq"])
		}
		if k == "attention" && f["awake"] == false {
			r.told = append(r.told, f["told"] == true)
		}
		t.Logf("%s %v", k, f)
	})
	r.e.ctx = context.Background()
	return r
}

func TestMindReceivesOriginalPersonWordsApartFromContext(t *testing.T) {
	r := newRig(t, Config{})
	r.e.cutNote = "(The person heard only: Good evening.)\n"
	const words = "Get the flat ready for the night, but keep the living room bright for me."
	r.e.onTyped(words)
	if len(r.mind.words) != 1 || r.mind.words[0] != words || r.mind.turns[0] == words {
		t.Fatalf("model turn %q, original words %q", r.mind.turns, r.mind.words)
	}
}

func (r *rig) utter(text string) {
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: text})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
}

// reply plays a whole reply from the mind and the speaker's end.
func (r *rig) reply(said string) {
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	r.e.onSpkDone(true)
}

func (r *rig) has(ev string) bool {
	for _, e := range r.evs {
		if e == ev {
			return true
		}
	}
	return false
}

func TestWakeTurnReply(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.utter("turn on the lab ventilation") // asleep, no name
	if len(r.mind.turns) != 0 || !r.has("asleep_ignored") {
		t.Fatalf("asleep: turns %v", r.mind.turns)
	}
	r.utter("Hey Nina, are you there?")
	if len(r.mind.turns) != 1 || r.e.Turn.State != fsm.System {
		t.Fatalf("wake: turns %v floor %s", r.mind.turns, r.e.Turn.State)
	}
	r.reply("Yes, I'm here.")
	if r.e.Turn.State != fsm.FreeS || r.e.replying || !r.e.Attn.Awake() {
		t.Fatalf("after reply: floor %s replying %v", r.e.Turn.State, r.e.replying)
	}
	r.utter("turn on the lab ventilation") // follow-up without the name
	if len(r.mind.turns) != 2 {
		t.Fatalf("follow-up not passed: %v", r.mind.turns)
	}
}

func TestEchoIsDropped(t *testing.T) {
	r := newRig(t, Config{StartAsleep: false})
	r.utter("Nina, what's on in the lab?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The lab ventilation is on, in night mode."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.utter("The lab ventilation is on in night mode") // her own voice through the mic
	if r.spk.cuts != 0 || len(r.mind.turns) != 1 || !r.has("echo") {
		t.Fatalf("echo taken as a turn: cuts %d turns %v", r.spk.cuts, r.mind.turns)
	}
	if r.e.Turn.State != fsm.System {
		t.Fatalf("echo moved the floor: %s", r.e.Turn.State)
	}
}

func TestBargeIn(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, tell me about the ventilation")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The lab unit is a Prana recuperator that swaps"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.onHeard(live.Heard{Seq: seq, Text: "The lab unit"}) // echo so far
	if r.spk.cuts != 0 {
		t.Fatal("cut on her own words")
	}
	r.e.onHeard(live.Heard{Seq: seq, Text: "The lab unit stop"})
	if r.spk.cuts != 1 || r.mind.cancelled != 1 || r.e.Turn.State != fsm.User {
		t.Fatalf("barge-in: cuts %d floor %s", r.spk.cuts, r.e.Turn.State)
	}
	r.e.onVad(audio.Event{Kind: audio.End})
	if r.e.Turn.State != fsm.FreeU {
		t.Fatalf("after the end: %s", r.e.Turn.State)
	}
	r.e.onHeard(live.Heard{Seq: seq, Text: "Stop, which one is on?", Final: true})
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(You were interrupted") {
		t.Fatalf("turn after barge-in: %q", r.mind.turns)
	}
	if s := r.turnTexts[len(r.turnTexts)-1]; strings.HasPrefix(s, "(") {
		t.Fatalf("the turn event's text carries her note: %q", s)
	}
	r.e.onSpkDone(false) // the cut player exiting must not release the new reply
	if !r.e.replying || r.e.Turn.State != fsm.System {
		t.Fatalf("stale speaker end released the floor: %s", r.e.Turn.State)
	}
}

func TestAsideAfterFollowUp(t *testing.T) {
	r := newRig(t, Config{FollowUp: time.Second})
	r.utter("Nina, hi")
	r.reply("Hi!")
	r.e.lastSpoke = time.Now().Add(-5 * time.Second)
	r.utter("I told him the meeting moved to Thursday")
	if len(r.mind.turns) != 1 || !r.has("aside") {
		t.Fatalf("aside passed on: %v", r.mind.turns)
	}
}

func TestSleep(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, go to sleep")
	r.reply("Okay, call me when you need me.")
	if r.e.Attn.Awake() {
		t.Fatal("still awake")
	}
	r.e.awakeChanged()
	if r.mind.closed != 1 {
		t.Fatal("asleep, but her session stays open")
	}
	if len(r.told) != 1 || !r.told[0] {
		t.Fatalf("asleep by a sleep phrase, not told: %v", r.told)
	}
	r.utter("turn on the lab ventilation")
	if len(r.mind.turns) != 1 {
		t.Fatalf("heard while asleep: %v", r.mind.turns)
	}
}

// asleep by itself (attention's timeout): not told (her screens keep what they show)
func TestAsleepNotTold(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, hi")
	r.reply("Hi!")
	r.e.Attn.State = attention.Asleep // the timeout
	r.e.awakeChanged()
	if len(r.told) != 1 || r.told[0] {
		t.Fatalf("asleep by a timeout, told: %v", r.told)
	}
}

func TestNotes(t *testing.T) {
	r := newRig(t, Config{Knob: Important})
	r.e.onNote(Note{Level: Info, Text: "CO2 is 600 ppm"})
	r.e.onNote(Note{Level: Important, Text: "the bedroom is getting stuffy"})
	r.e.onVad(audio.Event{Kind: audio.Start}) // the person speaks: the note waits
	r.e.tryNote()
	if len(r.mind.turns) != 0 {
		t.Fatal("note cut in on the person")
	}
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Final: true}) // nothing said
	r.e.tryNote()
	if len(r.mind.turns) != 1 || r.mind.turns[0] != "NOTE (important): the bedroom is getting stuffy" {
		t.Fatalf("notes: %v", r.mind.turns)
	}
	if r.e.Turn.State != fsm.System {
		t.Fatalf("floor: %s", r.e.Turn.State)
	}
}

// A question the host puts to the person (+ask: a choice held open for their answer) is speech, not narration: the
// knob never holds it, off included. CONTROLS: an unmarked note of the same level is filtered; an asked one is still
// held while she is asleep, as any note; the marks parse in any order, and an unknown one does not.
func TestAQuestionToThePersonIsNotNarration(t *testing.T) {
	for _, knob := range []Level{Important, Off} {
		r := newRig(t, Config{Knob: knob})
		r.e.onNote(Note{Level: Info, Text: "CO2 is 600 ppm"})
		r.e.onNote(Note{Level: Info, Text: "which one: Kit Ora, or Kit Orr?", Ask: true})
		if len(r.e.pending) != 1 || r.e.pending[0].Text != "which one: Kit Ora, or Kit Orr?" {
			t.Errorf("knob %s: queued %v", knob, r.e.pending)
		}
		r.e.Attn.State = attention.Asleep
		r.e.pending = nil
		r.e.onNote(Note{Level: Info, Text: "which one?", Ask: true})
		if len(r.e.pending) != 0 {
			t.Errorf("CONTROL, knob %s: asked while asleep: %v", knob, r.e.pending)
		}
	}
	for s, want := range map[string]Note{"info+ask": {Level: Info, Ask: true}, "important+ask+asleep": {Level: Important, Ask: true, Asleep: true},
		"urgent+asleep": {Level: Urgent, Asleep: true}, "info": {Level: Info}} {
		if n, ok := ParseNote(s); !ok || n != want {
			t.Errorf("%q: %+v %v", s, n, ok)
		}
	}
	if _, ok := ParseNote("info+loud"); ok {
		t.Error("CONTROL: an unknown mark")
	}
}

// A reply her voice played is delivered on the person's channel ("delivered", by voice); a screen that draws one says
// so itself (pkg/dialogue "shown"). CONTROL: a reply with no audio (her voice off) is not delivered by the voice.
func TestAPlayedReplyIsDeliveredByHerVoice(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, hi")
	r.reply("Hi!")
	if !r.has("reply_done") || !r.has("delivered") {
		t.Fatalf("played: %v", r.evs)
	}
	q := newRig(t, Config{FollowUp: 10 * time.Second})
	q.utter("Nina, hi")
	q.e.onMind(live.MindEvent{Turn: q.e.turnID, Kind: live.MindSaid, Text: "Hi!"})
	q.e.onMind(live.MindEvent{Turn: q.e.turnID, Kind: live.MindDone})
	if !q.has("reply_done") || q.has("delivered") {
		t.Errorf("CONTROL: not played: %v", q.evs)
	}
}

func TestNovel(t *testing.T) {
	said := "The lab ventilation is on, in night mode."
	if n := Novel("the lab ventilaton is on", said); len(n) != 0 {
		t.Fatalf("typo counted: %v", n)
	}
	if n := Novel("turn it off please", said); !BargeIn(n) {
		t.Fatalf("not a barge-in: %v", n)
	}
	if HeardPart("one two three four", 0.5) != "one two …" {
		t.Fatal(HeardPart("one two three four", 0.5))
	}
}

func TestControls(t *testing.T) {
	r := newRig(t, Config{FollowUp: time.Second, StartAsleep: true})
	r.e.Talk() // the button: awake, the next utterance addressed without her name
	r.utter("turn on the lab ventilation")
	if len(r.mind.turns) != 1 {
		t.Fatalf("talk button: %v", r.mind.turns)
	}
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.Talk() // while she speaks: stop
	if r.spk.cuts != 1 || r.e.replying || !r.e.isFree() {
		t.Fatalf("talk while speaking: cuts %d floor %s", r.spk.cuts, r.e.Turn.State)
	}
	r.e.SetKnob(Off)
	r.e.onNote(Note{Level: Urgent, Text: "smoke"})
	if len(r.e.pending) != 0 {
		t.Fatal("knob off, a note queued")
	}
	r.e.SetSilent(true)
	r.utter("Nina, what time is it")
	r.reply("It's noon.")
	if r.spk.written != 4800 || r.e.replying {
		t.Fatalf("silent: written %d replying %v", r.spk.written, r.e.replying)
	}
	r.e.Sleep()
	if r.e.Attn.Awake() || r.mind.closed != 1 {
		t.Fatalf("sleep: awake %v closed %d", r.e.Attn.Awake(), r.mind.closed)
	}
}

func TestReplyIntoOpenUtterance(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.e.onVad(audio.Event{Kind: audio.Start}) // the room: an utterance opens
	seq := r.e.seq
	r.e.onTyped("Nina, what is the bedroom unit doing?") // she takes the floor while it is open
	r.reply("It's still running. Anything you'd like to change?")
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "It's still running. Anything you'd like to change?", Final: true})
	if len(r.mind.turns) != 1 {
		t.Fatalf("her echo became a turn: %v", r.mind.turns)
	}
	if BargeIn(Novel("the lab unit for Nina", "The lab unit is a Prana")) {
		t.Fatal("filler and her name barged in")
	}
}

func TestEchoJoinedAndPrevious(t *testing.T) {
	if BargeIn(Novel("Okay, good night.", "Okay, goodnight.")) {
		t.Fatal("good night is goodnight")
	}
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, what happened?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "I've set the lab ventilation to night mode for you."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onVad(audio.Event{Kind: audio.Start}) // her voice, tentative
	seq := r.e.seq
	r.e.onTyped("Nina, what did the rules do?") // cuts her, a new reply begins with the utterance open
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "I've set the lab ventilation to night mode.", Final: true})
	if len(r.mind.turns) != 2 {
		t.Fatalf("the cut reply's echo became a turn: %q", r.mind.turns)
	}
}

func TestNotesTogether(t *testing.T) {
	r := newRig(t, Config{Knob: Info})
	r.e.onNote(Note{Level: Info, Text: "the bedroom light was already off"})
	r.e.onNote(Note{Level: Important, Text: "the lab ventilation is in night mode"})
	r.e.tryNote()
	if len(r.mind.turns) != 1 || !strings.HasPrefix(r.mind.turns[0], "NOTE (important): the bedroom light") {
		t.Fatalf("%q", r.mind.turns)
	}
}

// the person answers while her question is still playing: one utterance, her voice then theirs
func TestAnswerOverHerTail(t *testing.T) {
	r := newRig(t, Config{Outlast: 50 * time.Millisecond})
	r.utter("Nina, what is the status of my home ventilation?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Are you thinking about the lab or the bedroom?"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onVad(audio.Event{Kind: audio.Start}) // in her voice: tentative
	seq := r.e.seq
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	r.e.onSpkDone(true)
	time.Sleep(80 * time.Millisecond) // the person goes on after her
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "the bedroom? In the lab.", Final: true})
	if len(r.mind.turns) != 2 || r.mind.turns[1] != "in the lab" {
		t.Fatalf("the answer was lost: %q", r.mind.turns)
	}
}

func TestStripEcho(t *testing.T) {
	for _, c := range [][3]string{
		{"the bedroom? In the lab.", "Are you thinking about the lab or the bedroom?", "in the lab"},
		{"In the lab.", "Are you thinking about the lab or the bedroom?", "In the lab."},
		{"about the lab or the bedroom", "Are you thinking about the lab or the bedroom?", ""},
		{"No, just boost it.", "Would you like me to boost it, or switch it back to normal?", "No, just boost it."},
		{"Okay, now switch to normal.", "Okay, I've boosted the lab ventilation.", "Okay, now switch to normal."},
		{"switch it back to normal? No, just boost it.", "Would you like me to boost it, or switch it back to normal?", "no just boost it"},
		{", I've stopped the ventilation for you.", "No problem, I've stopped the ventilation for you.", ""},
	} {
		if got := StripEcho(c[0], c[1]); got != c[2] {
			t.Errorf("StripEcho(%q) = %q, want %q", c[0], got, c[2])
		}
	}
}

func TestLateEchoAndSleepInConversation(t *testing.T) {
	r := newRig(t, Config{FollowUp: 30 * time.Second})
	r.utter("Nina, please stop ventilation.")
	r.reply("No problem, I've stopped the ventilation for you.")
	r.utter(", I've stopped the ventilation for you.") // her echo's tail, late
	if len(r.mind.turns) != 1 || !r.has("late_echo") {
		t.Fatalf("late echo taken: %q", r.mind.turns)
	}
	r.utter("No, go to sleep.") // in the conversation, without her name
	r.reply("Okay, call me when you need me.")
	if r.e.Attn.Awake() {
		t.Fatalf("still awake after go to sleep")
	}
}

func TestPhantomName(t *testing.T) {
	r := newRig(t, Config{StartAsleep: true})
	say := func(text string, voiced time.Duration) {
		r.e.onVad(audio.Event{Kind: audio.Start})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Pitched: voiced * 8 / 10})
		r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
	}
	say("Nina.", 120*time.Millisecond)  // a knock
	say("Nina.", 3700*time.Millisecond) // speech it could not make out
	if len(r.mind.turns) != 0 || r.e.Attn.Awake() || !r.has("phantom_name") {
		t.Fatalf("a phantom name woke her: %v", r.mind.turns)
	}
	r.e.onVad(audio.Event{Kind: audio.Start}) // clicks: 1.4 s voiced, no pitch
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1400 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Nina.", Final: true})
	if r.e.Attn.Awake() {
		t.Fatalf("clicks woke her")
	}
	say("Hey Nina.", 560*time.Millisecond)
	if len(r.mind.turns) != 1 {
		t.Fatalf("a real call missed: %v", r.mind.turns)
	}
	r.reply("Yes?")
	say("Nina, turn off the lab ventilation.", 3*time.Second) // more than the name: not checked
	if len(r.mind.turns) != 2 {
		t.Fatalf("a command missed: %v", r.mind.turns)
	}
}

type fakeSpotter struct{ on map[string]bool } // a keyword when the PCM is one of these

func (f *fakeSpotter) Begin() {}
func (f *fakeSpotter) Feed(p []byte) string {
	if f.on[string(p)] {
		return "NINA"
	}
	return ""
}
func (f *fakeSpotter) End() string { return "" }

// her name that her own wake word heard and the transcriber wrote is not a phantom, however little voice the
// detector counted in it (the Pixel, 2026-12-07); without the wake word's keyword the same sound stays one
func TestNameTheWakeWordHeardIsNotAPhantom(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	say := func(pcm string) {
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte(pcm)})
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 120 * time.Millisecond, Pitched: 100 * time.Millisecond})
		r.e.onHeard(live.Heard{Seq: seq, Text: "Nina.", Final: true})
	}
	say("nina")
	if !r.e.Attn.Awake() || r.has("phantom_name") {
		t.Fatal("her name, heard by her wake word and written, dropped as a phantom")
	}
}

// her name alone, heard by her wake word in a sound the neural detector calls a voice, wakes her at its end, however
// little voice the first detector counted (the Pixel, 2026-12-07); not confirmed as a voice, it waits for the words
func TestAQuietBareNameWakesHerAtItsEnd(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	call := func(confirmed bool) *rig {
		r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
		r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 100 * time.Millisecond, Pitched: 60 * time.Millisecond, Confirmed: confirmed})
		return r
	}
	if r := call(true); !r.has("bare_name") {
		t.Fatal("a quiet name, a voice to the neural detector, did not wake her at its end")
	}
	if r := call(false); r.has("bare_name") {
		t.Fatal("a short sound nobody called a voice woke her at its end")
	}
}

// asleep with the local wake word: only an utterance with her name reaches the transcriber,
// from its start; awake, all of them
func TestLocalWake(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("room")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("talk")})
	r.e.onVad(audio.Event{Kind: audio.End})
	if len(r.ears.begun) != 0 || r.ears.audio != 0 || !r.has("asleep_local") {
		t.Fatalf("room talk sent: begun %v audio %d", r.ears.begun, r.ears.audio)
	}
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("x")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	if len(r.ears.begun) != 1 || r.ears.audio != 3 || !r.has("kws") {
		t.Fatalf("her name: begun %v audio %d (want the pre-roll and all)", r.ears.begun, r.ears.audio)
	}
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("turn on the lab")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: time.Second, Pitched: time.Second})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Nina, turn on the lab.", Final: true})
	if len(r.mind.turns) != 1 || r.ears.audio != 4 {
		t.Fatalf("the call: turns %v audio %d", r.mind.turns, r.ears.audio)
	}
	r.reply("Done.")
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("awake")}) // awake: streamed
	if len(r.ears.begun) != 2 {
		t.Fatalf("awake, not streamed: %v", r.ears.begun)
	}
}

// A voice over hers (Barge): she stops at once, her place kept (FSTTM's barge-in, the user, 2026-12-19: "it should be
// a hard stop for speech"); no words (her own echo's) and she goes on; a person's words cut her and are her next turn.
func TestBargePause(t *testing.T) {
	r := newRig(t, Config{})
	r.utter("Nina, tell me about the moon.")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The moon is reaching perigee today, its closest point to Earth."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge}) // in her reply's first moments: her echo, not paused
	if r.spk.paused || !r.has("barge_onset_ignored") {
		t.Fatal("paused in the reply's first moments")
	}
	r.e.firstT = time.Now().Add(-time.Second) // a second into her reply
	r.e.onVad(audio.Event{Kind: audio.Barge})
	if !r.spk.paused || !r.has("barge_pause") {
		t.Fatal("not paused on a voice over hers")
	}
	if r.e.sounding() {
		t.Fatal("paused, yet her voice is told as heard (her card's mouth moves)")
	}
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "its closest point", Final: true})
	if !r.spk.paused || !r.has("barge_hold") || r.has("barge_resume") {
		t.Fatal("her own echo's final did not hold her paused till the bound (a late transcript may follow)")
	}
	r.e.unduck(seq, "timeout") // the bound after the end (its timer)
	if r.spk.paused || !r.has("barge_resume") || r.spk.cuts != 0 || len(r.mind.turns) != 1 {
		t.Fatalf("not resumed after her own echo (cuts %d, turns %v)", r.spk.cuts, r.mind.turns)
	}
	if !r.e.sounding() { // CONTROL: going on, her voice is heard again
		t.Fatal("resumed, yet her voice is not told as heard")
	}
	// no words at all (a cough): she goes on too
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq = r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	r.e.unduck(seq, "timeout")
	if r.spk.paused || r.spk.cuts != 0 || len(r.mind.turns) != 1 {
		t.Fatalf("a wordless sound did not let her go on (paused %v, cuts %d, turns %v)", r.spk.paused, r.spk.cuts, r.mind.turns)
	}
	// words: they cut her and are her next turn
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq = r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "wait, stop, what about the weather", Final: true})
	if r.spk.cuts != 1 || r.spk.pauses != 3 {
		t.Fatalf("a barge-in in words did not cut her: %d cuts, %d pauses", r.spk.cuts, r.spk.pauses)
	}
	if n := len(r.mind.turns); n != 2 || !strings.Contains(r.mind.turns[1], "weather") {
		t.Fatalf("the words not her next turn: %v", r.mind.turns)
	}
}

// Her name alone (the spotter's hit, a name's length of voice): she wakes at the utterance's end,
// not when the transcriber writes "Nina" (~1.5 s later); that text is then dropped, and words
// beyond the name are still a turn.
func TestBareName(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 500 * time.Millisecond, Pitched: 400 * time.Millisecond})
	if len(r.mind.turns) != 1 || !r.has("bare_name") {
		t.Fatalf("not woken at the end: turns %v", r.mind.turns)
	}
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Hey, Nina.", Final: true})
	if len(r.mind.turns) != 1 {
		t.Fatalf("the name's text made a second turn: %v", r.mind.turns)
	}
	r.reply("Yes?")
	// a longer one: the transcriber's text decides, as before
	r2 := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r2.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	r2.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	r2.e.onVad(audio.Event{Kind: audio.End, Voiced: 1200 * time.Millisecond, Pitched: time.Second})
	if len(r2.mind.turns) != 0 || r2.has("bare_name") {
		t.Fatalf("a sentence taken as a bare name: %v", r2.mind.turns)
	}
	r2.e.onHeard(live.Heard{Seq: r2.e.seq, Text: "Nina, what time is it?", Final: true})
	if len(r2.mind.turns) != 1 {
		t.Fatalf("the sentence lost: %v", r2.mind.turns)
	}
}

// A sentence short enough to pass for a bare name: her "Yes?" first, then the words as her next turn
// (they had been dropped as busy).
func TestBareNameRest(t *testing.T) {
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 700 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Nina, what time is it?", Final: true})
	if len(r.mind.turns) != 1 || !r.has("bare_rest_queued") {
		t.Fatalf("the rest not queued: %v", r.mind.turns)
	}
	r.reply("Yes?")
	if len(r.mind.turns) != 2 || !strings.Contains(r.mind.turns[1], "what time is it") {
		t.Fatalf("the rest not her next turn: %v", r.mind.turns)
	}
}

// the transcriber refused what was said to her: she asks for it again (a turn with only her note;
// its event's text empty); not addressed, or not refused: nothing
func TestUnclear(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, hi")
	r.reply("Hi!")
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Final: true, Refused: true})
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(The person spoke to you") || !r.has("unclear") {
		t.Fatalf("refused: %q", r.mind.turns)
	}
	if s := r.turnTexts[len(r.turnTexts)-1]; s != "" {
		t.Fatalf("the turn event's text: %q", s)
	}
	r.reply("Sorry, say that again?")
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Final: true}) // nothing said
	if len(r.mind.turns) != 2 {
		t.Fatalf("nothing said, a turn: %q", r.mind.turns)
	}
}

// the follow-up after a silent tool round continues the person's turn (its "turn" event names it): her gate judges the
// calls it makes on the person's words; a turn the person spoke, and a note with nothing heard, continue nothing
func TestSilentAfterToolContinuesThePersonsTurn(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, open the window, play some jazz and make it warmer")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "cabin_open"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "radio_play"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	if len(r.turnIDs) != 2 || !r.has("silent_after_tool") {
		t.Fatalf("no follow-up: %q %q", r.turnIDs, r.mind.turns)
	}
	if r.continues[0] != "" {
		t.Fatalf("the person's turn continues %q", r.continues[0])
	}
	if r.continues[1] != r.turnIDs[0] || r.turnIDs[1] == r.turnIDs[0] {
		t.Fatalf("the follow-up continues %q, not the person's turn %q (its own %q)", r.continues[1], r.turnIDs[0], r.turnIDs[1])
	}
	r.reply("The window is opening and the jazz is on; and warmer, done.")
	r.utter("Nina, thanks")
	if c := r.continues[len(r.continues)-1]; c != "" {
		t.Fatalf("a turn the person spoke continues %q", c)
	}
}

// a tool called and nothing said: once, a follow-up turn for her to say what she did; it silent too:
// no third; a tool called and words said: none
func TestSilentAfterTool(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	silent := func() {
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "screen"})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	}
	r.utter("Nina, next photo")
	silent()
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(You called a tool but said nothing") || !r.has("silent_after_tool") {
		t.Fatalf("no follow-up: %q", r.mind.turns)
	}
	// it presumes nothing of the call: what became of it is its result's to say (a refused call is not "what you did")
	if f := r.mind.turns[1]; strings.Contains(f, "what you did") || !strings.Contains(f, "as its result says") {
		t.Fatalf("the follow-up presumes the deed: %q", f)
	}
	silent()
	if len(r.mind.turns) != 2 {
		t.Fatalf("a second follow-up: %q", r.mind.turns)
	}
	r.utter("next one")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "screen"})
	r.reply("Here's the next one.")
	if len(r.mind.turns) != 3 {
		t.Fatalf("a follow-up after words: %q", r.mind.turns)
	}
}

// a reply that timed out after a tool call: no follow-up (the model answered nothing; another turn
// would only wait again)
func TestNoFollowUpAfterTimeout(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, ReplyTimeout: time.Millisecond})
	r.utter("Nina, what alarms do I have")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "home_timers"})
	time.Sleep(5 * time.Millisecond)
	r.e.onTick()
	if !r.has("no_reply") || r.has("silent_after_tool") || len(r.mind.turns) != 1 {
		t.Fatalf("after a timeout: %v %q", r.evs, r.mind.turns)
	}
}

func TestReplyTimeoutExpiresTheTurnBeforeTheNextNote(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
	r.e.onTyped("Find what time the bakery closes.")
	old := r.e.turnID
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.sentT = time.Now().Add(-2 * time.Second)
	r.e.onTick()
	r.e.tryNote()
	if len(r.mind.expired) != 1 || r.mind.expired[0] != old || r.mind.cancelled != 0 {
		t.Fatalf("timed-out turn %d was not expired: expired %v, cancelled %d", old, r.mind.expired, r.mind.cancelled)
	}
	if len(r.mind.turns) != 2 || r.mind.turns[1] != "NOTE (urgent): The tea timer is up." {
		t.Fatalf("urgent turn did not follow timeout: %q", r.mind.turns)
	}
	r.e.onMind(live.MindEvent{Turn: old, Kind: live.MindDone})
	if !r.e.replying || r.e.turnID == old {
		t.Fatal("late completion ended the urgent note")
	}
}

func TestReplyTimeoutResetsAMindThatOnlySupportsCancel(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
	r.e.mind = struct{ Mind }{r.mind}
	r.e.onTyped("Find what time the bakery closes.")
	old := r.e.turnID
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.sentT = time.Now().Add(-2 * time.Second)
	r.e.onTick()
	if r.mind.cancelled != 1 || r.mind.closed != 1 {
		t.Fatalf("timed-out session was not reset: cancelled %d, closed %d", r.mind.cancelled, r.mind.closed)
	}
	r.e.tryNote()
	r.e.onMind(live.MindEvent{Turn: old, Kind: live.MindDone})
	if len(r.mind.turns) != 2 || !r.e.replying || r.e.turnID == old {
		t.Fatalf("old completion disturbed the next note: turns %q, replying %v", r.mind.turns, r.e.replying)
	}
}

func TestReplyTimeoutAllowsAnInFlightTool(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second})
	r.e.onTyped("Find what time the bakery closes.")
	id := r.e.turnID
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindTool, Text: "lookup"})
	r.e.sentT = time.Now().Add(-15 * time.Second)
	r.mind.toolRunning = true
	r.e.onTick()
	if r.has("no_reply") || !r.e.replying {
		t.Fatal("an in-flight tool consumed the reply budget")
	}
	r.mind.toolRunning = false
	r.mind.toolSent = time.Now().Add(-3 * time.Second)
	r.e.onTick()
	r.reply("The bakery closes at six.")
	if r.has("no_reply") || len(r.mind.expired) != 0 || r.spk.written == 0 || r.e.replying {
		t.Fatal("the reply arrived within the budget after the tool result but did not play")
	}
}

func TestToolDeadlineRemainsActiveAfterSpokenPrelude(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second})
	r.e.onTyped("Find what time the bakery closes.")
	id := r.e.turnID
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindTool, Text: "lookup"})
	r.mind.toolRunning, r.mind.toolExpired = true, true
	r.e.onTick()
	if r.e.replying || r.spk.cuts != 1 || len(r.mind.expired) != 1 || r.mind.expired[0] != id {
		t.Fatalf("the spoken prelude prevented timeout: replying %v cuts %d expired %v", r.e.replying, r.spk.cuts, r.mind.expired)
	}
}

func TestUndeliveredUrgentNotesReturnToTheQueue(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(*rig)
	}{
		{"timeout", func(r *rig) {
			r.e.sentT = time.Now().Add(-2 * time.Second)
			r.e.onTick()
		}},
		{"transport closed", func(r *rig) {
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindClosed})
		}},
		{"person interrupted", func(r *rig) { r.e.cut() }},
		{"playback failed", func(r *rig) {
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
			r.e.onSpkDone(false)
		}},
		{"connection failed", func(r *rig) {
			r.mind.err = errors.New("test connection unavailable")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
			note := Note{Level: Urgent, Text: "The tea timer is up."}
			r.e.onNote(note)
			if tt.name == "connection failed" {
				tt.end(r)
				r.e.tryNote()
			} else {
				r.e.tryNote()
				tt.end(r)
			}
			if len(r.e.pending) != 1 || r.e.pending[0] != note {
				t.Fatalf("undelivered note was lost: %v", r.e.pending)
			}
		})
	}
}

func TestRetriedNoteClearsAfterItPlays(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.e.tryNote()
	first := r.e.turnID
	r.e.sentT = time.Now().Add(-2 * time.Second)
	r.e.onTick()
	if r.e.noteRetryDelay != time.Second {
		t.Fatalf("initial retry after %v, want 1s", r.e.noteRetryDelay)
	}
	r.e.noteRetryAt = time.Time{}
	r.e.tryNote()
	if r.e.turnID == first || len(r.mind.turns) != 2 || r.mind.turns[0] != r.mind.turns[1] {
		t.Fatalf("note was not retried on a new turn: %v", r.mind.turns)
	}
	r.reply("The tea timer is up.")
	r.e.tryNote()
	if len(r.mind.turns) != 2 || len(r.e.pending) != 0 || len(r.e.notesInTurn) != 0 || r.e.noteRetryDelay != 0 {
		t.Fatalf("delivered note was retried again: %v", r.mind.turns)
	}
}

func TestNoteRetriesBackOffAtMostThirtySeconds(t *testing.T) {
	r := newRig(t, Config{})
	r.mind.err = errors.New("test connection unavailable")
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	for _, seconds := range []int{1, 2, 4, 8, 16, 30, 30} {
		r.e.noteRetryAt = time.Time{}
		r.e.tryNote()
		if want := time.Duration(seconds) * time.Second; r.e.noteRetryDelay != want || len(r.e.pending) != 1 {
			t.Fatalf("retry after %v with %d notes pending, want %v with one note pending", r.e.noteRetryDelay, len(r.e.pending), want)
		}
	}
}

// A paragraph cut at its pauses: the next piece starts before the last one's final comes (the
// transcriber lags the endpointer), so its final lands while she replies to the first: it is her next
// turn, joined with any other, in order (it had been dropped as busy: only the first piece reached her).
func TestBusyQueued(t *testing.T) {
	end := audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond}
	// queued: the person's next piece began before the first's final (the endpointer cut a paragraph at its
	// pauses), so it is the person's, not her echo; its final arrives while she replies: her next turn
	t.Run("queued", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 0})
		r.e.onVad(audio.Event{Kind: audio.Start})
		s1 := r.e.seq
		r.e.onHeard(live.Heard{Seq: s1, Text: "Nina, I need an alarm"})
		r.e.onVad(end)
		r.e.onVad(audio.Event{Kind: audio.Start}) // the next piece, before the first's final
		s2 := r.e.seq
		r.e.onHeard(live.Heard{Seq: s1, Text: "Nina, I need an alarm", Final: true}) // her turn begins
		r.e.onHeard(live.Heard{Seq: s2, Text: "at eight tomorrow"})
		r.e.onVad(end)
		r.e.onHeard(live.Heard{Seq: s2, Text: "at eight tomorrow", Final: true}) // while she replies
		if !r.has("busy_queued") || len(r.mind.turns) != 1 {
			t.Fatalf("the second piece not queued: turns %q", r.mind.turns)
		}
		r.reply("Sure.")
		if len(r.mind.turns) != 2 || !strings.Contains(r.mind.turns[1], "at eight tomorrow") {
			t.Fatalf("her next turn: %q", r.mind.turns)
		}
	})
	// barge: the next piece began after her turn did (it may be her own voice until its words say otherwise);
	// new words cut her reply, and they are her next turn
	t.Run("barge", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 0})
		r.e.onVad(audio.Event{Kind: audio.Start})
		s1 := r.e.seq
		r.e.onHeard(live.Heard{Seq: s1, Text: "Nina, I need an alarm"})
		r.e.onVad(end)
		r.e.onHeard(live.Heard{Seq: s1, Text: "Nina, I need an alarm", Final: true}) // her turn begins
		r.e.onVad(audio.Event{Kind: audio.Start})
		s2 := r.e.seq
		r.e.onHeard(live.Heard{Seq: s2, Text: "at eight tomorrow"})
		r.e.onVad(end)
		r.e.onHeard(live.Heard{Seq: s2, Text: "at eight tomorrow", Final: true})
		if !r.has("barge_in") || len(r.mind.turns) != 2 || r.mind.turns[1] != "at eight tomorrow" {
			t.Fatalf("the second piece did not cut her reply: turns %q", r.mind.turns)
		}
	})
}

// While program audio plays (a video with its sound, the radio), what the mic hears may be the song's words: her
// name for every turn, she sleeps after each reply (not told: her screens keep the video), and words without her
// name while she replies are dropped, not queued as her next turn. Off again, the follow-up window is back.
func TestProgramAudioNeedsHerName(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.utter("Nina, play some jazz")
	r.e.Program(true) // the radio starts while she replies
	if !r.e.Attn.Awake() {
		t.Fatal("asleep in the middle of her reply")
	}
	r.utter("baby I love you so") // the song, while she replies
	if r.has("busy_queued") || r.has("barge_in") || r.e.after != "" {
		t.Fatalf("a lyric queued as her next turn: %q", r.e.after)
	}
	r.reply("Playing jazz.")
	if r.e.Attn.Awake() || !r.has("program_sleep") {
		t.Fatal("awake after her reply while the radio plays")
	}
	if len(r.told) == 0 || r.told[len(r.told)-1] {
		t.Fatalf("asleep as told (her screens would close the video): %v", r.told)
	}
	r.utter("and the night goes on") // the song again: asleep, no name
	if len(r.mind.turns) != 1 {
		t.Fatalf("a lyric reached her: %q", r.mind.turns)
	}
	r.utter("Nina, louder")
	if len(r.mind.turns) != 2 {
		t.Fatalf("her name did not wake her: %q", r.mind.turns)
	}
	r.reply("Louder.")
	if r.e.Attn.Awake() {
		t.Fatal("awake after the second reply")
	}
	if len(r.mind.context) == 0 || !strings.Contains(r.mind.context[0], "do not end a reply with a question") {
		t.Fatalf("she was not told: %q", r.mind.context)
	}
	r.e.Program(false)
	if !strings.Contains(r.mind.context[len(r.mind.context)-1], "without your name again") {
		t.Fatalf("not told it ended: %q", r.mind.context)
	}
	r.utter("Nina, stop the music")
	r.reply("Stopped.")
	if !r.e.Attn.Awake() {
		t.Fatal("asleep after a reply with no program audio")
	}
	r.utter("what's the weather") // the follow-up window, as before
	if len(r.mind.turns) != 4 {
		t.Fatalf("the follow-up did not pass: %q", r.mind.turns)
	}
}

// Program audio starting while she is awake and silent: she sleeps at once.
func TestProgramAudioWhileAwakeSleepsNow(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.e.Program(true)
	if r.e.Attn.Awake() {
		t.Fatal("awake with the radio on")
	}
	r.utter("what's the weather")
	if len(r.mind.turns) != 0 {
		t.Fatalf("heard without her name: %q", r.mind.turns)
	}
}

// The radio playing, a wake by hand (the mic tapped) is the person turning to her: the next words are hers without
// her name, as Wake says, while its window lasts; after it a lyric is the song's again (the car, 2026-12-29: the mic
// tapped over the music, "Stop music please." was put aside as the song's, and the music played on).
func TestProgramAudioWakeByHandOpensItsWindow(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.e.Program(true)
	r.e.Wake()
	r.utter("Stop music please.")
	if len(r.mind.turns) != 1 || r.mind.turns[0] != "Stop music please." || r.has("program_aside") {
		t.Fatalf("the words after the tap were not hers: turns %q", r.mind.turns)
	}
	r.reply("Stopped.")
	r.e.Wake()
	r.e.addressed = time.Now().Add(-time.Second) // the tap's window is over
	r.utter("dancing all night long")
	if len(r.mind.turns) != 1 || !r.has("program_aside") {
		t.Fatalf("a lyric after the window reached her: turns %q", r.mind.turns)
	}
}

// The radio playing and she awake, a stop for it said to her is hers without her name (stopCall's own rule: awake,
// it needs none); other words without her name stay the song's.
func TestProgramAudioStopWhileAwakeNeedsNoName(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.e.Program(true)
	r.e.Wake()
	r.e.addressed = time.Now().Add(-time.Second) // awake, outside any window
	r.utter("baby I love you so")
	if len(r.mind.turns) != 0 || !r.has("program_aside") {
		t.Fatalf("a lyric reached her: turns %q", r.mind.turns)
	}
	r.utter("stop the music")
	if len(r.mind.turns) != 1 || r.mind.turns[0] != "stop the music" {
		t.Fatalf("the stop said to her awake was put aside: turns %q", r.mind.turns)
	}
	r.reply("Stopped.")
	r.e.Wake()
	r.e.addressed = time.Now().Add(-time.Second)
	r.utter("stop the video") // a film plays (the car, 2026-12-29)
	if len(r.mind.turns) != 2 || r.mind.turns[1] != "stop the video" {
		t.Fatalf("a stop for the film said to her awake was put aside: turns %q", r.mind.turns)
	}
}

// While program audio plays, words over her reply cut it only with her name in them.
func TestProgramAudioBargesOnlyWithHerName(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.e.Program(true)
	r.utter("Nina, what's on the radio")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "It is a jazz station from Paris."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.utter("dancing all night long")
	if r.has("barge_in") || !r.e.replying {
		t.Fatal("a lyric cut her reply")
	}
	r.utter("Nina stop")
	if !r.has("barge_in") {
		t.Fatal("her name did not cut her reply")
	}
}

// The radio playing, her name alone wakes her and her "Yes?" does not put her back to sleep: the words the name was
// for are heard without it (Pascal, 2026-11-30: "Hey Nina." → "Yes, here.", asleep at once, then "Stop music."
// dropped as her echo, twice).
func TestProgramAudioListensAfterHerName(t *testing.T) {
	end := audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond}
	t.Run("words begun over her yes", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
		r.e.Program(true)
		r.utter("Hey Nina.")
		if !r.e.Attn.Awake() || len(r.mind.turns) != 1 {
			t.Fatalf("her name did not wake her: %q", r.mind.turns)
		}
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Yes, here."})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.e.onVad(audio.Event{Kind: audio.Start}) // the person, over her "Yes, here."
		s := r.e.seq
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
		r.e.onSpkDone(true)
		if !r.e.Attn.Awake() || r.has("program_sleep") {
			t.Fatal("asleep right after her yes")
		}
		r.e.onVad(end)
		r.e.onHeard(live.Heard{Seq: s, Text: "Stop music.", Final: true})
		if r.has("echo") || len(r.mind.turns) != 2 || r.mind.turns[1] != "Stop music." {
			t.Fatalf("the command was not hers: turns %q", r.mind.turns)
		}
		r.reply("Stopped.")
		if r.e.Attn.Awake() {
			t.Fatal("awake after the command's reply while the radio plays")
		}
	})
	t.Run("words ended within her yes", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
		r.e.Program(true)
		r.utter("Nina")
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Yes?"})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.utter("Yes? stop the music")
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
		r.e.onSpkDone(true)
		if len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "stop the music") {
			t.Fatalf("the command was dropped: turns %q", r.mind.turns)
		}
	})
	t.Run("nothing more", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, ProgramListen: 20 * time.Millisecond})
		r.e.Program(true)
		r.utter("Nina")
		r.reply("Yes?")
		if !r.e.Attn.Awake() || !r.has("program_listen") {
			t.Fatal("not listening after her yes")
		}
		(<-r.e.Ctl)(r.e)
		if r.e.Attn.Awake() || !r.has("program_listen_over") {
			t.Fatal("still awake after the window, the radio playing")
		}
		r.utter("and the night goes on")
		if len(r.mind.turns) != 1 {
			t.Fatalf("a lyric reached her after the window: %q", r.mind.turns)
		}
	})
	t.Run("a request is not her name alone", func(t *testing.T) {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
		r.e.Program(true)
		r.utter("Nina, louder")
		r.reply("Louder.")
		if r.e.Attn.Awake() || r.has("program_listen") {
			t.Fatal("listening after a request's reply")
		}
	})
}

// Heeding: from her name spotted (before she is awake) for as long as she is awake, so what plays stays down through
// the turns' gaps; a name the words deny lets go heedWait after its utterance (the user, 2026-11-30: "the volume
// fluctuated on wake/asleep, and from the wake word to awake the music bursts").
func TestHeedingFromHerNameWhileAwake(t *testing.T) {
	end := audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond}
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.e.Program(true)
	r.e.onVad(audio.Event{Kind: audio.Start})
	s := r.e.seq
	r.e.spotted("NINA")
	if !r.e.heeding || r.e.Attn.Awake() {
		t.Fatal("not heeding at her name, before she wakes")
	}
	r.e.onVad(end)
	r.e.heed()
	if !r.e.heeding {
		t.Fatal("let go between her name and her waking")
	}
	r.e.onHeard(live.Heard{Seq: s, Text: "Nina", Final: true})
	r.reply("Yes?")
	r.e.heed()
	if !r.e.heeding || !r.e.Attn.Awake() {
		t.Fatal("not heeding while she listens after her yes")
	}
	r.e.programRest()
	r.e.heed()
	if r.e.heeding {
		t.Fatal("heeding asleep")
	}

	// a name the words deny
	r.e.onVad(audio.Event{Kind: audio.Start})
	s = r.e.seq
	r.e.spotted("NINA")
	r.e.onVad(end)
	r.e.onHeard(live.Heard{Seq: s, Text: "nine of them", Final: true})
	r.e.heed()
	if !r.e.heeding {
		t.Fatal("let go before the words could come")
	}
	r.e.uttEnd = time.Now().Add(-heedWait - time.Second)
	r.e.heed()
	if r.e.heeding {
		t.Fatal("still heeding a denied name")
	}
}

// her name with no pitch the tracker found, but a voice the neural detector heard (through an echo canceller): her
// name, not a phantom (the user, 2026-11-30: two of three dropped were the person calling her); clicks it did not
// hear stay a phantom; too long a sound stays one even heard
func TestNameHeardWithoutPitch(t *testing.T) {
	r := newRig(t, Config{StartAsleep: true})
	say := func(text string, voiced time.Duration, heard bool) {
		r.e.onVad(audio.Event{Kind: audio.Start})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Confirmed: heard})
		r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
	}
	say("Nina.", 1400*time.Millisecond, false) // clicks
	say("Nina.", 4*time.Second, true)          // speech it could not make out
	if r.e.Attn.Awake() || len(r.mind.turns) != 0 {
		t.Fatalf("woken by clicks or a long sound: %v", r.mind.turns)
	}
	say("Nina.", 1020*time.Millisecond, true) // 2026-11-30 20:38: voiced 1.02 s, no pitch, heard
	if !r.e.Attn.Awake() {
		t.Fatal("her name, heard as a voice, dropped as a phantom")
	}
}

type fakeTTS struct{ said []string }

func (f *fakeTTS) Say(t string) ([]byte, error) {
	f.said = append(f.said, t)
	return make([]byte, 4800), nil
}

// her voice unreachable (the network down, 2026-11-30): her name is answered at once by the fallback voice, whatever
// voice the person chose, not left in silence
func TestUnreachableVoiceIsSaid(t *testing.T) {
	tts := &fakeTTS{}
	r := newRig(t, Config{Fallback: tts})
	r.mind.err = errors.New("voice: not reached within 8s")
	r.utter("Nina, what time is it?")
	if len(tts.said) != 1 || !strings.Contains(tts.said[0], "can't reach my voice") || r.spk.written == 0 || !r.has("mind_error") {
		t.Fatalf("said %q, written %d", tts.said, r.spk.written)
	}
}

// her mind unreachable with no voice to say so (setup mode: no key yet, nina-controller 2026-12-10): a typed line's
// reply is her words, shown (a "said" and the reply_done's said), the host's when it has them. CONTROLS: the host's
// "" leaves her default sentence; with a voice, the words are said, not only shown.
func TestUnreachableWithNoVoiceIsShown(t *testing.T) {
	host := "I have no voice yet: my key is not set. My setup, on this screen, asks for it."
	r := newRig(t, Config{Unreachable: func(error) string { return host }})
	r.mind.err = errors.New("voice: no key")
	r.e.onTyped("hello?")
	if len(r.dones) != 1 || r.dones[0] != host || len(r.chunks) != 1 || r.chunks[0] != host || !r.has("mind_error") {
		t.Fatalf("reply_done %q, said %q", r.dones, r.chunks)
	}
	r = newRig(t, Config{Unreachable: func(error) string { return " " }})
	r.mind.err = errors.New("voice: no key")
	r.e.onTyped("hello?")
	if len(r.dones) != 1 || !strings.Contains(r.dones[0], "can't reach my voice") {
		t.Fatalf("CONTROL: the host's empty words: %q", r.dones)
	}
	tts := &fakeTTS{}
	r = newRig(t, Config{Fallback: tts, Unreachable: func(error) string { return host }})
	r.mind.err = errors.New("voice: no key")
	r.e.onTyped("hello?")
	if len(tts.said) != 1 || tts.said[0] != host || r.spk.written == 0 {
		t.Fatalf("CONTROL: with a voice, said %q, written %d", tts.said, r.spk.written)
	}
}

// lateSpotter hears her name as the continuous detector does: a keyword waits until an utterance asks.
type lateSpotter struct{ hit string }

func (l *lateSpotter) Begin() {}
func (l *lateSpotter) Feed([]byte) string {
	h := l.hit
	l.hit = ""
	return h
}
func (l *lateSpotter) End() string { return l.Feed(nil) }

// The user's phone, 2026-12-01 20:56, the radio on: "Hey Nina" was written "嘿, 你呢?". What she answered a second
// time was her own name, the listening was over with it, and the question asked over that second "Yes?" was dropped
// as her echo: she woke, turned the radio down and slept.
func TestRadioHerNameMiswrittenKeepsHerListening(t *testing.T) {
	sp := &lateSpotter{}
	start := func(t *testing.T, voiced time.Duration, text string) (*rig, int) {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, Wake: "local", Spotter: sp})
		r.e.Program(true)
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: true})
		sp.hit = "NINA"
		r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("x")})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Pitched: 460 * time.Millisecond, Confirmed: true})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Yes?"})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
		return r, seq
	}
	ask := func(t *testing.T, r *rig, want int) {
		t.Helper()
		r.e.onVad(audio.Event{Kind: audio.Start, Confirmed: true}) // the question, begun over her "Yes?"
		q := r.e.seq
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
		r.e.onSpkDone(true)
		if r.e.replying { // (a second reply to what was left of the name)
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Yes?"})
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		}
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1200 * time.Millisecond, Pitched: 1140 * time.Millisecond, Confirmed: true})
		r.e.onHeard(live.Heard{Seq: q, Text: "What is the weather tomorrow?", Final: true})
		if r.e.replying && r.e.after != "" {
			r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
			r.e.onSpkDone(true)
		}
		if r.has("echo") || len(r.mind.turns) != want || !strings.HasSuffix(r.mind.turns[len(r.mind.turns)-1], "What is the weather tomorrow?") {
			t.Fatalf("the question was lost: turns %q", r.mind.turns)
		}
		r.reply("Cloudy.")
		if r.e.Attn.Awake() {
			t.Fatal("awake after the question's reply while the radio plays")
		}
	}
	t.Run("a name's length: no words of the person's", func(t *testing.T) {
		r, _ := start(t, 520*time.Millisecond, "嘿, 你呢?")
		if r.e.after != "" || !r.has("bare_miswritten") {
			t.Fatalf("her name was taken for a request: %q", r.e.after)
		}
		ask(t, r, 2)
	})
	t.Run("a little longer: answered, and she still listens", func(t *testing.T) {
		r, _ := start(t, 780*time.Millisecond, "stop it")
		if r.e.after != "stop it" {
			t.Fatalf("the words were not kept: %q", r.e.after)
		}
		ask(t, r, 3)
	})
	t.Run("CONTROL: words after her name are a request", func(t *testing.T) {
		r, _ := start(t, 520*time.Millisecond, "Nina, stop")
		if r.e.after != "stop" || r.has("bare_miswritten") {
			t.Fatalf("the request after her name was lost: %q", r.e.after)
		}
	})
}

// The user's phone, 20:55:57: "Nina" ended its own utterance before the detector had finished with it; its keyword
// went to the next utterance, the question, which has no name in it: the radio went down and the question was
// dropped. The words cannot deny a name that was never in their sound.
func TestHerNameHeardLateIsForTheNextWords(t *testing.T) {
	type name struct {
		voiced, pitched time.Duration
		confirmed       bool
		ago             time.Duration
	}
	said := name{260 * time.Millisecond, 240 * time.Millisecond, true, 660 * time.Millisecond}
	run := func(t *testing.T, n name, program bool, voiced time.Duration, text string) *rig {
		sp := &lateSpotter{}
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, Wake: "local", Spotter: sp})
		r.e.Program(program)
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: n.confirmed})
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: n.voiced, Pitched: n.pitched, Confirmed: n.confirmed})
		if !r.has("asleep_local") {
			t.Fatal("the rig: the first piece was not held back")
		}
		r.e.uttEnd = time.Now().Add(-n.ago)
		sp.hit = "NINA" // only now
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: true})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Pitched: voiced - 80*time.Millisecond, Confirmed: true})
		r.e.onHeard(live.Heard{Seq: seq, Text: text, Final: true})
		return r
	}
	long := 1140 * time.Millisecond
	for _, program := range []bool{true, false} {
		r := run(t, said, program, long, "What is the weather tomorrow?")
		if r.has("asleep_ignored") || len(r.mind.turns) != 1 || r.mind.turns[0] != "What is the weather tomorrow?" {
			t.Errorf("radio %v: the question was dropped: turns %q", program, r.mind.turns)
			continue
		}
		r.reply("Cloudy.")
		if r.e.Attn.Awake() == program {
			t.Errorf("radio %v: awake %v after the reply", program, r.e.Attn.Awake())
		}
	}
	if r := run(t, said, true, 400*time.Millisecond, "Stop."); r.has("bare_name") || len(r.mind.turns) != 1 || r.mind.turns[0] != "Stop." {
		t.Errorf("short words after her name were taken for the name: turns %q", r.mind.turns)
	}
	for what, n := range map[string]name{
		"a click before it":    {60 * time.Millisecond, 0, false, 300 * time.Millisecond},
		"no voice before it":   {400 * time.Millisecond, 0, false, 300 * time.Millisecond},
		"a sentence before it": {3 * time.Second, 2 * time.Second, true, 300 * time.Millisecond},
		"too long ago":         {260 * time.Millisecond, 240 * time.Millisecond, true, 4 * time.Second},
	} {
		if r := run(t, n, true, long, "and the night goes on"); len(r.mind.turns) != 0 || r.e.Attn.Awake() {
			t.Errorf("CONTROL, %s: a lyric woke her: turns %q", what, r.mind.turns)
		}
	}
}

// latePeak is lateSpotter with the continuous detector's Late: a keyword, or the score so far, after the end.
type latePeak struct {
	lateSpotter
	peak float32
}

func (l *latePeak) Late() (string, float32) { return l.Feed(nil), l.peak }

// The user's phone, 2026-12-01 21:20, the radio on: her name alone, five times, and nothing. The utterance asks the
// detector once more as it ends, 0.7 s after the voice; with the radio on the keyword came 0.6-1.4 s after it, and
// with no words after the name there was nothing left to take it.
func TestHerNameAloneHeardAfterItsEnd(t *testing.T) {
	run := func(program bool, voiced, pitched time.Duration, ago time.Duration, hit string) (*rig, *latePeak) {
		sp := &latePeak{peak: 0.19}
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, Wake: "local", Spotter: Spotters{&fakeSpotter{}, sp}})
		r.e.Program(program)
		r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: true})
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Pitched: pitched, Confirmed: true})
		r.e.onTick()
		if len(r.mind.turns) != 0 {
			t.Fatalf("woken by nothing: %q", r.mind.turns)
		}
		r.e.uttEnd = time.Now().Add(-ago)
		sp.hit = hit
		r.e.onTick()
		return r, sp
	}
	name, pitch := 440*time.Millisecond, 380*time.Millisecond
	for _, program := range []bool{true, false} {
		r, _ := run(program, name, pitch, 600*time.Millisecond, "NINA")
		if !r.e.Attn.Awake() || !r.has("name_late") || len(r.mind.turns) != 1 {
			t.Errorf("radio %v: her name, heard late, did not wake her: %q", program, r.mind.turns)
			continue
		}
		if r.e.heed(); !r.e.heeding {
			t.Error("the radio is not down while she answers")
		}
		r.reply("Yes?")
		r.e.onTick()
		if len(r.mind.turns) != 1 || !r.e.Attn.Awake() || program != r.has("program_listen") {
			t.Errorf("radio %v: turns %q, awake %v, listening %v", program, r.mind.turns, r.e.Attn.Awake(), r.has("program_listen"))
		}
	}
	r, _ := run(true, name, pitch, 2*time.Second, "NINA")
	if r.e.Attn.Awake() || !r.has("name_unheard") {
		t.Error("CONTROL: woken too late, or the score it reached is not in the log")
	}
	for what, v := range map[string][2]time.Duration{"a click": {60 * time.Millisecond, 0}, "no pitch": {name, 0}, "a sentence": {3 * time.Second, 2 * time.Second}} {
		if r, sp := run(true, v[0], v[1], 600*time.Millisecond, "NINA"); r.e.Attn.Awake() || sp.hit == "" {
			t.Errorf("CONTROL, %s: it woke her, or its keyword was taken", what)
		}
	}
	if r, _ := run(true, name, pitch, 600*time.Millisecond, ""); r.e.Attn.Awake() {
		t.Error("CONTROL: woken with no keyword")
	}
	// words begun before the tick: they get the keyword, as her name's words (TestHerNameHeardLateIsForTheNextWords)
	sp := &latePeak{}
	r = newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: true})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: name, Pitched: pitch, Confirmed: true})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre"), Confirmed: true})
	sp.hit = "NINA"
	if r.e.onTick(); sp.hit == "" || r.e.Attn.Awake() {
		t.Error("the tick took the open utterance's keyword")
	}
}

// B (the Pixel, 2026-12-05): asleep, her name in a sentence about her is not a call: "I told my friend that Nina is
// sleeping …" does not wake her. CONTROL: her name first, last, or set off by a comma wakes her.
func TestAsleepHerNameMustAddressHer(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.utter("I told my friend that Nina is sleeping and still listening to me.")
	if len(r.mind.turns) != 0 || r.e.Attn.Awake() {
		t.Fatalf("woken by a sentence about her: %q", r.mind.turns)
	}
	for _, call := range []string{"Nina, what time is it?", "What time is it, Nina?", "Hey Nina what time is it",
		"So, Nina, what time is it?", "Tell me, Nina, what time is it?"} {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
		r.utter(call)
		if len(r.mind.turns) != 1 {
			t.Errorf("CONTROL: %q did not wake her", call)
		}
	}
}

// Asleep, a request whose interim words called her by name is hers, also when the transcriber's final spells the name
// another way. CONTROL: a name never written, a sentence about her, and a final that differs in more than the name.
func TestAsleepANameLostInTheFinal(t *testing.T) {
	for _, c := range []struct {
		interims []string
		final    string
		hers     bool
	}{
		{[]string{"Nina", "Nina, what is", "Nina, what is playing?"}, "Neena what is playing?", true},
		{[]string{"What is playing, Nina?"}, "What is playing, Neena?", true},
		{[]string{"Neena what is playing?"}, "Neena what is playing?", false},
		{[]string{"Nina, what is playing?", "Neena, what is playing?"}, "Neena what is playing?", false},
		{[]string{"I told my friend that Nina is sleeping"}, "I told my friend that Neena is sleeping", false},
		{[]string{"Nina, what is playing?"}, "Mina, what is paying?", false},
		{[]string{"Nina"}, "Mina.", false},
	} {
		r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
		r.e.onVad(audio.Event{Kind: audio.Start})
		seq := r.e.seq
		for _, w := range c.interims {
			r.e.onHeard(live.Heard{Seq: seq, Text: w})
		}
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 1200 * time.Millisecond, Pitched: 900 * time.Millisecond})
		r.e.onHeard(live.Heard{Seq: seq, Text: c.final, Final: true})
		if got := len(r.mind.turns) == 1; got != c.hers || got != r.has("name_kept") {
			t.Errorf("%q, then %q: taken %v (%q)", c.interims, c.final, got, r.mind.turns)
		}
	}
}

type fakeNarrator struct {
	texts []string
	out   func([]byte)
	done  func(error)
	stops int
}

func (f *fakeNarrator) Speak(text string, out func([]byte), done func(error)) func() {
	f.texts, f.out, f.done = append(f.texts, text), out, done
	return func() { f.stops++ }
}

// pump hands the engine what the narrator sent (its events, as the loop would).
func (r *rig) pump() {
	for {
		select {
		case ev := <-r.e.NarrEv:
			r.e.onNarr(ev)
		default:
			return
		}
	}
}

func (r *rig) narrRig(t *testing.T) *fakeNarrator {
	n := &fakeNarrator{}
	r.e.SetNarrator(n)
	return n
}

// The maintainer, 2026-12-05: "move narration explanation to the secondary connection, make it unblocking". Her
// explanation is read by her second connection when the floor is free, never given to her main session (no "SAY"
// anywhere); it is on her screens at once; after it, her main session knows what she explained. CONTROL: her main
// session answers a new turn while the narrator reads, and the reading stops for it (main first).
func TestHerExplanationIsReadBesideHerMainSession(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	n := r.narrRig(t)
	r.utter("Nina, why do you play the music")
	r.e.Narrate("You moved on from jazz quickly, so I chose something calmer.") // ready while she replies
	if len(n.texts) != 0 || !r.has("explanation") {
		t.Fatalf("read over her reply, or not shown: %q %v", n.texts, r.evs)
	}
	r.reply("Let me look at what I did.")
	r.e.tryNarrate()
	if len(n.texts) != 1 {
		t.Fatalf("not read once the floor is free: %q", n.texts)
	}
	n.out(make([]byte, 4800))
	n.done(nil)
	r.pump()
	r.e.onSpkDone(true)
	if !r.has("narrator_said") || len(r.mind.context) == 0 || !strings.Contains(r.mind.context[len(r.mind.context)-1], "You explained") {
		t.Fatalf("her main session not told: %v %q", r.evs, r.mind.context)
	}
	for _, x := range append(append([]string{}, r.mind.turns...), r.turnTexts...) {
		if strings.Contains(x, "SAY") || strings.Contains(x, "jazz") {
			t.Fatalf("her explanation given to her main session: %q", x)
		}
	}
	// CONTROL: a new turn while it reads: her main session answers it, the reading stops at once, not resumed
	r.e.Narrate("A second explanation.")
	n.out(make([]byte, 4800))
	r.pump()
	cuts := r.spk.cuts
	r.e.onTyped("what time is it?")
	if n.stops != 1 || r.spk.cuts != cuts+1 || !r.has("narrator_cut") || len(r.mind.turns) != 2 {
		t.Fatalf("main first: stops %d cuts %d turns %q %v", n.stops, r.spk.cuts, r.mind.turns, r.evs)
	}
	r.e.onSpkDone(false) // the cut reading's player ends: not her reply's end
	if !r.e.replying {
		t.Fatal("her reply ended by the cut reading's player")
	}
	r.reply("It is ten.")
	r.e.tryNarrate()
	if len(n.texts) != 2 {
		t.Fatalf("resumed: %q", n.texts)
	}
}

// A barge-in (the person speaks) stops the reading at once; what was heard while it read is taken for its echo.
// CONTROL: the person speaking while nothing is read cuts nothing.
func TestABargeInCutsHerExplanation(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	n := r.narrRig(t)
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	if n.stops != 0 || r.has("narrator_cut") {
		t.Fatalf("CONTROL: cut with nothing read: %v", r.evs)
	}
	r.e.Narrate("The night scene turned the light off.")
	n.out(make([]byte, 4800))
	r.pump()
	r.e.onVad(audio.Event{Kind: audio.Start})
	if n.stops != 1 || r.spk.cuts != 1 || !r.has("narrator_cut") || !strings.Contains(r.mind.context[len(r.mind.context)-1], "not spoken") {
		t.Fatalf("barge-in: stops %d cuts %d %v %q", n.stops, r.spk.cuts, r.evs, r.mind.context)
	}
}

// No second connection (or it would not open): the explanation is on the screen, and her main session says so in a
// few words; it is never given the explanation to say. CONTROL: with one, her main session gets no turn for it.
func TestNoNarratorTheScreenAndAWord(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.e.Narrate("The night scene turned the light off.")
	if len(r.mind.turns) != 1 || !strings.Contains(r.mind.turns[0], "It's on the screen") || strings.Contains(r.mind.turns[0], "night scene") {
		t.Fatalf("without a narrator: %q", r.mind.turns)
	}
	r2 := newRig(t, Config{FollowUp: 10 * time.Second})
	n := r2.narrRig(t)
	r2.e.Narrate("The night scene turned the light off.")
	n.done(errors.New("no session"))
	r2.pump()
	if len(r2.mind.turns) != 1 || !strings.Contains(r2.mind.turns[0], "It's on the screen") {
		t.Fatalf("narrator failed: %q", r2.mind.turns)
	}
	r3 := newRig(t, Config{FollowUp: 10 * time.Second})
	r3.narrRig(t)
	r3.e.Narrate("The night scene turned the light off.")
	if len(r3.mind.turns) != 0 {
		t.Fatalf("CONTROL: a turn of her main session: %q", r3.mind.turns)
	}
}

// The radio playing (the maintainer, 2026-12-05, build 60): "Nina, stop" heard in the interim words reaches her as a
// stop for the radio even when the final transcript lost it. CONTROL: the radio off, the final is given as it is; the
// radio on, a stop without her name while she sleeps reaches nothing.
func TestAStopForTheRadioSurvivesAPartialTranscript(t *testing.T) {
	say := func(r *rig, interim, final string) {
		r.e.onVad(audio.Event{Kind: audio.Start})
		s := r.e.seq
		r.e.onHeard(live.Heard{Seq: s, Text: interim})
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
		r.e.onHeard(live.Heard{Seq: s, Text: final, Final: true})
	}
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	r.e.Program(true)
	say(r, "Nina, stop the", "Nina.")
	if len(r.mind.turns) != 1 || r.mind.turns[0] != bareName+config.DefaultWords.StopTail || !r.has("program_stop") {
		t.Fatalf("the stop was lost: %q", r.mind.turns)
	}
	c := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	say(c, "Nina, stop the", "Nina, what time")
	if len(c.mind.turns) != 1 || c.mind.turns[0] == bareName+config.DefaultWords.StopTail {
		t.Fatalf("CONTROL: the radio off: %q", c.mind.turns)
	}
	c2 := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	c2.e.Program(true)
	say(c2, "stop", "stop")
	if len(c2.mind.turns) != 0 {
		t.Fatalf("CONTROL: a stop without her name, asleep: %q", c2.mind.turns)
	}
}

// The radio playing, her "Yes?" to her name opens a 15 s window (8 s was too short), and words heard but not final
// keep it open past its end. CONTROL: with nothing heard, the window ends.
func TestHerListeningWaitsForWordsHeard(t *testing.T) {
	if programListen != 15*time.Second {
		t.Fatalf("the window: %s", programListen)
	}
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, ProgramListen: 20 * time.Millisecond})
	r.e.Program(true)
	r.utter("Nina")
	r.reply("Yes?")
	r.e.onVad(audio.Event{Kind: audio.Start})
	s := r.e.seq
	r.e.onHeard(live.Heard{Seq: s, Text: "stop the"})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.uttEnd = time.Now().Add(-5 * time.Second) // its end long ago: only the interim holds the window
	(<-r.e.Ctl)(r.e)
	if !r.e.Attn.Awake() || r.has("program_listen_over") {
		t.Fatal("asleep with words heard and their final to come")
	}
	r.e.onHeard(live.Heard{Seq: s, Text: "stop the radio", Final: true})
	if len(r.mind.turns) != 2 || r.mind.turns[1] != "stop the radio" {
		t.Fatalf("the words: %q", r.mind.turns)
	}

	c := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true, ProgramListen: 20 * time.Millisecond})
	c.e.Program(true)
	c.utter("Nina")
	c.reply("Yes?")
	(<-c.e.Ctl)(c.e)
	if c.e.Attn.Awake() || !c.has("program_listen_over") {
		t.Fatal("CONTROL: still awake with nothing heard")
	}
}

type hushLog struct{ calls []bool }

func (r *rig) hushRig() *hushLog {
	h := &hushLog{}
	r.e.SetHush(func(on bool, why string) { h.calls = append(h.calls, on) })
	return h
}

// Her name heard (the transcript's first words, interim allowed): every other sound stops, once per exchange.
// CONTROL: asleep, words without her name hush nothing.
func TestHushOnHerName(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	h := r.hushRig()
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Nina, what"})
	if len(h.calls) != 1 || !h.calls[0] || !r.has("hush") {
		t.Fatalf("no hush on her name in the interim: %v", h.calls)
	}
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 600 * time.Millisecond, Pitched: 500 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: r.e.seq, Text: "Nina, what time is it?", Final: true})
	if len(h.calls) != 1 {
		t.Fatalf("hushed twice in one exchange: %v", h.calls)
	}
	c := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	ch := c.hushRig()
	c.utter("the weather is nice today")
	if len(ch.calls) != 0 {
		t.Fatalf("CONTROL: hushed for words without her name: %v", ch.calls)
	}
}

// Awake, words meant for her (in the follow-up window) hush; an aside (no name, the window over) does not.
func TestNoHushForAnAside(t *testing.T) {
	r := newRig(t, Config{FollowUp: 50 * time.Millisecond})
	h := r.hushRig()
	r.e.Wake()
	r.e.addressed = time.Time{}
	r.e.lastSpoke = time.Now().Add(-time.Minute)
	r.utter("I told him yesterday about it")
	if len(h.calls) != 0 || !r.has("aside") {
		t.Fatalf("hushed for an aside: %v %v", h.calls, r.evs)
	}
	r.e.lastSpoke = time.Now() // CONTROL: in the follow-up window, words meant for her
	r.e.cfg.FollowUp = 10 * time.Second
	r.utter("and what about tomorrow")
	if len(h.calls) != 1 || !h.calls[0] {
		t.Fatalf("CONTROL: no hush for words meant for her: %v", h.calls)
	}
}

// What was hushed continues only once she sleeps (the maintainer, 2026-12-05): no timer on the floor. CONTROL: awake,
// free well past 2 s after her reply, it stays stopped. Hushed and awake, she sleeps after HushedAwakeFor without a
// turn, and it continues; "go to sleep" does it at once after her goodbye.
func TestContinueOnlyOnceAsleep(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, AwakeFor: 12 * time.Hour, HushedAwakeFor: time.Minute, StartAsleep: true})
	h := r.hushRig()
	r.utter("Nina, what time is it?")
	r.reply("It is ten.")
	past := time.Now().Add(-5 * time.Second)
	r.e.doneT, r.e.uttEnd, r.e.hushT, r.e.sentT = past, past, past, past
	r.e.maybeContinue()
	if len(h.calls) != 1 || !r.e.Attn.Awake() {
		t.Fatalf("CONTROL: continued 2 s after her reply, awake: %v", h.calls)
	}
	past = time.Now().Add(-2 * time.Minute) // the hushed-awake limit
	r.e.doneT, r.e.uttEnd, r.e.hushT, r.e.sentT = past, past, past, past
	r.e.maybeContinue()
	if r.e.Attn.Awake() || len(h.calls) != 2 || h.calls[1] || !r.has("continue") {
		t.Fatalf("not asleep and continued after the hushed limit: %v awake %v", h.calls, r.e.Attn.Awake())
	}

	g := newRig(t, Config{FollowUp: 10 * time.Second, AwakeFor: 12 * time.Hour, StartAsleep: true})
	gh := g.hushRig()
	g.utter("Nina, what time is it?")
	g.reply("It is ten.")
	g.utter("Nina, go to sleep")
	g.reply("Good night.")
	g.e.maybeContinue()
	if g.e.Attn.Awake() || len(gh.calls) != 2 || gh.calls[1] {
		t.Fatalf("\"go to sleep\": not continued at once: %v %q", gh.calls, g.mind.turns)
	}

	s2 := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	sh := s2.hushRig()
	s2.e.Program(true)
	s2.utter("Nina, louder")
	s2.reply("Louder.") // the radio playing: asleep after her reply
	s2.e.maybeContinue()
	if len(sh.calls) != 2 || sh.calls[1] {
		t.Fatalf("asleep after her reply, not continued: %v", sh.calls)
	}
}

// "Continue playing" resumes at once, is no turn of hers, and she sleeps (what plays plays only while she sleeps).
// CONTROL: other words are a turn.
func TestContinuePlayingIsAsked(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	h := r.hushRig()
	r.utter("Nina, continue playing")
	if len(r.mind.turns) != 0 || len(h.calls) != 2 || h.calls[1] {
		t.Fatalf("continue: turns %q, hush %v", r.mind.turns, h.calls)
	}
	r.utter("Nina, play the news")
	if len(r.mind.turns) != 1 {
		t.Fatalf("CONTROL: %q", r.mind.turns)
	}
}

// Her own voice and her narrator are never hushed: her reply plays and the reading goes on after a hush. CONTROL:
// the hush is logged.
func TestHerVoiceIsNeverHushed(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	n := r.narrRig(t)
	r.hushRig()
	r.e.Narrate("The night scene turned the light off.")
	n.out(make([]byte, 4800))
	r.pump()
	w := r.spk.written
	r.e.Hush("name")
	if n.stops != 0 || !r.has("hush") {
		t.Fatalf("the narrator hushed: %d", n.stops)
	}
	n.out(make([]byte, 4800))
	r.pump()
	if r.spk.written <= w {
		t.Fatal("her narrator's voice not played after the hush")
	}
}

// Another persona's names wake her (persona-plugin s-76e348cd), with a greeting before them; Nina's no longer; her
// attention as it was (asleep stays asleep). CONTROL: no name given: nothing changes.
func TestAnotherPersonasNamesWakeHer(t *testing.T) {
	r := newRig(t, Config{StartAsleep: true})
	r.e.SetNames([]string{"Solenne"})
	if r.e.Attn.Awake() {
		t.Fatal("woken by the switch itself")
	}
	if ok, _ := r.e.Attn.MatchWake("hey Solenne what time is it"); !ok {
		t.Error("her name does not wake her")
	}
	if ok, _ := r.e.Attn.MatchWake("Nina what time is it"); ok {
		t.Error("Nina's name still wakes the stand-in")
	}
	a := r.e.Attn
	r.e.SetNames(nil)
	if r.e.Attn != a {
		t.Error("CONTROL: no name changed her names")
	}
}

// Another persona's name alone (persona-plugin s-76e348cd; the user, 2026-12-06: "Hey Solenne" came to her as "hey
// Nina"): what a bare name stands for is the persona's name. CONTROL: Nina's with no persona set.
func TestABareNameIsThePersonasOwn(t *testing.T) {
	r := newRig(t, Config{})
	if r.e.nameWord() != "Nina" {
		t.Fatalf("CONTROL: %q", r.e.nameWord())
	}
	r.e.SetNames([]string{"Solenne"})
	if r.e.nameWord() != "Solenne" {
		t.Fatalf("the stand-in's bare name: %q", r.e.nameWord())
	}
	r.e.Attn.State = attention.Asleep
	r.e.Attn.OnUtterance(strings.ToLower(r.e.nameWord()))
	if !r.e.Attn.Awake() {
		t.Error("her own name as if said did not wake her")
	}
}

// 2026-12-10: her sound off, a note's long reply was shown whole, but the voice's turn had not ended at the 10 s
// reply timeout: the note was given up and said again, 7 times. A shown reply's text still coming keeps it under
// way, and one the timeout ends after its text was shown is delivered: said once.
func TestAShownNoteCutByTheTimeoutIsSaidOnce(t *testing.T) {
	r := newRig(t, Config{Silent: true, Spoken: true, ReplyTimeout: time.Second})
	r.e.onNote(Note{Level: Urgent, Text: "Transitous says the RE 5 is cancelled."})
	r.e.tryNote()
	r.e.sentT = time.Now().Add(-2 * time.Second) // a long reply: past the budget since its turn was sent
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Transitous says the RE 5 is cancelled. "})
	r.e.onTick()
	if r.has("no_reply") || !r.e.replying {
		t.Fatal("a shown reply whose text is still coming was given up")
	}
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "You could reserve another journey."})
	r.e.shownT = time.Now().Add(-2 * time.Second) // its text stopped; the voice's turn never ends
	r.e.onTick()
	if !r.has("no_reply") || r.e.replying {
		t.Fatal("the timeout did not end the reply once its text stopped")
	}
	r.e.noteRetryAt = time.Time{}
	r.e.tryNote()
	if len(r.mind.turns) != 1 || len(r.e.pending) != 0 || len(r.e.notesInTurn) != 0 || r.e.noteRetryDelay != 0 {
		t.Fatalf("a note shown whole was said again: turns %q pending %v", r.mind.turns, r.e.pending)
	}
}

// control: her sound off, a note whose reply showed nothing before the timeout is retried
func TestAShownNoteWithNothingShownIsRetried(t *testing.T) {
	r := newRig(t, Config{Silent: true, Spoken: true, ReplyTimeout: time.Second})
	note := Note{Level: Urgent, Text: "Transitous says the RE 5 is cancelled."}
	r.e.onNote(note)
	r.e.tryNote()
	r.e.sentT = time.Now().Add(-2 * time.Second)
	r.e.onTick()
	if !r.has("no_reply") || len(r.e.pending) != 1 || r.e.pending[0] != note {
		t.Fatalf("a note with nothing shown was not kept for a retry: %v", r.e.pending)
	}
}

// control: played aloud (sound on), text alone is not delivery: a reply cut with no audio played is retried
func TestAPlayedNoteCutWithTextOnlyIsRetried(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
	note := Note{Level: Urgent, Text: "Transitous says the RE 5 is cancelled."}
	r.e.onNote(note)
	r.e.tryNote()
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "Transitous says"})
	r.e.sentT = time.Now().Add(-2 * time.Second)
	r.e.onTick()
	if !r.has("no_reply") || len(r.e.pending) != 1 {
		t.Fatalf("a played note cut before any sound was not kept for a retry: %v", r.e.pending)
	}
}

// A note marked "said asleep" (her rules' say_now: an office greeting) is spoken while she sleeps, opens nothing (the
// transcriber gets no audio for it) and leaves her asleep; unmarked, the same note is filtered asleep as always, and
// the narration knob holds a marked one too.
func TestANoteMarkedAsleepIsSaidWithoutWakingHer(t *testing.T) {
	if n, ok := ParseNote("important+asleep"); !ok || !n.Asleep || n.Level != Important {
		t.Fatalf("ParseNote: %+v %v", n, ok)
	}
	if n, ok := ParseNote("important"); !ok || n.Asleep {
		t.Fatal("ParseNote: an unmarked level")
	}
	r := newRig(t, Config{Knob: Important, StartAsleep: true})
	if r.e.Attn.Awake() {
		t.Fatal("the rig starts awake")
	}
	r.e.onNote(Note{Level: Important, Text: "somebody came in (unmarked)"}) // the control
	if len(r.e.pending) != 0 {
		t.Fatal("an unmarked note queued while she sleeps")
	}
	r.e.onNote(Note{Level: Important, Text: "somebody came in: greet them", Asleep: true})
	r.e.tryNote()
	if len(r.mind.turns) != 1 || r.mind.turns[0] != "NOTE (important): somebody came in: greet them" {
		t.Fatalf("the marked note was not said: %v", r.mind.turns)
	}
	begun, heard := len(r.ears.begun), r.ears.audio
	r.reply("Good morning!")
	if r.spk.written == 0 {
		t.Fatal("nothing played")
	}
	if r.e.Attn.Awake() || r.e.listening {
		t.Fatalf("awake after the note: awake %v listening %v", r.e.Attn.Awake(), r.e.listening)
	}
	if len(r.ears.begun) != begun || r.ears.audio != heard {
		t.Fatalf("the note opened the transcriber: begun %v audio %d", r.ears.begun, r.ears.audio)
	}
	r.e.SetKnob(Urgent) // the person asked for urgent things only
	r.e.onNote(Note{Level: Important, Text: "somebody came in again", Asleep: true})
	if len(r.e.pending) != 0 {
		t.Fatal("the knob did not hold a marked note")
	}
}

// A lone name in the final, with interims that never wrote it, is not her name: the Pixel, 2026-12-10 (the person
// said "Hey Teodor" to the tablet; the phone's transcriber, hinted with "Nina", gave these). Its six bare-name finals
// as fixtures, by their interims. CONTROLS: the real calls of the same log, each with her name in an interim, wake
// her; a final with no interim at all is judged by its sound as before; her wake word's keyword backs a lone final.
func TestALoneNameNeedsAnInterimThatWroteIt(t *testing.T) {
	call := func(r *rig, interims []string, final string, voiced time.Duration) {
		r.e.onVad(audio.Event{Kind: audio.Start})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End, Voiced: voiced, Pitched: voiced * 8 / 10})
		for _, i := range interims {
			r.e.onHeard(live.Heard{Seq: seq, Text: i})
		}
		r.e.onHeard(live.Heard{Seq: seq, Text: final, Final: true})
	}
	for _, c := range []struct {
		name     string
		interims []string
		final    string
		voiced   time.Duration
		wakes    bool
	}{
		{"seq 20: another language, then her name", []string{"Não entendi."}, "Nina", 300 * time.Millisecond, false},
		{"seq 21: her name read back in quotes", []string{"'Nina'", "meteo d'or"}, "Nina", 520 * time.Millisecond, false},
		{"seq 21 typographic quotes", []string{"“Nina.”"}, "Nina.", 520 * time.Millisecond, false},
		{"real 12-09 13:32", []string{"Hey", "Hey Nina"}, "Hey Nina.", 560 * time.Millisecond, true},
		{"real 12-10 19:15:16", []string{"Hey Nina"}, "Hey Nina.", 600 * time.Millisecond, true},
		{"real 12-10 19:15:58", []string{"Nina"}, "Nina", 450 * time.Millisecond, true},
		{"CONTROL: no interim at all, a name's sound", nil, "Nina.", 500 * time.Millisecond, true},
		{"CONTROL: no interim at all, a knock", nil, "Nina.", 120 * time.Millisecond, false},
	} {
		r := newRig(t, Config{StartAsleep: true})
		call(r, c.interims, c.final, c.voiced)
		if r.e.Attn.Awake() != c.wakes {
			t.Errorf("%s: awake %v, want %v", c.name, r.e.Attn.Awake(), c.wakes)
		}
	}
	// her own wake word heard it: a second witness, whatever the interims
	sp := &fakeSpotter{on: map[string]bool{"nina": true}}
	r := newRig(t, Config{StartAsleep: true, Wake: "local", Spotter: sp})
	r.e.onVad(audio.Event{Kind: audio.Start, PCM: []byte("pre")})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.Audio, PCM: []byte("nina")})
	r.e.onVad(audio.Event{Kind: audio.End, Voiced: 400 * time.Millisecond, Pitched: 300 * time.Millisecond})
	r.e.onHeard(live.Heard{Seq: seq, Text: "meteo"})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Nina.", Final: true})
	if !r.e.Attn.Awake() {
		t.Error("CONTROL: her wake word heard her name: not woken")
	}
}

// A call to another persona she knows is not hers, asleep or awake, and is logged. CONTROLS: her own name in the
// same shape wakes her; the other's name later in a sentence is a request like any other.
func TestACallToAnotherPersonaIsNotHers(t *testing.T) {
	r := newRig(t, Config{StartAsleep: true})
	r.e.SetOthers([]string{"Teodor", "Elio"})
	r.utter("Hey Teodor.")
	if r.e.Attn.Awake() || !r.has("not_hers") {
		t.Fatal("asleep: a call to Teodor woke her")
	}
	r.utter("Hey Nina.")
	if !r.e.Attn.Awake() {
		t.Fatal("CONTROL: her own name did not wake her")
	}
	r.reply("Yes?")
	n := len(r.mind.turns)
	r.utter("Elio, what time is it?")
	if len(r.mind.turns) != n {
		t.Fatalf("awake: a call to Elio was answered: %q", r.mind.turns)
	}
	r.utter("Tell me what Teodor said yesterday.")
	if len(r.mind.turns) != n+1 {
		t.Fatalf("CONTROL: a request naming Teodor later was dropped: %q", r.mind.turns)
	}
}

// A silent reply whose every tool call owed the person nothing (each result marked quiet) is silent by right: no
// follow-up asks the model to speak (a request said to someone else, refused: "say nothing of it"). CONTROLS: a quiet
// call beside one that is not still gets its follow-up; so does a call that is not quiet (TestSilentAfterTool).
func TestAQuietCallLeftUnsaidIsNotFollowedUp(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second})
	r.utter("Nina, but Elena, turn that down")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "lights"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindToolQuiet, Text: "lights"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	if len(r.mind.turns) != 1 || r.has("silent_after_tool") {
		t.Fatalf("a quiet call was followed up: %q", r.mind.turns)
	}
	// its silence is told to the model with the next turn, as right (no example of an empty reply), asking nothing now
	if n := len(r.mind.context); n == 0 || !strings.Contains(r.mind.context[n-1], "rightly said nothing") {
		t.Fatalf("the silence by right not told: %q", r.mind.context)
	}
	told := len(r.mind.context)
	r.utter("Nina, turn that down and play some jazz")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "lights"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindToolQuiet, Text: "lights"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindTool, Text: "music"})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
	if len(r.mind.turns) != 3 || !r.has("silent_after_tool") {
		t.Fatalf("CONTROL: a call not quiet beside it had no follow-up: %q", r.mind.turns)
	}
	if len(r.mind.context) != told {
		t.Errorf("CONTROL: a silence not by right was told as right: %q", r.mind.context[told:])
	}
}

// keyedFakeMind: a mind whose silent lines have keys, as the text mind's do.
type keyedFakeMind struct {
	fakeMind
	keyed map[string]string
}

func (f *keyedFakeMind) ContextKey(key, line string) {
	if line == "" {
		delete(f.keyed, key)
		return
	}
	f.keyed[key] = line
}

// A host's note with its key is taken back by Withdraw: waiting, after a turn the person cut (it would be retried:
// the question they answered while she asked it came back later, claudia's addendum 2), and as the silent line it
// became when filtered. CONTROLs: a note with another key, and one with none, stay.
func TestAWithdrawnNoteIsNeverSaidOrKnownAfter(t *testing.T) {
	r := newRig(t, Config{Spoken: true, ReplyTimeout: time.Second})
	ask := Note{Level: Urgent, Ask: true, Text: "Before the invented step, ask the person now.", Key: "ask:1"}
	other := Note{Level: Urgent, Text: "The tea timer is up.", Key: "ring:2"}
	r.e.onNote(ask)
	r.e.tryNote()
	r.e.cut() // the person spoke over it: back in the queue, to be said again
	r.e.onNote(other)
	r.e.Withdraw("ask:1")
	if len(r.e.pending) != 1 || r.e.pending[0] != other || len(r.e.notesInTurn) != 0 {
		t.Fatalf("after the withdrawal: pending %v, in turn %v", r.e.pending, r.e.notesInTurn)
	}

	km := &keyedFakeMind{keyed: map[string]string{}}
	r2 := newRig(t, Config{Spoken: true, Knob: Off}) // narration off: a plain note is filtered to a silent line
	r2.e.mind = km
	r2.e.onNote(Note{Level: Important, Text: "Before the invented step, ask.", Key: "ask:3"})
	r2.e.onNote(Note{Level: Important, Text: "The invented parcel came."})
	if km.keyed["ask:3"] == "" || len(km.context) != 1 {
		t.Fatalf("filtered: keyed %v, context %v", km.keyed, km.context)
	}
	r2.e.Withdraw("ask:3")
	if _, still := km.keyed["ask:3"]; still || len(km.context) != 1 {
		t.Fatalf("CONTROL: the keyed line gone, the plain one kept: keyed %v, context %v", km.keyed, km.context)
	}
}

// While she is paused for it, the person's utterance holds of her only the moment before the pause: their words are
// judged against her words heard last, not her whole reply (the emulator, 2026-12-19: "What time is it?" over her
// paused voice taken for her echo of "what" and "time" earlier in her reply; she went on). CONTROL: her own last words
// said while paused are her echo still (she goes on); and not paused, all she said stands as before.
func TestWhilePausedOnlyHerLastWordsAreEcho(t *testing.T) {
	said := "What a time it was for the old keeper. He had been there for years, watching the sea and the ships go by, " +
		"and every night he climbed the stairs to light the lamp at the top of the tower."
	start := func() *rig {
		r := newRig(t, Config{})
		r.utter("Nina, tell me a story.")
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.e.firstT = time.Now().Add(-time.Second)
		r.e.onVad(audio.Event{Kind: audio.Start})
		return r
	}
	r := start()
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "What time is it?", Final: true})
	if r.spk.cuts != 1 || len(r.mind.turns) != 2 || !strings.Contains(r.mind.turns[1], "time") {
		t.Fatalf("the person's question over her pause not taken: cuts %d, turns %v", r.spk.cuts, r.mind.turns)
	}
	// CONTROL: her words heard last before the pause (half her reply: "... the sea and the ships go by"), said again
	r = start()
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq = r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "watching the sea and the ships", Final: true})
	r.e.unduck(seq, "timeout")
	if r.spk.cuts != 0 || r.spk.paused || len(r.mind.turns) != 1 {
		t.Fatalf("her own last words taken: cuts %d, paused %v, turns %v", r.spk.cuts, r.spk.paused, r.mind.turns)
	}
}

// A stop word heard on the device over her voice (StopWord) ends it at once, and the person's turn is the word when
// the transcript lost it (the Pixel, 2026-12-19: "Stop" over her came back as Hindi "yes" and she resumed), the
// transcript's when it holds new words; with no utterance under way the word is the turn at once. CONTROLs: not
// speaking, nothing; her own word just heard (she says "wait"), her echo: nothing.
func TestAStopWordOnTheDeviceEndsHerVoice(t *testing.T) {
	said := "First mix the flour and the water, then knead the dough and wait an hour for it to rise in a warm place."
	start := func() *rig {
		r := newRig(t, Config{})
		r.utter("Nina, how is bread made?")
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.e.firstT = time.Now().Add(-time.Second)
		return r
	}
	// over her, an utterance under way; the transcript in another language
	r := start()
	r.spk.pos = [2]time.Duration{time.Second, 4 * time.Second} // early in her reply: "wait" is still ahead
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq := r.e.seq
	r.e.StopWord("Stop.")
	if r.spk.cuts != 1 || !r.has("stop_word") {
		t.Fatalf("her voice not ended at the stop word: cuts %d", r.spk.cuts)
	}
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "हां।", Final: true})
	if n := len(r.mind.turns); n != 2 || !strings.HasSuffix(r.mind.turns[1], "\nStop.") {
		t.Fatalf("the turn: %q", r.mind.turns)
	}
	// the person said more: the transcript's words
	r = start()
	r.spk.pos = [2]time.Duration{time.Second, 4 * time.Second}
	r.e.onVad(audio.Event{Kind: audio.Start})
	seq = r.e.seq
	r.e.StopWord("Stop.")
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "Stop, what time is it?", Final: true})
	if n := len(r.mind.turns); n != 2 || !strings.Contains(r.mind.turns[1], "time") {
		t.Fatalf("the person's words lost: %q", r.mind.turns)
	}
	// no utterance under way (the voice detector did not open): the word at once
	r = start()
	r.spk.pos = [2]time.Duration{time.Second, 4 * time.Second}
	r.e.StopWord("Stop.")
	if r.spk.cuts != 1 || len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "\nStop.") {
		t.Fatalf("no utterance: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
	// CONTROL: her own "wait", just heard (late in her reply)
	r = start()
	r.spk.pos = [2]time.Duration{3 * time.Second, 4 * time.Second}
	r.e.StopWord("Wait.")
	if r.spk.cuts != 0 || len(r.mind.turns) != 1 || !r.has("stop_word_echo") {
		t.Fatalf("her own word stopped her: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
	// CONTROL: she is not speaking
	r = newRig(t, Config{})
	r.e.StopWord("Stop.")
	if r.spk.cuts != 0 || len(r.mind.turns) != 0 || !r.has("stop_word_idle") {
		t.Fatalf("not speaking: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
}

// While she is paused for an utterance, one word of the person's in its final is their turn ("How is it?" over her,
// the Pixel, 2026-12-19: she went on); a final with none holds her paused till the bound after its end, and a late
// transcript with words in that time is the person's turn (the Pixel: "What time is it?" came back empty first).
// CONTROLs: a hum written "Mmm." holds her as no words; a late transcript of her own words still lets her go on; and
// after the bound, nothing late is taken.
func TestPausedSheWaitsForThePersonsWords(t *testing.T) {
	said := "The moon is reaching perigee today, its closest point to Earth, and it will look a little larger tonight."
	start := func() (*rig, int) {
		r := newRig(t, Config{})
		r.utter("Nina, tell me about the moon.")
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: said})
		r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
		r.e.firstT = time.Now().Add(-time.Second)
		r.e.onVad(audio.Event{Kind: audio.Start})
		r.e.onVad(audio.Event{Kind: audio.Barge})
		seq := r.e.seq
		r.e.onVad(audio.Event{Kind: audio.End})
		return r, seq
	}
	r, seq := start()
	r.e.onHeard(live.Heard{Seq: seq, Text: "How is it?", Final: true})
	if r.spk.cuts != 1 || len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "How is it?") {
		t.Fatalf("one word of theirs, paused: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
	r, seq = start()
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	if !r.spk.paused || r.spk.cuts != 0 {
		t.Fatalf("an empty final did not hold her: paused %v, cuts %d", r.spk.paused, r.spk.cuts)
	}
	r.e.onHeard(live.Heard{Seq: seq, Text: "What time is it?", Final: true, Late: true})
	if r.spk.cuts != 1 || len(r.mind.turns) != 2 || !strings.HasSuffix(r.mind.turns[1], "What time is it?") || !r.has("late_barge") {
		t.Fatalf("the late words: cuts %d, turns %q", r.spk.cuts, r.mind.turns)
	}
	// CONTROL: a hum written as a backchannel ("Mmm."): no word of theirs, she stays paused (and goes on at the bound)
	r, seq = start()
	r.e.onHeard(live.Heard{Seq: seq, Text: "Mmm.", Final: true})
	if r.spk.cuts != 0 || !r.spk.paused || len(r.mind.turns) != 1 {
		t.Fatalf("a hum taken: cuts %d, paused %v, turns %q", r.spk.cuts, r.spk.paused, r.mind.turns)
	}
	// CONTROL: late, her own words
	r, seq = start()
	r.e.onHeard(live.Heard{Seq: seq, Text: "", Final: true})
	r.e.onHeard(live.Heard{Seq: seq, Text: "its closest point to Earth", Final: true, Late: true})
	if r.spk.cuts != 0 || !r.spk.paused || len(r.mind.turns) != 1 {
		t.Fatalf("her own late words taken: cuts %d, paused %v", r.spk.cuts, r.spk.paused)
	}
	// CONTROL: after the bound she goes on, and a later transcript is not taken
	r.e.unduck(seq, "timeout")
	r.e.onHeard(live.Heard{Seq: seq, Text: "What time is it?", Final: true, Late: true})
	if r.spk.paused || r.spk.cuts != 0 || len(r.mind.turns) != 1 {
		t.Fatalf("taken after the bound: paused %v, cuts %d, turns %q", r.spk.paused, r.spk.cuts, r.mind.turns)
	}
}

// A WAVE AT HER CAMERA BECKONS HER (the user, 2026-12-19: "very hard to wake up Nina after she went to sleep when music
// playing", "if somebody waving, that's wake up"): the radio playing, she sleeps; a beckon stops it, is her name alone
// (her "Yes?"), and the words after it are a turn though they lack her name. CONTROLs: words without her name and no
// beckon stay the radio's; awake with nothing playing, a beckon keeps her awake and asks nothing; while she replies,
// nothing.
func TestAWaveBeckonsHerOverTheRadio(t *testing.T) {
	r := newRig(t, Config{FollowUp: 10 * time.Second, StartAsleep: true})
	h := r.hushRig()
	r.e.Program(true)
	r.utter("show me the weather for next week")
	if len(r.mind.turns) != 0 {
		t.Fatalf("CONTROL: words without her name reached her over the radio: %q", r.mind.turns)
	}
	r.e.Beckon()
	if len(h.calls) != 1 || !h.calls[0] {
		t.Fatalf("a beckon did not stop what plays: %v", h.calls)
	}
	if len(r.mind.turns) != 1 || !strings.EqualFold(strings.Trim(r.mind.turns[0], " .,!?"), "nina") {
		t.Fatalf("a beckon is not her name alone: %q", r.mind.turns)
	}
	r.reply("Yes?")
	if !r.e.Attn.Awake() || !r.has("program_listen") {
		t.Fatal("not listening after her yes to a beckon")
	}
	r.utter("show me the weather for next week")
	if len(r.mind.turns) != 2 || r.mind.turns[1] != "show me the weather for next week" {
		t.Fatalf("the words after a beckon were not her turn: %q", r.mind.turns)
	}

	q := newRig(t, Config{FollowUp: 10 * time.Second})
	q.e.Beckon()
	if len(q.mind.turns) != 0 || !q.e.Attn.Awake() {
		t.Fatalf("CONTROL: awake with nothing playing, a beckon asked something: %q", q.mind.turns)
	}
	q.utter("Nina, tell me a story")
	q.e.Beckon()
	if len(q.mind.turns) != 1 || !q.has("beckon_busy") {
		t.Fatalf("CONTROL: a beckon while she replies changed the conversation: %q", q.mind.turns)
	}
}
