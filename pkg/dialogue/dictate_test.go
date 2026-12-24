package dialogue

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// The action "dictate" gives the hearing to a field (on), to nobody (none) or back to her (off), and her status says
// which. A field is refused where nothing hears (no microphone; her microphone off): nothing could be dictated.
// Nobody is never refused: it only takes hearing away. Any other word is refused, a bare toggle included.
func TestTheHearingIsGivenByTheActionDictate(t *testing.T) {
	m := reach{on: make(chan bool)}
	e := dialog.New(dialog.Config{}, nil, m, nil, nil, func(string, map[string]any) {})
	n := &Dialogue{Engine: e, spk: audio.NewSpeaker("", 24000)}
	n.Ev = evlog.New(io.Discard)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.Run(ctx)
	status := func() (bool, bool) { // read after the engine's loop has gone round once more
		e.Do(func(*dialog.Engine) {})
		e.Do(func(*dialog.Engine) {})
		s := n.Status()
		return s.Dictating, s.HeardNone
	}
	if err := n.Do("dictate", "on"); err == nil || !strings.Contains(err.Error(), "nothing hears on this device") {
		t.Fatalf("a field with no microphone at all: %v", err)
	}
	n.Ears = &live.Ears{}
	n.muted.Store(true)
	if err := n.Do("dictate", "on"); err == nil || !strings.Contains(err.Error(), "the microphone is off") {
		t.Fatalf("a field with her microphone off: %v", err)
	}
	if d, none := status(); d || none {
		t.Fatalf("a refused ask changed her status: %v %v", d, none)
	}
	if err := n.Do("dictate", "none"); err != nil {
		t.Fatalf("nobody, her microphone off: %v", err)
	}
	if d, none := status(); d || !none {
		t.Fatalf("nobody hears: dictating %v, heard_none %v", d, none)
	}
	n.muted.Store(false)
	if err := n.Do("dictate", "on"); err != nil {
		t.Fatalf("a field: %v", err)
	}
	if d, none := status(); !d || none {
		t.Fatalf("a field hears: dictating %v, heard_none %v", d, none)
	}
	for _, arg := range []string{"", "toggle", "ON", "her"} {
		if err := n.Do("dictate", arg); err == nil {
			t.Errorf("dictate %q was taken", arg)
		}
	}
	if d, _ := status(); !d {
		t.Fatal("a refused word changed who hears")
	}
	if err := n.Do("dictate", "off"); err != nil {
		t.Fatalf("off: %v", err)
	}
	if d, none := status(); d || none {
		t.Fatalf("hers again: dictating %v, heard_none %v", d, none)
	}
}
