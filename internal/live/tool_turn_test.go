package live

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestToolTraceBindsVerdictToItsOwnCall(t *testing.T) {
	const question = "Is the bedroom ventilation running?"
	turn := WithToolTurnWords(context.Background(), question)
	first, second := withToolTrace(turn, 7), withToolTrace(turn, 7)
	TraceTool(first)
	TraceTool(second)
	RecordToolTarget(second, "home_air")
	RecordToolVerdict(first, ToolVerdict{Check: "dialogue", Outcome: "clarify", Reason: "no evidence"})
	RecordToolVerdict(second, ToolVerdict{Check: "device", Outcome: "clarify", Reason: "read-only turn", Enforced: true})
	result := map[string]any{"status": "refused"}
	event := func(ctx context.Context) toolTrace {
		t.Helper()
		wire, err := json.Marshal(toolLogFields(ctx, map[string]any{"result": result}))
		if err != nil {
			t.Fatal(err)
		}
		var logged struct {
			Trace toolTrace
		}
		if err := json.Unmarshal(wire, &logged); err != nil {
			t.Fatal(err)
		}
		return logged.Trace
	}
	a, b := event(first), event(second)
	if a.Turn != 7 || b.Turn != 7 || a.Words != question || b.Words != question ||
		a.Call == "" || b.Call == "" || a.Call == b.Call || len(a.Verdicts) != 1 || len(b.Verdicts) != 1 ||
		a.Target != "" || b.Target != "home_air" || a.Verdicts[0].Enforced || !b.Verdicts[0].Enforced {
		t.Fatalf("unexpected call traces: %+v %+v", a, b)
	}
	if got, _ := json.Marshal(result); strings.Contains(string(got), question) || len(result) != 1 {
		t.Fatal("the model's response should only have its tool result")
	}
	untracked := withToolTrace(turn, 7)
	if event(untracked).Call != "" {
		t.Fatal("an untracked tool disclosed source metadata")
	}
}
