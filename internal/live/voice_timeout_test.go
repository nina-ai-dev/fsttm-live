package live

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genai"
)

type testVoiceSession struct {
	in      chan *genai.LiveServerMessage
	closed  bool
	replies []*genai.FunctionResponse
	sent    chan *genai.FunctionResponse
}

func (s *testVoiceSession) SendClientContent(genai.LiveClientContentInput) error { return nil }
func (s *testVoiceSession) SendToolResponse(in genai.LiveToolResponseInput) error {
	s.replies = append(s.replies, in.FunctionResponses...)
	for _, reply := range in.FunctionResponses {
		if s.sent != nil {
			s.sent <- reply
		}
	}
	return nil
}
func (s *testVoiceSession) Receive() (*genai.LiveServerMessage, error) {
	m, ok := <-s.in
	if !ok {
		return nil, io.EOF
	}
	return m, nil
}
func (s *testVoiceSession) Close() error {
	s.closed = true
	return nil
}

func TestExpiredVoiceSessionCannotHoldTheNextTurn(t *testing.T) {
	ctx := context.Background()
	old := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
	next := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1)}
	out := make(chan MindEvent, 4)
	v := &Voice{sess: old, gen: 1, handle: "stalled", Out: out, Log: func(string, map[string]any) {}}
	oldID, err := v.Turn(ctx, "First question")
	if err != nil {
		t.Fatal(err)
	}
	_, expired := v.Expire(oldID, time.Now().Add(-11*time.Second), 10*time.Second)
	if !expired || !old.closed || v.Connected() || v.handle != "" || len(v.open) != 0 {
		t.Fatal("expiration left the stalled provider session active or resumable")
	}

	v.sess = next // the next dial succeeds
	nextID, err := v.Turn(ctx, "NOTE (urgent): The tea timer is up.")
	if err != nil {
		t.Fatal(err)
	}
	reply := func(s string) *genai.LiveServerMessage {
		return &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{
			OutputTranscription: &genai.Transcription{Text: s}, TurnComplete: true,
		}}
	}
	old.in <- reply("too late")
	close(old.in)
	v.receive(ctx, old, 1)
	next.in <- reply("The tea timer is up.")
	close(next.in)
	v.receive(ctx, next, v.gen)
	select {
	case e := <-out:
		if e.Turn != nextID || e.Kind != MindSaid || e.Text != "The tea timer is up." {
			t.Fatalf("next turn received the wrong reply: %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("next turn did not receive a reply")
	}
}

func TestRetainingAnExpiredHandleAllowsAStaleCompletionOnTheNextSession(t *testing.T) {
	for _, control := range []bool{true, false} {
		ctx := context.Background()
		out := make(chan MindEvent, 4)
		old := &testVoiceSession{}
		v := &Voice{sess: old, gen: 1, handle: "stalled", Out: out, Log: func(string, map[string]any) {}}
		oldID, err := v.Turn(ctx, "question that times out")
		if err != nil {
			t.Fatal(err)
		}
		handle := v.handle
		if _, expired := v.Expire(oldID, time.Now().Add(-11*time.Second), 10*time.Second); !expired {
			t.Fatal("the first turn should have expired")
		}
		if control {
			v.handle = handle
		}
		// The provider fixture can replay unfinished output on a resumed connection.
		// Its payload has no id that the local turn FIFO can use to reject it.
		next := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 2)}
		if v.config().SessionResumption.Handle != "" {
			next.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{
				OutputTranscription: &genai.Transcription{Text: "stale answer"}, TurnComplete: true,
			}}
		}
		next.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{
			OutputTranscription: &genai.Transcription{Text: "fresh answer"}, TurnComplete: true,
		}}
		close(next.in)
		v.sess = next
		id, err := v.Turn(ctx, "new question")
		if err != nil {
			t.Fatal(err)
		}
		v.receive(ctx, next, v.gen)
		want := "fresh answer"
		if control {
			want = "stale answer"
		}
		select {
		case e := <-out:
			if e.Turn != id || e.Kind != MindSaid || e.Text != want {
				t.Fatalf("resume control=%v, got %+v, want %q", control, e, want)
			}
		default:
			t.Fatal("the new session did not deliver an answer")
		}
	}
}

func TestVoiceExpiryDiscardsTheHandleWhenTheSessionJustClosed(t *testing.T) {
	v := &Voice{handle: "last handle", Log: func(string, map[string]any) {}}
	if _, expired := v.Expire(1, time.Now().Add(-11*time.Second), 10*time.Second); !expired || v.handle != "" {
		t.Fatal("the stalled turn left a resumable handle after the session closed")
	}
}

func TestVoiceExpiresAnOutstandingToolAtFortyFiveSeconds(t *testing.T) {
	const replyBudget = 10 * time.Second
	ctx := context.Background()
	start := time.Now()
	var elapsed atomic.Int64
	clock := Now
	Now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	t.Cleanup(func() { Now = clock })
	s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 1), sent: make(chan *genai.FunctionResponse, 1)}
	defer close(s.in)
	begun := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	finished := make(chan struct{})
	defer func() {
		select {
		case <-finished:
		case <-time.After(time.Second):
		}
	}()
	v := &Voice{sess: s, gen: 1, handle: "waiting", Out: make(chan MindEvent, 4),
		Log: func(kind string, _ map[string]any) {
			if kind == "tool" {
				close(finished)
			}
		},
		Funcs: map[string]ToolFunc{"lookup": func(ctx context.Context, _ map[string]any) map[string]any {
			close(begun)
			select {
			case <-ctx.Done():
				close(cancelled)
			case <-release:
			}
			return map[string]any{"result": "late"}
		}}}
	id, err := v.Turn(ctx, "Look that up.")
	if err != nil {
		t.Fatal(err)
	}
	go v.receive(ctx, s, 1)
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "lookup"}}}}
	select {
	case <-begun:
	case <-time.After(time.Second):
		t.Fatal("tool did not start")
	}
	elapsed.Store(int64(44 * time.Second))
	if _, expired := v.Expire(id, start, replyBudget); expired {
		t.Fatal("the reply deadline ended a tool with budget remaining")
	}
	elapsed.Store(int64(45 * time.Second))
	if waited, expired := v.Expire(id, start, replyBudget); !expired || waited != 45*time.Second || v.Connected() {
		t.Fatalf("a stalled tool left the voice busy after %v, expired=%v", waited, expired)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("the stalled tool's context was not cancelled")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("the cancelled tool did not finish")
	}
	select {
	case <-s.sent:
		t.Fatal("a late result was sent to the retired session")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestVoiceReplyDeadlineStartsAfterTheLastToolResult(t *testing.T) {
	const budget = 10 * time.Second
	ctx := context.Background()
	s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 2), sent: make(chan *genai.FunctionResponse, 2)}
	started, release := make(chan struct{}, 2), make(chan struct{})
	defer close(release)
	out := make(chan MindEvent, 5)
	v := &Voice{sess: s, gen: 1, Out: out, Log: func(string, map[string]any) {}, Funcs: map[string]ToolFunc{
		"lookup": func(context.Context, map[string]any) map[string]any {
			started <- struct{}{}
			<-release
			return map[string]any{"hours": "18:00"}
		},
	}}
	id, err := v.Turn(ctx, "When does the bakery close?")
	if err != nil {
		t.Fatal(err)
	}
	sent := time.Now().Add(-15 * time.Second)
	defer close(s.in)
	go v.receive(ctx, s, 1)
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{
		{Name: "lookup", ID: "first"}, {Name: "lookup", ID: "second"},
	}}}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("tool did not start")
		}
	}
	if _, expired := v.Expire(id, sent, budget); expired {
		t.Fatal("the session expired while both tools were running")
	}

	release <- struct{}{}
	select {
	case answer := <-s.sent:
		if answer.Response["hours"] != "18:00" {
			t.Fatalf("tool result was not sent: %v", answer.Response)
		}
	case <-time.After(time.Second):
		t.Fatal("first tool result was not sent")
	}
	if _, expired := v.Expire(id, sent, budget); expired {
		t.Fatal("the session expired while the second tool was still running")
	}

	release <- struct{}{}
	select {
	case <-s.sent:
	case <-time.After(time.Second):
		t.Fatal("second tool result was not sent")
	}
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		v.mu.Lock()
		activity := &v.open[0].tools
		ready := activity.running == 0 && !activity.sent.IsZero()
		if ready {
			activity.sent = time.Now().Add(-3 * time.Second)
		}
		v.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tool-result deadline did not restart")
		}
	}
	if _, expired := v.Expire(id, sent, budget); expired || !v.Connected() {
		t.Fatal("the session expired three seconds after the final result")
	}
	s.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{
		OutputTranscription: &genai.Transcription{Text: "The bakery closes at six."}, TurnComplete: true,
	}}
	for _, kind := range []MindKind{MindTool, MindTool, MindSaid, MindDone} {
		select {
		case event := <-out:
			if event.Turn != id || event.Kind != kind {
				t.Fatalf("unexpected event after the slow tool: %+v", event)
			}
		case <-time.After(time.Second):
			t.Fatal("Live did not deliver the reply after the tool results")
		}
	}
}

func TestCancelledVoiceTurnDoesNotDispatchItsTool(t *testing.T) {
	s := &testVoiceSession{}
	called := false
	v := &Voice{gen: 2, Log: func(string, map[string]any) {}, Funcs: map[string]ToolFunc{
		"device": func(context.Context, map[string]any) map[string]any { called = true; return nil },
	}}
	call := &genai.FunctionCall{Name: "device"}
	v.callTool(context.Background(), s, 2, &turnRec{cancelled: true}, call)
	v.callTool(context.Background(), s, 1, &turnRec{}, call)
	if called || len(s.replies) != 1 || s.replies[0].Response["status"] != "cancelled" {
		t.Fatalf("stale tool execution %v, responses %v", called, s.replies)
	}
}

// The user, 2026-12-14: her voice called home_media (the TV) where it was given none; the result said only "no such
// tool", her narration showed "TV: play" as done, and she was told to say what she did. A tool she was not given is
// no tool used: its result is an error, nothing was done, and no MindTool is delivered.
func TestAToolSheWasNotGivenIsNoToolUsed(t *testing.T) {
	ctx := context.Background()
	s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 2), sent: make(chan *genai.FunctionResponse, 2)}
	out := make(chan MindEvent, 5)
	v := &Voice{sess: s, gen: 1, Out: out, Log: func(string, map[string]any) {}, Funcs: map[string]ToolFunc{
		"lookup": func(context.Context, map[string]any) map[string]any { return map[string]any{"status": "done"} },
	}}
	id, err := v.Turn(ctx, "Give some love hanging.")
	if err != nil {
		t.Fatal(err)
	}
	defer close(s.in)
	go v.receive(ctx, s, 1)
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "home_media", ID: "tv"}}}}
	select {
	case answer := <-s.sent:
		if answer.Response["status"] != "error" || !strings.Contains(fmt.Sprint(answer.Response["text"]), "nothing was done") {
			t.Fatalf("a tool she was not given answered %v", answer.Response)
		}
	case <-time.After(time.Second):
		t.Fatal("no answer to a tool she was not given")
	}
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "lookup", ID: "real"}}}}
	select {
	case <-s.sent:
	case <-time.After(time.Second):
		t.Fatal("CONTROL: a tool she was given did not answer")
	}
	select {
	case e := <-out:
		if e.Turn != id || e.Kind != MindTool || e.Text != "lookup" {
			t.Fatalf("the first event is %+v: a tool she was not given was delivered as used", e)
		}
	case <-time.After(time.Second):
		t.Fatal("CONTROL: the tool she was given was not delivered as used")
	}
}

// A result marked quiet (it owes the person nothing) is told to the engine before the result is sent: MindTool, then
// MindToolQuiet, then the result. CONTROL: a result not marked quiet gives MindTool alone.
func TestAQuietResultIsToldBeforeItIsSent(t *testing.T) {
	ctx := context.Background()
	s := &testVoiceSession{in: make(chan *genai.LiveServerMessage, 2), sent: make(chan *genai.FunctionResponse, 2)}
	out := make(chan MindEvent, 5)
	v := &Voice{sess: s, gen: 1, Out: out, Log: func(string, map[string]any) {}, Funcs: map[string]ToolFunc{
		"refused": func(context.Context, map[string]any) map[string]any {
			return map[string]any{"status": "refused", "text": "Not yours.", QuietField: true}
		},
		"done": func(context.Context, map[string]any) map[string]any { return map[string]any{"status": "done"} },
	}}
	id, err := v.Turn(ctx, "words")
	if err != nil {
		t.Fatal(err)
	}
	defer close(s.in)
	go v.receive(ctx, s, 1)
	next := func() MindEvent {
		select {
		case e := <-out:
			return e
		case <-time.After(time.Second):
			t.Fatal("no event")
		}
		return MindEvent{}
	}
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "refused", ID: "a"}}}}
	if e := next(); e.Kind != MindTool {
		t.Fatalf("first: %+v", e)
	}
	if e := next(); e.Turn != id || e.Kind != MindToolQuiet || e.Text != "refused" {
		t.Fatalf("the quiet result: %+v", e)
	}
	<-s.sent
	s.in <- &genai.LiveServerMessage{ToolCall: &genai.LiveServerToolCall{FunctionCalls: []*genai.FunctionCall{{Name: "done", ID: "b"}}}}
	if e := next(); e.Kind != MindTool {
		t.Fatalf("CONTROL first: %+v", e)
	}
	<-s.sent
	select {
	case e := <-out:
		t.Fatalf("CONTROL: a result not quiet gave %+v", e)
	case <-time.After(100 * time.Millisecond):
	}
}
