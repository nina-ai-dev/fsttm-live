package live

import (
	"testing"
	"time"

	"google.golang.org/genai"
)

var interrupted = &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{Interrupted: true}}

func call(name, id string) *genai.LiveServerMessage {
	return &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: name, ID: id}}}}
}

// Pocket 213 on emulator-5562, 2026-12-22 19:56:23: her turn about jazz completed, then the model sent one more call
// (home_music) that no open turn owned; the person's next turn ("Search the web for what a heat pump is.") interrupted
// that leftover generation, and its interruption and completion were counted the person's turn: closed empty in 51 ms,
// and its own web_search, 0.7 s later, answered "This turn has ended." and never ran. The leftover generation's end is
// its own: the person's turn stays open, its call runs, and it closes on its own completion.
func TestALeftoverGenerationsEndIsNotThePersonsTurns(t *testing.T) {
	r := newCutRig(t)
	jazz := r.turn(t, "I like jazz in the evening.")
	r.s.in <- screenCall
	if a := r.answer(t); a.Response["status"] != "done" {
		t.Fatalf("its own call answered %v", a.Response)
	}
	r.s.in <- done                   // her turn about jazz completes
	r.s.in <- call("screen", "late") // the model's call after it: nobody's turn
	if a := r.answer(t); a.Response["status"] != "cancelled" {
		t.Fatalf("the leftover call answered %v", a.Response)
	}
	search := r.turn(t, "Search the web for what a heat pump is.")
	r.s.in <- interrupted // the leftover generation, cut by the person's turn
	r.s.in <- done
	r.s.in <- call("screen", "c4") // the person's own call
	if a := r.answer(t); a.ID != "c4" || a.Response["status"] != "done" {
		t.Fatalf("the person's call answered %v %v", a.ID, a.Response)
	}
	for got := r.toolTurn(); got != search; got = r.toolTurn() {
		if got == 0 {
			t.Fatalf("the person's call was not delivered to their turn %d", search)
		}
	}
	r.s.in <- done
	cl := r.closed(t)
	if len(cl) != 3 || cl[0]["turn"] != jazz || cl[1]["turn"] != nil || cl[1]["leftover"] != true || cl[2]["turn"] != search {
		t.Fatalf("closed: %v", cl)
	}
}

// CONTROL: with no leftover generation, a completion with nothing of the turn's own still closes it (the model
// answering nothing is an answer: the engine's reply ends).
func TestACompletionWithNothingClosesTheTurnWithoutALeftover(t *testing.T) {
	r := newCutRig(t)
	id := r.turn(t, "Hmm.")
	r.s.in <- interrupted
	r.s.in <- done
	if cl := r.closed(t); len(cl) != 1 || cl[0]["turn"] != id {
		t.Fatalf("closed: %v", cl)
	}
}

// CONTROL: a leftover generation interrupted whose completion never comes: the output after its interruption is the
// newer turn's (nothing of the person's is swallowed waiting for it).
func TestALeftoverWhoseCompletionNeverComesYieldsAtTheNextOutput(t *testing.T) {
	r := newCutRig(t)
	r.turn(t, "I like jazz in the evening.")
	r.s.in <- done
	r.s.in <- call("screen", "late")
	r.answer(t)
	search := r.turn(t, "Search the web.")
	r.s.in <- interrupted
	r.s.in <- call("screen", "c4")
	if a := r.answer(t); a.ID != "c4" || a.Response["status"] != "done" {
		t.Fatalf("the person's call answered %v %v", a.ID, a.Response)
	}
	r.s.in <- done
	cl := r.closed(t)
	if len(cl) != 2 || cl[1]["turn"] != search {
		t.Fatalf("closed: %v", cl)
	}
}

// The leftover generation still sending after the person's turn went out (its sound began before, its call comes
// after): the call is the leftover's, answered as nobody's and never the person's; the person's own call runs.
func TestALeftoversCallAfterThePersonsTurnIsNotTheirs(t *testing.T) {
	r := newCutRig(t)
	r.turn(t, "I like jazz in the evening.")
	r.s.in <- done
	r.s.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{ModelTurn: &genai.Content{Parts: []*genai.Part{{InlineData: &genai.Blob{Data: []byte{1, 2}}}}}}}
	time.Sleep(50 * time.Millisecond)
	search := r.turn(t, "Search the web for what a heat pump is.")
	r.s.in <- call("screen", "late")
	if a := r.answer(t); a.ID != "late" || a.Response["status"] != "cancelled" {
		t.Fatalf("the leftover's call answered %v %v", a.ID, a.Response)
	}
	r.s.in <- interrupted
	r.s.in <- done
	r.s.in <- call("screen", "c4")
	if a := r.answer(t); a.ID != "c4" || a.Response["status"] != "done" {
		t.Fatalf("the person's call answered %v %v", a.ID, a.Response)
	}
	if got := r.toolTurn(); got != search {
		t.Fatalf("first call delivered to turn %d, not the person's %d", got, search)
	}
}
