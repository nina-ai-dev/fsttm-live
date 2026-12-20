package live

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"
)

func windowTools(names ...string) []*genai.Tool {
	var fs []*genai.FunctionDeclaration
	for _, n := range names {
		fs = append(fs, &genai.FunctionDeclaration{Name: n, Description: strings.Repeat("a tool's words ", 40)})
	}
	return []*genai.Tool{{FunctionDeclarations: fs}}
}

// The sliding window starts above the setup by the whole window and cuts back to above it by half, however large the
// setup grows (the user, 2026-12-20: her voice a goldfish; a fixed 24 000-token trigger sat at her setup's size, so
// every turn cut the conversation back to the setup and the turn). CONTROL: no window, no compression asked.
func TestTheWindowStartsAboveTheSetup(t *testing.T) {
	for _, chars := range []int{2_000, 83_000, 400_000} { // her charter of 11-22; her setup of 12-19; four times that
		v := &Voice{System: strings.Repeat("x", chars), Tools: windowTools("home_timers", "recall"), Window: 128_000}
		cfg := v.config()
		setup := setupTokens(v.System, cfg.Tools)
		w := cfg.ContextWindowCompression
		if w == nil || w.TriggerTokens == nil || w.SlidingWindow == nil || w.SlidingWindow.TargetTokens == nil {
			t.Fatalf("%d chars: no window: %+v", chars, w)
		}
		trigger, target := *w.TriggerTokens, *w.SlidingWindow.TargetTokens
		if target < setup+setup/4+v.Window/2 || trigger != target+v.Window/2 {
			t.Fatalf("%d chars (setup ~%d tokens): window %d..%d leaves the conversation less than %d tokens",
				chars, setup, target, trigger, v.Window/2)
		}
	}
	// her setup of 12-19 as the model counted it (23 900 tokens): above it, whatever the estimate said
	v := &Voice{System: strings.Repeat("x", 83_000), Window: 128_000}
	if tr := *v.config().ContextWindowCompression.SlidingWindow.TargetTokens; tr <= 23_900+v.Window/2 {
		t.Fatalf("target %d: the model's own count of her setup is not under it", tr)
	}
	if (&Voice{System: "x"}).config().ContextWindowCompression != nil {
		t.Fatal("CONTROL: no window asked, yet one was sent")
	}
}

// A tool no longer offered (its plugin turned off) replaces the session between turns, resumed with its handle, so
// that the model is not told of a tool with nothing behind it; never in the middle of a turn. CONTROL: the same tools
// offered keep the session.
func TestAToolNoLongerOfferedReplacesTheSessionBetweenTurns(t *testing.T) {
	ctx := context.Background()
	off := false
	offer := func(name string) bool { return !(off && name == "kitchen_stock") }
	old := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
	dialled := 0
	v := &Voice{sess: old, gen: 1, handle: "kept", Tools: windowTools("recall", "kitchen_stock"), Offer: offer,
		Out: make(chan MindEvent, 4), Log: func(string, map[string]any) {}, ConnectWait: time.Second,
		Open: func(context.Context) (*genai.Client, error) {
			dialled++
			return nil, errors.New("no network in a test")
		}}
	v.offered = offeredKey(Offered(v.Tools, v.Offer))

	if _, err := v.Turn(ctx, "What is in the pantry?"); err != nil || old.closed {
		t.Fatalf("CONTROL: the same tools offered, yet the session was replaced (err %v)", err)
	}
	off = true // the plugin turned off while her turn is open
	if _, err := v.Turn(ctx, "And the fridge?"); err != nil || old.closed {
		t.Fatalf("the session was replaced in the middle of a turn (err %v)", err)
	}
	v.mu.Lock()
	v.open = nil // both turns closed
	v.mu.Unlock()
	_, err := v.Turn(ctx, "What timers are set?")
	if !old.closed || dialled == 0 {
		t.Fatalf("a tool no longer offered, and the session that has it was kept (closed %v, dialled %d)", old.closed, dialled)
	}
	if err == nil || v.handle != "kept" {
		t.Fatalf("the replacement lost its handle (%q) or no dial was asked (err %v)", v.handle, err)
	}
}

// A call to a tool no longer offered (the session not yet replaced) does nothing and says so. CONTROL: one offered
// runs.
func TestACallToAToolNoLongerOfferedDoesNothing(t *testing.T) {
	s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1), sent: make(chan *genai.FunctionResponse, 2)}
	ran := map[string]bool{}
	tool := func(name string) ToolFunc {
		return func(context.Context, map[string]any) map[string]any {
			ran[name] = true
			return map[string]any{"status": "done"}
		}
	}
	v := &Voice{sess: s, gen: 1, Out: make(chan MindEvent, 4), Log: func(string, map[string]any) {},
		Funcs: map[string]ToolFunc{"recall": tool("recall"), "kitchen_stock": tool("kitchen_stock")},
		Offer: func(name string) bool { return name != "kitchen_stock" }}
	turn := &turnRec{id: 1}
	v.open = []*turnRec{turn}
	v.callTool(context.Background(), s, 1, turn, &genai.FunctionCall{ID: "1", Name: "kitchen_stock"})
	if r := <-s.sent; ran["kitchen_stock"] || r.Response["status"] != "error" {
		t.Fatalf("a tool not offered ran (%v) or its answer was not a refusal: %v", ran["kitchen_stock"], r.Response)
	}
	v.callTool(context.Background(), s, 1, turn, &genai.FunctionCall{ID: "2", Name: "recall"})
	if <-s.sent; !ran["recall"] {
		t.Fatal("CONTROL: a tool offered did not run")
	}
}

// A new conversation (the panel's new_conversation: a tester's run starts clean; sleep keeps the conversation): the
// session is replaced between turns and opened anew with no handle, so nothing said before is resumed. CONTROL: with
// no reset, the next turn keeps the session and its handle.
func TestANewConversationResumesNothing(t *testing.T) {
	ctx := context.Background()
	old := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
	var handles []string
	v := &Voice{sess: old, gen: 1, handle: "kept", Tools: windowTools("recall"),
		Out: make(chan MindEvent, 4), Log: func(string, map[string]any) {}, ConnectWait: time.Second,
		Open: func(context.Context) (*genai.Client, error) {
			return nil, errors.New("no network in a test")
		}}
	v.offered = offeredKey(Offered(v.Tools, v.Offer))
	if _, err := v.Turn(ctx, "My invented guest arrives on Thursday."); err != nil || old.closed || v.handle != "kept" {
		t.Fatalf("CONTROL: no reset, yet the session or its handle went (err %v, handle %q)", err, v.handle)
	}
	v.mu.Lock()
	v.open = nil
	v.mu.Unlock()
	v.Forget()
	handles = append(handles, v.config().SessionResumption.Handle)
	v.Turn(ctx, "When does my guest arrive?")
	if !old.closed || v.handle != "" || handles[0] != "" {
		t.Fatalf("after a new conversation: session closed %v, handle %q, the next session asked to resume %q", old.closed, v.handle, handles[0])
	}
}

// The text mind's new conversation: its history dropped, and a turn still open does not bring it back when cancelled.
func TestATextMindsNewConversationDropsItsHistory(t *testing.T) {
	a := &textTurn{cancel: func() {}, history: []map[string]any{{"role": "user", "content": "before"}}}
	m := &TextMind{history: []map[string]any{{"role": "user", "content": "before"}}, activity: map[int]*textTurn{1: a}, cancelled: map[int]bool{}, nextID: 1}
	m.Forget()
	m.Cancel(1)
	if len(m.history) != 0 {
		t.Fatalf("after a new conversation the history is %v", m.history)
	}
}

// A new conversation sent right after her reply (Pocket 204, nina-controller 12-20: conversation_reset 0.05 s after
// reply_done, then voice_connected resumed:true warm:true): the old session, still open until her next turn replaces
// it, gets the server's resumption update after the reset. A forgotten session's handle is not taken, so the next
// session resumes nothing. CONTROL: with no reset, the same late update is the handle.
func TestANewConversationRightAfterAReplyTakesNoLateHandle(t *testing.T) {
	late := func(forget bool) string {
		s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
		v := &Voice{sess: s, gen: 1, handle: "kept", Out: make(chan MindEvent, 4), Log: func(string, map[string]any) {}}
		if forget {
			v.Forget()
		}
		s.in <- &genai.LiveServerMessage{SessionResumptionUpdate: &genai.LiveServerSessionResumptionUpdate{Resumable: true, NewHandle: "late"}}
		close(s.in)
		v.receive(context.Background(), s, 1) // the old session's receiver: the update, then its end
		v.mu.Lock()
		defer v.mu.Unlock()
		if got := v.config().SessionResumption.Handle; got != v.handle {
			t.Fatalf("the next session would resume %q, the handle is %q", got, v.handle)
		}
		return v.handle
	}
	if h := late(false); h != "late" {
		t.Fatalf("CONTROL: no reset, the late update gave the handle %q", h)
	}
	if h := late(true); h != "" {
		t.Fatalf("a reset right after her reply: the old session's late update gave the handle %q (the next session resumes it)", h)
	}
}

// A session warming on the old handle when the conversation is forgotten is not taken, even if a handle was given
// again meanwhile (a newer one is not the one it resumes). CONTROL: with no reset, the warmed session is taken.
func TestASessionWarmingBeforeANewConversationIsNotTaken(t *testing.T) {
	v := &Voice{gen: 1, handle: "kept", forgets: 0}
	if !v.warmTakes(true, 0) {
		t.Fatal("CONTROL: no reset, a warmed resumed session was not taken")
	}
	v.Forget()
	v.handle = "newer"
	if v.warmTakes(true, 0) {
		t.Fatal("a session warmed on the forgotten conversation's handle was taken")
	}
	if !v.warmTakes(false, 0) {
		t.Fatal("a fresh warmed session (no handle) was refused after a reset")
	}
}

// A tool added while she runs (a plugin installed: its reads) is declared from the next session on: the session is
// replaced between turns and resumed with its handle, never in the middle of a turn, and the new tool's call reaches
// its function. A name she had is replaced. CONTROL: with nothing added, a turn keeps the session.
func TestAToolAddedWhileSheRunsIsDeclaredBetweenTurns(t *testing.T) {
	ctx := context.Background()
	old := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
	dialled := 0
	v := &Voice{sess: old, gen: 1, handle: "kept", Tools: windowTools("recall"),
		Funcs: map[string]ToolFunc{"recall": func(context.Context, map[string]any) map[string]any { return nil }},
		Out:   make(chan MindEvent, 4), Log: func(string, map[string]any) {}, ConnectWait: time.Second,
		Open: func(context.Context) (*genai.Client, error) {
			dialled++
			return nil, errors.New("no network in a test")
		}}
	if _, err := v.Turn(ctx, "What did I say?"); err != nil || old.closed {
		t.Fatalf("CONTROL: nothing added, yet the session was replaced (err %v)", err)
	}
	called := ""
	v.AddTools(windowTools("kitchen_stock")[0].FunctionDeclarations, map[string]ToolFunc{
		"kitchen_stock": func(context.Context, map[string]any) map[string]any { called = "kitchen_stock"; return nil }})
	if _, err := v.Turn(ctx, "And the pantry?"); err != nil || old.closed {
		t.Fatalf("the session was replaced in the middle of a turn (err %v)", err)
	}
	v.mu.Lock()
	v.open = nil
	v.mu.Unlock()
	v.Turn(ctx, "What is in the pantry?")
	if !old.closed || dialled == 0 || v.handle != "kept" {
		t.Fatalf("a tool added, and the session kept or not resumed (closed %v, dialled %d, handle %q)", old.closed, dialled, v.handle)
	}
	names := map[string]bool{}
	for _, tl := range v.config().Tools {
		for _, d := range tl.FunctionDeclarations {
			names[d.Name] = true
		}
	}
	if !names["kitchen_stock"] || !names["recall"] {
		t.Fatalf("the next session declares %v", names)
	}
	v.fn("kitchen_stock")(ctx, nil)
	if called != "kitchen_stock" {
		t.Fatal("the added tool's call did not reach its function")
	}
	v.AddTools(windowTools("recall")[0].FunctionDeclarations, map[string]ToolFunc{
		"recall": func(context.Context, map[string]any) map[string]any { called = "new recall"; return nil }})
	n := 0
	for _, tl := range v.Tools {
		for _, d := range tl.FunctionDeclarations {
			if d.Name == "recall" {
				n++
			}
		}
	}
	if v.fn("recall")(ctx, nil); n != 1 || called != "new recall" {
		t.Fatalf("a name she had, added again: declared %d times, called %q", n, called)
	}
}
