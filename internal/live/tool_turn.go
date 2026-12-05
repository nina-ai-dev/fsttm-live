package live

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"time"
)

type toolTurnWordsKey struct{}

// WithToolTurnWords marks the person's words, before the engine adds context for the mind.
func WithToolTurnWords(ctx context.Context, words string) context.Context {
	return context.WithValue(ctx, toolTurnWordsKey{}, words)
}

// ToolTurnWords returns the person's words attached to this tool call by the dialogue engine.
func ToolTurnWords(ctx context.Context) string {
	words, _ := ctx.Value(toolTurnWordsKey{}).(string)
	return words
}

type toolTraceKey struct{}

// ToolVerdict is a decision recorded by a host while handling a tool proposal.
type ToolVerdict struct {
	Check    string `json:"check"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason,omitempty"`
	Enforced bool   `json:"enforced"`
}

type toolTrace struct {
	Turn     int           `json:"turn,omitempty"`
	Call     string        `json:"call"`
	Words    string        `json:"words,omitempty"`
	Target   string        `json:"target,omitempty"`
	Verdicts []ToolVerdict `json:"verdicts,omitempty"`
}

type toolTraceCapture struct {
	mu sync.Mutex
	toolTrace
}

func withToolTrace(ctx context.Context, turn int) context.Context {
	return context.WithValue(ctx, toolTraceKey{}, &toolTraceCapture{toolTrace: toolTrace{Turn: turn, Words: ToolTurnWords(ctx)}})
}

// TraceTool records the call's original turn in the tool event, outside the tool response.
func TraceTool(ctx context.Context) {
	if t, _ := ctx.Value(toolTraceKey{}).(*toolTraceCapture); t != nil {
		t.mu.Lock()
		if t.Call == "" {
			t.Call = rand.Text()
		}
		t.mu.Unlock()
	}
}

func RecordToolVerdict(ctx context.Context, verdict ToolVerdict) {
	if t, _ := ctx.Value(toolTraceKey{}).(*toolTraceCapture); t != nil {
		t.mu.Lock()
		if t.Call != "" {
			t.Verdicts = append(t.Verdicts, verdict)
		}
		t.mu.Unlock()
	}
}

// RecordToolTarget specifies the card resolved by a routing tool.
func RecordToolTarget(ctx context.Context, target string) {
	if t, _ := ctx.Value(toolTraceKey{}).(*toolTraceCapture); t != nil {
		t.mu.Lock()
		t.Target = target
		t.mu.Unlock()
	}
}

func toolLogFields(ctx context.Context, event map[string]any) map[string]any {
	if t, _ := ctx.Value(toolTraceKey{}).(*toolTraceCapture); t != nil {
		t.mu.Lock()
		if t.Call != "" {
			snapshot := t.toolTrace
			snapshot.Verdicts = slices.Clone(snapshot.Verdicts)
			event["trace"] = snapshot
		}
		t.mu.Unlock()
	}
	return event
}

const toolTimeout = 45 * time.Second

type toolActivity struct {
	running int
	started time.Time
	sent    time.Time
}

func (a *toolActivity) start(n int) {
	if a.running == 0 && n > 0 {
		a.started = Now()
	}
	a.running += n
}

func (a *toolActivity) finish(sent time.Time) {
	if a.running > 0 {
		a.running--
		if sent.After(a.sent) {
			a.sent = sent
		}
	}
}

func (a toolActivity) expiry(since time.Time, budget time.Duration) (time.Duration, bool) {
	if a.running > 0 {
		waited := Now().Sub(a.started)
		return waited, waited >= toolTimeout
	}
	if a.sent.After(since) {
		since = a.sent
	}
	waited := Now().Sub(since)
	return waited, budget > 0 && waited >= budget
}
