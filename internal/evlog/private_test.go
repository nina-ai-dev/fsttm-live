package evlog

import (
	"strings"
	"testing"
)

// A private field is in no line and goes to no ordinary subscriber: only to one who asked for it. Without a field so
// named, both are given the same. The caller's own map is left as it was.
func TestAPrivateFieldIsInNoLine(t *testing.T) {
	var out strings.Builder
	l := New(&out)
	l.Private["where"] = true
	plain, stop := l.Subscribe()
	private, stopPrivate := l.SubscribePrivate()
	said := map[string]any{"text": "hello", "where": 12.5}
	l.Ev("turn", said)
	l.Ev("turn", map[string]any{"text": "typed"})
	if a, b := <-plain, <-private; len(a) != 3 || a["text"] != "hello" || b["where"] != 12.5 || b["text"] != "hello" || len(b) != 4 {
		t.Errorf("an ordinary subscriber has %v, a private one %v", a, b)
	}
	if a, b := <-plain, <-private; len(a) != 3 || len(b) != 3 {
		t.Errorf("no private field: %v %v", a, b)
	}
	if strings.Contains(out.String(), "where") || strings.Contains(out.String(), "12.5") || strings.Count(out.String(), "\n") != 2 {
		t.Errorf("the lines: %s", out.String())
	}
	if said["where"] != 12.5 || len(said) != 2 {
		t.Errorf("the caller's map: %v", said)
	}
	stop()
	stopPrivate()
	l.Ev("turn", said)
	if _, open := <-private; open || len(l.private) != 0 || len(l.subs) != 0 {
		t.Error("a subscriber that left is kept")
	}
}
