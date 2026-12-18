package live

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

// cutRig: a voice on a test session, its log kept, a "screen" tool that answers done
type cutRig struct {
	s   *testVoiceSession
	v   *Voice
	out chan MindEvent
	mu  sync.Mutex
	log []map[string]any
}

func newCutRig(t *testing.T) *cutRig {
	r := &cutRig{s: &testVoiceSession{in: make(chan *genai.LiveServerMessage, 8), sent: make(chan *genai.FunctionResponse, 8)}, out: make(chan MindEvent, 16)}
	r.v = &Voice{sess: r.s, gen: 1, Out: r.out, Funcs: map[string]ToolFunc{
		"screen": func(context.Context, map[string]any) map[string]any { return map[string]any{"status": "done"} },
	}, Log: func(ev string, d map[string]any) {
		if ev == "voice_turn_closed" {
			r.mu.Lock()
			r.log = append(r.log, d)
			r.mu.Unlock()
		}
	}}
	go r.v.receive(context.Background(), r.s, 1)
	t.Cleanup(func() { close(r.s.in) })
	return r
}

func (r *cutRig) turn(t *testing.T, words string) int {
	id, err := r.v.Turn(context.Background(), words)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (r *cutRig) answer(t *testing.T) *genai.FunctionResponse {
	select {
	case a := <-r.s.sent:
		return a
	case <-time.After(time.Second):
		t.Fatal("no answer to the call")
	}
	return nil
}

// the turn the first MindTool was delivered to (0: none within a second)
func (r *cutRig) toolTurn() int {
	for {
		select {
		case e := <-r.out:
			if e.Kind == MindTool {
				return e.Turn
			}
		case <-time.After(time.Second):
			return 0
		}
	}
}

func (r *cutRig) closed(t *testing.T) []map[string]any {
	time.Sleep(50 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.log...)
}

var screenCall = &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "screen", ID: "c1"}}}}
var done = &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{TurnComplete: true}}

// The harness, 2026-12-19: her follow-up to a silent tool (a turn of hers) was cut 0.1 s in by the person's typed
// "Previous one."; the model's call answering it was counted the cut turn's ("This turn has ended") and the person's
// turn never closed. A cut turn with nothing of it out yet yields to the newer one: the call is the person's turn's,
// done, and that turn closes.
func TestACallIntoHerCutFollowUpIsThePersonsTurns(t *testing.T) {
	r := newCutRig(t)
	follow := r.turn(t, "(You called a tool but said nothing ...)")
	r.v.Cancel(follow) // cut by the person's turn
	person := r.turn(t, "Previous one.")
	r.s.in <- screenCall
	if a := r.answer(t); a.Response["status"] != "done" {
		t.Fatalf("the person's call answered %v", a.Response)
	}
	if got := r.toolTurn(); got != person {
		t.Fatalf("the call was delivered to turn %d, not the person's %d", got, person)
	}
	r.s.in <- done
	cl := r.closed(t)
	if len(cl) != 2 || cl[0]["turn"] != follow || cl[0]["yielded_to"] != person || cl[1]["turn"] != person || cl[1]["cancelled"] != false {
		t.Fatalf("closed: %v", cl)
	}
	r.v.mu.Lock()
	open := len(r.v.open)
	r.v.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d turns left open", open)
	}
}

// CONTROL: a follow-up nobody cut is unchanged: its call is its own and it closes as before.
func TestAFollowUpNotCutKeepsItsCall(t *testing.T) {
	r := newCutRig(t)
	follow := r.turn(t, "(You called a tool but said nothing ...)")
	r.s.in <- screenCall
	if a := r.answer(t); a.Response["status"] != "done" {
		t.Fatalf("answered %v", a.Response)
	}
	if got := r.toolTurn(); got != follow {
		t.Fatalf("delivered to turn %d, not %d", got, follow)
	}
	r.s.in <- done
	if cl := r.closed(t); len(cl) != 1 || cl[0]["turn"] != follow || cl[0]["yielded_to"] != nil {
		t.Fatalf("closed: %v", cl)
	}
}

// CONTROL: a cut turn whose output had begun keeps the rest of it (dropped, as before): the call after its sound is
// still its own, cancelled, and the newer turn waits for its own answer.
func TestACutTurnWhoseOutputBeganKeepsIt(t *testing.T) {
	r := newCutRig(t)
	first := r.turn(t, "Show me my photos.")
	r.s.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{ModelTurn: &genai.Content{Parts: []*genai.Part{{InlineData: &genai.Blob{Data: []byte{1, 2}}}}}}}
	time.Sleep(50 * time.Millisecond)
	r.v.Cancel(first)
	r.turn(t, "Stop.")
	r.s.in <- screenCall
	if a := r.answer(t); a.Response["status"] != "cancelled" {
		t.Fatalf("the cut turn's call answered %v", a.Response)
	}
	r.s.in <- done
	if cl := r.closed(t); len(cl) != 1 || cl[0]["turn"] != first || cl[0]["yielded_to"] != nil {
		t.Fatalf("closed: %v", cl)
	}
}
