package dialogue

import (
	"io"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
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

// The device's own microphone and speaker, through its application (a phone app's HomeMic, HomeFrame, HomeVoice), are
// what she has whenever no terminal holds her floor: a terminal that leaves gives her back to them (the emulator,
// 2026-12-19: a lab terminal on her panel's /api/audio closed, and the phone was deaf and mute until the app started
// again). While a terminal's microphone is on, the app's frames are not heard with it (never two sounds in one ear).
// CONTROL: with the app's microphone off, nothing of it is heard, a terminal or not.
func TestATerminalLeavingGivesHerBackToTheDevice(t *testing.T) {
	frames := make(chan audio.Frame, 4096)
	spk := audio.NewSpeaker("", 24000)
	n := &Dialogue{frames: frames, spk: spk, Engine: dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})}
	n.Ev = evlog.New(io.Discard)
	MicOffTail = 0
	defer func() { MicOffTail = 1500 * time.Millisecond }()
	app, lab := make([]byte, audio.FrameLen*2), make([]byte, audio.FrameLen*2)
	for i := range app {
		app[i], lab[i] = 1, 2
	}
	got := func() (a, l int) {
		for {
			select {
			case f := <-frames:
				switch f.PCM[0] {
				case 1:
					a++
				case 2:
					l++
				}
			default:
				return
			}
		}
	}
	appVoice := func([]byte) {}
	n.HomeVoice(appVoice)
	n.HomeMic(true)
	n.HomeFrame(app)
	if a, _ := got(); a != 1 || !spk.Remote() {
		t.Fatalf("the app's microphone or speaker not hers: %d frames, remote %v", a, spk.Remote())
	}
	// a terminal takes her floor (its microphone and voice), then leaves
	n.RemoteVoice(func([]byte) {})
	n.RemoteMic(true)
	n.HomeFrame(app)
	n.RemoteFrame(lab)
	if a, l := got(); a != 0 || l != 1 {
		t.Fatalf("while a terminal has her ear: app %d, terminal %d frames", a, l)
	}
	n.RemoteMic(false)
	n.RemoteVoice(nil)
	n.HomeFrame(app)
	n.RemoteFrame(lab)
	if a, l := got(); a != 1 || l != 0 || !spk.Remote() {
		t.Fatalf("after the terminal left: app %d, terminal %d frames, her voice to the app %v", a, l, spk.Remote())
	}
	// CONTROL: the app's microphone off
	n.HomeMic(false)
	n.HomeFrame(app)
	n.RemoteMic(true)
	n.HomeFrame(app)
	if a, _ := got(); a != 0 {
		t.Fatalf("CONTROL: the app's microphone off, still heard: %d", a)
	}
}

// The device's application is told when a reply's last piece is with its speaker (HomeVoiceOver), so it need not
// guess a reply's end from a pause. It is the device's word: a reply that a terminal hears is not told to it, and
// when the terminal leaves the device is told again. CONTROL: an application that asked for no word gets none.
func TestTheDeviceIsToldWhenAReplyIsAllWithIt(t *testing.T) {
	spk := audio.NewSpeaker("", 24000)
	n := &Dialogue{frames: make(chan audio.Frame, 16), spk: spk, Engine: dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})}
	n.Ev = evlog.New(io.Discard)
	told := make(chan struct{}, 8)
	reply := func() int {
		t.Helper()
		spk.Write(make([]byte, 4800))
		spk.Finish()
		select {
		case <-spk.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("the reply never ended")
		}
		c := 0
		for {
			select {
			case <-told:
				c++
			default:
				return c
			}
		}
	}
	n.HomeVoice(func([]byte) {})
	if c := reply(); c != 0 { // CONTROL
		t.Fatalf("no word asked for, told %d times", c)
	}
	n.HomeVoiceOver(func() { told <- struct{}{} })
	if c := reply(); c != 1 {
		t.Fatalf("the device's reply: told %d times, want once", c)
	}
	n.RemoteVoice(func([]byte) {})
	if c := reply(); c != 0 {
		t.Fatalf("a terminal heard the reply, and the device was told %d times", c)
	}
	n.RemoteVoice(nil)
	if c := reply(); c != 1 {
		t.Fatalf("after the terminal left: told %d times, want once", c)
	}
	// the word asked for before the speaker is given: the same
	m := &Dialogue{frames: make(chan audio.Frame, 16), spk: spk, Engine: n.Engine}
	m.Ev = evlog.New(io.Discard)
	n.HomeVoice(nil)
	m.HomeVoiceOver(func() { told <- struct{}{} })
	m.HomeVoice(func([]byte) {})
	if c := reply(); c != 1 {
		t.Fatalf("the word asked for first: told %d times, want once", c)
	}
	// while a terminal has her voice, the device's word waits with its speaker
	m.RemoteVoice(func([]byte) {})
	m.HomeVoiceOver(func() { told <- struct{}{} })
	if c := reply(); c != 0 {
		t.Fatalf("the word asked for under a terminal: told %d times of the terminal's reply", c)
	}
}

// The device's application says that its microphone opened in the middle of a sound (HomeMissedStart): the word goes
// to her dialogue's own goroutine, as every word to it does, and is taken there.
func TestTheDeviceSaysThatItMissedTheStart(t *testing.T) {
	n := &Dialogue{Engine: dialog.New(dialog.Config{}, nil, nil, nil, nil, func(string, map[string]any) {})}
	n.HomeMissedStart()
	select {
	case f := <-n.Engine.Ctl:
		f(n.Engine)
	default:
		t.Fatal("nothing was said to her dialogue")
	}
}
