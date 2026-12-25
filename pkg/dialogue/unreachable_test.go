package dialogue

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// reach: a mind that is connected or not, as the test says
type reach struct{ on chan bool }

func (reach) Turn(context.Context, string) (int, error) { return 0, errors.New("no session") }
func (reach) Cancel(int)                                {}
func (reach) Context(string)                            {}
func (reach) Close()                                    {}
func (m reach) Connected() bool {
	select {
	case <-m.on:
		return true
	default:
		return false
	}
}

// A person met her invitation to speak on a machine with no key and asked what was broken (2026-12-24): while her
// mind cannot be reached her status says so, in the host's words for it, else in her own; every later failure the
// same; and it is over the moment her voice's session is open. CONTROL: nothing failed, nothing said.
func TestHerStatusSaysWhenHerMindCannotBeReached(t *testing.T) {
	m := reach{on: make(chan bool)}
	e := dialog.New(dialog.Config{}, nil, m, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Engine: e, spk: audio.NewSpeaker("", 24000)}
	n.Ev = evlog.New(io.Discard)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.Run(ctx)
	n.watchReach(ctx)
	if s := n.Status(); s.Unreachable != "" {
		t.Fatalf("CONTROL: nothing failed, and her status says %q", s.Unreachable)
	}
	n.cannotReach(errors.New("no key")) // the host has no words of its own: her own sentence
	if s := n.Status(); s.Unreachable != dialog.UnreachableWords {
		t.Fatalf("with no words of the host's: %q", s.Unreachable)
	}
	n.Unreachable = func(err error) string { return "  I have no key yet (" + err.Error() + ").  " }
	n.Ev.Ev("mind_error", map[string]any{"err": "the key: no such file"}) // a turn that could not be sent, while she runs
	wait := func(what string, ok func(string) bool) {
		t.Helper()
		var got string
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
			if got = n.Status().Unreachable; ok(got) {
				return
			}
		}
		t.Fatalf("%s: her status says %q", what, got)
	}
	wait("after a turn that could not be sent", func(s string) bool { return s == "I have no key yet (the key: no such file)." })
	n.Ev.Ev("heard", map[string]any{"err": "not a failure"}) // CONTROL: another event changes nothing
	time.Sleep(100 * time.Millisecond)
	if s := n.Status().Unreachable; s != "I have no key yet (the key: no such file)." {
		t.Fatalf("CONTROL: an event that is no failure changed it: %q", s)
	}
	close(m.on) // her voice's session opens
	wait("her session open again", func(s string) bool { return s == "" })
	if n.unreachable.Load() != nil {
		t.Error("the failure is kept after her session opened: it would be said again at the next gap")
	}
}

// WHY SHE DOES NOT HEAR, IN THE HOST'S WORDS (plugin.Status.Deaf): on a device where something else decides who may
// hear its microphone, the host says why she does not though her microphone is switched on; her status carries the
// words until the host takes them back. CONTROL: a host that says nothing: nothing in her status.
func TestHerStatusSaysWhyTheHostKeepsHerDeaf(t *testing.T) {
	e := dialog.New(dialog.Config{}, nil, reach{on: make(chan bool)}, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Engine: e, spk: audio.NewSpeaker("", 24000)}
	n.Ev = evlog.New(io.Discard)
	if s := n.Status(); s.Deaf != "" {
		t.Fatalf("CONTROL: the host said nothing, and her status says %q", s.Deaf)
	}
	n.Deaf("  The device has taken the microphone for a call.  ")
	if s := n.Status(); s.Deaf != "The device has taken the microphone for a call." {
		t.Fatalf("her status: %q", s.Deaf)
	}
	n.Deaf("Muted on the device.")
	if s := n.Status(); s.Deaf != "Muted on the device." {
		t.Fatalf("the newer words: %q", s.Deaf)
	}
	n.Deaf("")
	if s := n.Status(); s.Deaf != "" {
		t.Fatalf("taken back, and her status says %q", s.Deaf)
	}
}
