package live

import (
	"context"
	"io"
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
