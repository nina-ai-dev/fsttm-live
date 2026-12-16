package dialogue

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
)

// D (the Pixel, 2026-12-05: "mic on/off cleaned my request", "it's also impacting the state"): the app's mic button
// switches the microphone only. On: she is not woken (no engine is touched here: a Wake would need one); what comes is
// heard. Off: what it sent is kept and ended by a pause (silence frames), so a request in progress goes on to her.
// CONTROL: while off, nothing the remote microphone sends is heard.
func TestTheMicSwitchOnlySwitchesTheMicrophone(t *testing.T) {
	frames := make(chan audio.Frame, 1024)
	n := &Dialogue{frames: frames} // no Engine: turning the mic on must not wake her (a nil engine would panic)
	MicOffTail = 200 * time.Millisecond
	defer func() { MicOffTail = 1500 * time.Millisecond }()
	speech := make([]byte, audio.FrameLen*2*3+100) // three frames and a part of a fourth: "what time is…"
	for i := range speech {
		speech[i] = byte(i%7 + 1)
	}
	n.RemoteFrame(speech)
	if len(frames) != 0 {
		t.Fatalf("CONTROL: heard while off: %d frames", len(frames))
	}
	n.RemoteMic(true)
	n.RemoteFrame(speech)
	if len(frames) != 3 {
		t.Fatalf("on: %d frames", len(frames))
	}
	n.RemoteMic(false)
	got := len(frames)
	if want := 3 + 10; got != want { // its part frame padded with silence, 200 ms in all: the utterance ends
		t.Fatalf("off: %d frames, want %d", got, want)
	}
	var last audio.Frame
	for i := 0; i < got; i++ {
		f := <-frames
		if i == 3 && f.PCM[0] == 0 {
			t.Fatal("the part frame heard last was lost")
		}
		last = f
	}
	for _, b := range last.PCM {
		if b != 0 {
			t.Fatal("not silence at the end")
		}
	}
	n.RemoteFrame(speech)
	if len(frames) != 0 {
		t.Fatalf("CONTROL: heard after off: %d", len(frames))
	}
}

// Asleep, her screen says what hears her name (the maintainer, 2026-12-05): with the wake word off, the room goes to
// Google's transcription ("cloud"); with it on, this device ("local"); with no microphone on, nothing. CONTROL: the
// wake word on says local.
func TestWhatHearsHerNameAsleep(t *testing.T) {
	n := &Dialogue{Engine: dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})}
	if e := n.Status().Ears; e != "cloud" {
		t.Fatalf("wake word off: %q", e)
	}
	n.muted.Store(true)
	if e := n.Status().Ears; e != "" {
		t.Fatalf("no microphone: %q", e)
	}
	n.remoteMic.Store(true)
	if e := n.Status().Ears; e != "cloud" {
		t.Fatalf("the phone's microphone on: %q", e)
	}
	n.wakeOn.Store(true)
	if e := n.Status().Ears; e != "local" {
		t.Fatalf("CONTROL: the wake word: %q", e)
	}
	// the wake word not the person's choice but the config's (wake.mode local, its spotter loaded): asleep, nothing
	// leaves the machine till her name: local too (the user, 2026-12-08: Pascal's bar said "through Google")
	n.wakeOn.Store(false)
	n.earsLocal.Store(true)
	if e := n.Status().Ears; e != "local" {
		t.Fatalf("the config's local wake word: %q", e)
	}
}
