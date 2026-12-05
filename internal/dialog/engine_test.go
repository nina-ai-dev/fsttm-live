package dialog

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ibnHatab/fsttm/go/pkg/attention"
	"github.com/ibnHatab/fsttm/go/pkg/fsm"
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

type fakeEars struct {
	begun []int
	audio int
}

func (f *fakeEars) Begin(seq int) { f.begun = append(f.begun, seq) }
func (f *fakeEars) Audio([]byte)  { f.audio++ }
func (f *fakeEars) End()          {}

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
	ducked  bool
}

func (f *fakeSpk) Duck(on bool) { f.ducked = on }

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
}

func newRig(t *testing.T, cfg Config) *rig {
	r := &rig{ears: &fakeEars{}, mind: &fakeMind{}, spk: &fakeSpk{}}
	r.e = New(cfg, r.ears, r.mind, r.spk, nil, func(k string, f map[string]any) {
		r.evs = append(r.evs, k)
		if k == "turn" {
			r.turnTexts = append(r.turnTexts, f["text"].(string))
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

// A voice over hers (Barge): she ducks at once; her own echo's words bring her back; a person's
// words cut her.
func TestBargeDuck(t *testing.T) {
	r := newRig(t, Config{})
	r.utter("Nina, tell me about the moon.")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindSaid, Text: "The moon is reaching perigee today, its closest point to Earth."})
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge}) // in her reply's first moments: her echo, not ducked
	if r.spk.ducked || !r.has("barge_onset_ignored") {
		t.Fatal("ducked in the reply's first moments")
	}
	r.e.firstT = time.Now().Add(-time.Second) // a second into her reply
	r.e.onVad(audio.Event{Kind: audio.Barge})
	if !r.spk.ducked {
		t.Fatal("not ducked on a voice over hers")
	}
	seq := r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "its closest point", Final: true})
	if r.spk.ducked {
		t.Fatal("still ducked after her own echo")
	}
	r.e.onVad(audio.Event{Kind: audio.Start})
	r.e.onVad(audio.Event{Kind: audio.Barge})
	seq = r.e.seq
	r.e.onVad(audio.Event{Kind: audio.End})
	r.e.onHeard(live.Heard{Seq: seq, Text: "wait, stop, what about the weather", Final: true})
	if r.spk.cuts != 1 {
		t.Fatalf("a barge-in in words did not cut her: %d cuts", r.spk.cuts)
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
	if len(r.mind.turns) != 2 || !strings.HasPrefix(r.mind.turns[1], "(You did that with your tool") || !r.has("silent_after_tool") {
		t.Fatalf("no follow-up: %q", r.mind.turns)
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

// A SAY line (her explainer's narration, sent right after the tool that asked for it) that arrives while she is
// still replying waits for the reply to end and is said then; it is not lost as busy.
func TestASayWhileReplyingIsSaidAfter(t *testing.T) {
	r := newRig(t, Config{})
	r.e.send("why did the light go off?")
	r.e.send("SAY: The night scene turned it off.")
	if !r.has("say_queued") || r.has("busy") {
		t.Fatalf("queued, not busy: %v", r.evs)
	}
	r.reply("")
	if n := len(r.mind.turns); n != 2 || r.mind.turns[1] != "SAY: The night scene turned it off." {
		t.Fatalf("said after the reply: %q", r.mind.turns)
	}
	if r.has("silent_after_tool") {
		t.Fatal("the narration is what follows, not a nudge")
	}
	r.reply("The night scene turned it off.")
	r.e.send("hello")
	r.e.send("not a SAY")
	if !r.has("busy") {
		t.Fatal("anything else while she replies is busy, as before")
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
