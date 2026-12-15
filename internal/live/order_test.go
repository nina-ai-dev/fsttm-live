package live

import (
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

// The calls to an ordered tool in one message run one after another, in the model's order: the second consider starts
// only when the first has ended (a wish weighed against the level the statement before it said: rules-run-on step 5).
// Another tool's call runs at once, beside them, as before. CONTROL: with no tool ordered, the considers overlap.
func TestAnOrderedToolsCallsRunInTheModelsOrder(t *testing.T) {
	calls := []*genai.FunctionCall{{ID: "c1", Name: "consider"}, {ID: "c2", Name: "consider"}, {ID: "l1", Name: "lookup"}}
	run := func(ordered map[string]bool) []string {
		var mu sync.Mutex
		var seen []string
		var wg sync.WaitGroup
		wg.Add(len(calls))
		dispatch(calls, ordered, func(fc *genai.FunctionCall) {
			defer wg.Done()
			mu.Lock()
			seen = append(seen, "start "+fc.ID)
			mu.Unlock()
			time.Sleep(map[string]time.Duration{"c1": 40, "c2": 10, "l1": 60}[fc.ID] * time.Millisecond)
			mu.Lock()
			seen = append(seen, "end "+fc.ID)
			mu.Unlock()
		})
		wg.Wait()
		return seen
	}
	at := func(seen []string, s string) int {
		for i, x := range seen {
			if x == s {
				return i
			}
		}
		return -1
	}
	seen := run(map[string]bool{"consider": true})
	if at(seen, "start c2") < at(seen, "end c1") {
		t.Errorf("the second consider started before the first ended: %v", seen)
	}
	if at(seen, "start l1") > at(seen, "end c1") {
		t.Errorf("the lookup waited for the considers: %v (it runs at once, beside them)", seen)
	}
	if seen := run(nil); at(seen, "start c2") > at(seen, "end c1") {
		t.Errorf("CONTROL: with no tool ordered, the considers ran one after another: %v", seen)
	}
}
