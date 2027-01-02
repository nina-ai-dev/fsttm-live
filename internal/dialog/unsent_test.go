package dialog

import (
	"errors"
	"testing"
	"time"
)

// A note's turn that cannot be sent is silent and kept for the next try; a person's says so once.
func TestANoteThatCannotBeSentIsSilentAndRetried(t *testing.T) {
	tts := &fakeTTS{}
	r := newRig(t, Config{Fallback: tts, Unreachable: func(error) string { return "No mind here." }})
	r.mind.err = errors.New("no voice")
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	for range 3 {
		r.e.noteRetryAt = time.Time{}
		r.e.tryNote()
	}
	if len(tts.said) != 0 || len(r.chunks) != 0 || len(r.e.pending) != 1 || r.e.replying {
		t.Fatalf("spoken %q, shown %q, pending %v", tts.said, r.chunks, r.e.pending)
	}
	r.e.onTyped("How warm is it?")
	r.e.onSpkDone(true)
	if len(tts.said) != 1 || tts.said[0] != "No mind here." {
		t.Fatalf("a person's turn: %q", tts.said)
	}
}
