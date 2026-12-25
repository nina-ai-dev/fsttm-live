package dialog

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// begun: a typed turn whose reply's sound began (a fifth of a second of it), and all of that heard by now.
func begun(t *testing.T, cfg Config) (*rig, int) {
	t.Helper()
	r := newRig(t, cfg)
	r.e.onTyped("Find what time the bakery closes.")
	id := r.e.turnID
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindAudio, PCM: make([]byte, 9600)})
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindSaid, Text: "The bakery"})
	r.spk.pos = [2]time.Duration{200 * time.Millisecond, 200 * time.Millisecond}
	if !r.e.replying || !r.e.audioOut {
		t.Fatalf("the reply did not begin: replying %v, sound %v", r.e.replying, r.e.audioOut)
	}
	return r, id
}

// A REPLY THAT STALLS AFTER ITS SOUND BEGAN IS ENDED AS CUT. Her mind sent the reply's first sound and then nothing:
// no sound, no words, no end (a rehearsal of 25 December 2026: 0.82 s, then she held the floor silent for
// 40 s, until the person's next words cut her; the reply timeout ends only a reply that never began). After the
// bound with nothing new and nothing left to hear: her speaker is stopped, her mind's turn is retired, the floor is
// free (the next turn is taken), and her log says reply_stalled; it is no no_reply. The bound's default is 8 s.
func TestAReplyThatStallsAfterItsSoundBeganIsEndedAsCut(t *testing.T) {
	r, id := begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second})
	r.e.newsT = time.Now().Add(-7 * time.Second)
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") || r.spk.cuts != 0 {
		t.Fatalf("CONTROL: seven seconds of nothing new, under the default of eight: replying %v, cuts %d", r.e.replying, r.spk.cuts)
	}
	r.e.newsT = time.Now().Add(-9 * time.Second)
	r.e.onTick()
	if r.e.replying || !r.has("reply_stalled") || r.spk.cuts != 1 || len(r.mind.expired) != 1 || r.mind.expired[0] != id {
		t.Fatalf("nine seconds of nothing new after her sound began: replying %v, stalled %v, cuts %d, her mind's turns retired %v", r.e.replying, r.has("reply_stalled"), r.spk.cuts, r.mind.expired)
	}
	if r.has("no_reply") || !r.has("reply_done") || !r.e.cutShort || r.e.timedOut {
		t.Errorf("a stalled reply is ended as cut, not as no reply: no_reply %v, reply_done %v, cut %v, timed out %v", r.has("no_reply"), r.has("reply_done"), r.e.cutShort, r.e.timedOut)
	}
	if len(r.mind.context) != 0 {
		t.Errorf("her mind was told of it: %q", r.mind.context)
	}
	r.e.onTick() // and once only
	if r.spk.cuts != 1 || len(r.mind.expired) != 1 {
		t.Errorf("ended twice: cuts %d, retired %v", r.spk.cuts, r.mind.expired)
	}
	turns := len(r.mind.turns)
	r.e.onTyped("And the pharmacy?")
	if len(r.mind.turns) != turns+1 || !r.e.replying {
		t.Errorf("after a stalled reply the next turn was not taken: %d turns, then %d", turns, len(r.mind.turns))
	}
}

// WHAT IS NOT A STALL. (a) Something of the reply is still to be heard: a long answer comes in bursts ahead of her
// speaker, and nothing new arrives while it plays. (b) An answer with pauses under the bound. (c) A tool that runs:
// it has its own deadline; after its result the silence counts from there. (d) A speaker that is held. (e) The bound
// set to never. (f) A reply whose sound never began: the reply timeout's, as before.
func TestWhatIsStillHeardOrWaitedForIsNoStall(t *testing.T) {
	const bound = 50 * time.Millisecond
	long := time.Now().Add(-time.Minute)

	r, id := begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: bound}) // (a)
	r.spk.pos = [2]time.Duration{100 * time.Millisecond, 30 * time.Second}
	r.e.newsT = long
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(a) a reply still being heard was ended as stalled")
	}
	r.spk.pos = [2]time.Duration{30*time.Second - time.Millisecond, 30 * time.Second} // heard to its end just now (her speaker's count stays a hair under): the silence begins here
	r.e.onTick()
	if !r.e.replying {
		t.Fatal("(a) the silence was counted from her mind's last word, not from the end of what was heard")
	}
	time.Sleep(bound + 20*time.Millisecond)
	r.e.onTick()
	if r.e.replying || !r.has("reply_stalled") {
		t.Fatal("(a) CONTROL: heard to its end, and the bound of nothing new after it: not ended")
	}

	r, id = begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: bound}) // (b)
	for i := 0; i < 4; i++ {
		time.Sleep(bound / 2)
		r.e.onTick()
		r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindAudio, PCM: make([]byte, 4800)})
	}
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(b) an answer with pauses under the bound was ended as stalled")
	}
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
	if !r.e.whole {
		t.Error("(b) the answer that went on to its end is not whole")
	}

	r, id = begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: bound}) // (c)
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindTool, Text: "lookup"})
	r.mind.toolRunning = true
	r.e.newsT = long
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(c) a reply whose tool still runs was ended as stalled")
	}
	r.mind.toolRunning, r.mind.toolSent = false, time.Now()
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(c) the silence was not counted from the tool's result")
	}
	time.Sleep(bound + 20*time.Millisecond)
	r.e.onTick()
	if r.e.replying || !r.has("reply_stalled") {
		t.Fatal("(c) CONTROL: the bound of nothing after the tool's result: not ended")
	}

	r, _ = begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: bound}) // (d)
	r.spk.pos = [2]time.Duration{100 * time.Millisecond, 200 * time.Millisecond}               // held: no more of it is heard
	r.e.newsT = long
	for i := 0; i < 3; i++ {
		time.Sleep(bound / 2)
		r.e.onTick()
	}
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(d) a reply whose speaker is held was ended as stalled")
	}

	r, _ = begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: -1}) // (e)
	r.e.newsT = long
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") {
		t.Fatal("(e) the bound set to never, and the reply was ended")
	}

	r = newRig(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: bound}) // (f)
	r.e.onTyped("Find what time the bakery closes.")
	r.spk.pos = [2]time.Duration{time.Millisecond, time.Millisecond} // nothing of it to hear
	r.e.newsT = long
	r.e.onTick()
	if !r.e.replying || r.has("reply_stalled") || r.has("no_reply") {
		t.Fatal("(f) a reply whose sound never began was ended by the bound on silence: that is the reply timeout's, after its own time")
	}
}

// A mind that can only be cancelled (no Expire) is cancelled and closed, as the reply timeout does it.
func TestAStalledReplyOfAMindThatOnlySupportsCancel(t *testing.T) {
	r, _ := begun(t, Config{Spoken: true, ReplyTimeout: 10 * time.Second, ReplySilence: 50 * time.Millisecond})
	r.e.mind = struct{ Mind }{r.mind}
	r.e.newsT = time.Now().Add(-time.Second)
	r.e.onTick()
	if r.e.replying || !r.has("reply_stalled") || r.mind.cancelled != 1 || r.mind.closed != 1 || r.spk.cuts != 1 {
		t.Fatalf("replying %v, stalled %v, cancelled %d, closed %d, cuts %d", r.e.replying, r.has("reply_stalled"), r.mind.cancelled, r.mind.closed, r.spk.cuts)
	}
}
