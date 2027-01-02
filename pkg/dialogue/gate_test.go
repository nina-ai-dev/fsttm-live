package dialogue

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
)

// TestStandInRecorder is not a test: it is the recorder the tests below put on the PATH as arecord. It notes its start
// and writes a recorded utterance and a pause, over and over, 20 ms every 20 ms. "fail" in its folder: it fails.
func TestStandInRecorder(t *testing.T) {
	dir := os.Getenv("STAND_IN")
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "starts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	f.Close()
	if _, err := os.Stat(filepath.Join(dir, "fail")); err == nil {
		os.Exit(1)
	}
	wav, err := os.ReadFile("../../testdata/utt/wake.wav")
	if err != nil {
		os.Exit(2)
	}
	i := strings.Index(string(wav), "data")
	pcm := append([]byte(nil), wav[i+8:i+8+int(binary.LittleEndian.Uint32(wav[i+4:]))]...)
	pcm = append(pcm, make([]byte, 2*audio.Rate*3/2)...)
	tick := time.NewTicker(20 * time.Millisecond)
	for at := 0; ; at = (at + 640) % (len(pcm) / 640 * 640) {
		if _, err := os.Stdout.Write(pcm[at : at+640]); err != nil {
			os.Exit(0)
		}
		<-tick.C
	}
}

type standIn struct {
	t     *testing.T
	dir   string
	lines syncBuilder
	n     *Dialogue
}

func (s *standIn) starts() int {
	b, _ := os.ReadFile(filepath.Join(s.dir, "starts"))
	return strings.Count(string(b), "\n")
}

func (s *standIn) count(kind string) int { return strings.Count(s.lines.String(), `"ev":"`+kind+`"`) }

func (s *standIn) until(what string, d time.Duration, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(d); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("%s: not within %v; %d recorder starts\n%s", what, d, s.starts(), s.lines.String())
		}
	}
}

// gone: the newest recorder's process has ended.
func (s *standIn) gone() bool {
	b, _ := os.ReadFile(filepath.Join(s.dir, "starts"))
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return true
	}
	_, err := os.Stat("/proc/" + f[len(f)-1])
	return err != nil
}

// dialogueOnStandIn: a dialogue whose recorder is the stand-in above, with no cloud and no key; before: the host's,
// before it runs.
func dialogueOnStandIn(t *testing.T, fail bool, before func(n *Dialogue)) *standIn {
	t.Helper()
	s := &standIn{t: t, dir: t.TempDir()}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sh := "#!/bin/sh\nexec " + bin + " -test.run='^TestStandInRecorder$'\n"
	charter, conf := filepath.Join(s.dir, "charter.md"), filepath.Join(s.dir, "conf.yaml")
	for file, text := range map[string]string{filepath.Join(s.dir, "arecord"): sh, charter: "You are a voice.",
		conf: "key: " + filepath.Join(s.dir, "no-key") + "\ncharter: " + charter +
			"\nmodels:\n  mind: openai:fake\n  mind_url: http://127.0.0.1:1/v1/chat/completions\naudio:\n  device: hw:stand-in\n  channels: 1\n  speech: 0\n  ref: -1\nprefs:\n  voice: false\n  mic: true\n"} {
		if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if fail {
		os.WriteFile(filepath.Join(s.dir, "fail"), nil, 0o600)
	}
	t.Setenv("PATH", s.dir+":"+os.Getenv("PATH"))
	t.Setenv("STAND_IN", s.dir)
	cfg, err := LoadConfig(conf)
	if err != nil {
		t.Fatal(err)
	}
	if s.n, err = New(context.Background(), cfg, NewEvents(io.Writer(&s.lines)), Tools{}); err != nil {
		t.Fatal(err)
	}
	if before != nil {
		before(s.n)
	}
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); s.n.Run(ctx) }()
	t.Cleanup(func() { stop(); <-ran })
	return s
}

// The gate: shut before she runs, no recorder and nothing heard; opened, she hears; shut, the recorder ends, what she
// was hearing is closed, and nothing more is heard; opened again, she hears. A shut gate is no capture_error. CONTROL:
// with no gate the same recorder is started at once and she hears it.
func TestTheRoomGate(t *testing.T) {
	t.Run("CONTROL: no gate", func(t *testing.T) {
		s := dialogueOnStandIn(t, false, nil)
		s.until("heard", 5*time.Second, func() bool { return s.count("vad_start") > 0 })
		if e := s.n.Status().Ears; e == "" {
			t.Fatal("her status says she does not hear")
		}
	})
	s := dialogueOnStandIn(t, false, func(n *Dialogue) { n.RoomGate(false) })
	time.Sleep(700 * time.Millisecond)
	if s.starts() != 0 || s.count("vad_start") != 0 || s.n.Status().Ears != "" {
		t.Fatalf("shut: %d recorder starts, ears %q\n%s", s.starts(), s.n.Status().Ears, s.lines.String())
	}
	for turn := 1; turn <= 2; turn++ {
		heard := s.count("vad_start")
		s.n.RoomGate(true)
		s.n.RoomGate(true) // said twice: once
		s.until("started", time.Second, func() bool { return s.starts() == turn })
		s.until("heard", 5*time.Second, func() bool { return s.count("vad_start") > heard })
		if s.n.Status().Ears == "" {
			t.Fatal("open: her status says she does not hear")
		}
		s.n.RoomGate(false)
		s.until("the recorder ended", time.Second, s.gone)
		s.until("what she was hearing closed", 3*time.Second, func() bool {
			return s.count("vad_start") == s.count("vad_end")+s.count("vad_noise")
		})
		heard = s.count("vad_start")
		time.Sleep(1500 * time.Millisecond)
		if s.starts() != turn || s.count("vad_start") != heard || s.n.Status().Ears != "" {
			t.Fatalf("shut again: %d recorder starts, ears %q\n%s", s.starts(), s.n.Status().Ears, s.lines.String())
		}
	}
	if s.count("capture_error") != 0 {
		t.Fatalf("a shut gate was told as an error\n%s", s.lines.String())
	}
}

// An opening does not wait for the backoff of a recorder that failed before, and the backoff begins anew.
func TestAnOpeningDoesNotWaitForTheBackoff(t *testing.T) {
	s := dialogueOnStandIn(t, true, nil)
	s.until("failed, and failed again after the backoff", 5*time.Second, func() bool { return s.starts() == 2 })
	s.n.RoomGate(false)
	s.n.RoomGate(true) // the wait under way is 4 s
	s.until("started at the opening", time.Second, func() bool { return s.starts() == 3 })
	s.until("failed again, after the first wait", 3*time.Second, func() bool { return s.starts() == 4 })
	if n := s.count("capture_error"); n != 2 || !strings.Contains(s.lines.String()[strings.LastIndex(s.lines.String(), `"capture_error"`)-120:], `"retry_s":2`) {
		t.Fatalf("%d capture_error rows; want one before the shutting and one after, each at 2 s\n%s", n, s.lines.String())
	}
}

// A frame read before the gate's last change, or while it is shut, is stale; a remote microphone's (no stamp) never.
func TestAFrameOfAnotherOpeningIsStale(t *testing.T) {
	n := &Dialogue{}
	c := &audio.Capture{}
	n.gateCapture(c)
	read := func() audio.Frame { stamp, _ := c.Gate(); return audio.Frame{Room: stamp} }
	first := read()
	if n.staleFrame(first) {
		t.Fatal("no gate: stale")
	}
	n.RoomGate(false)
	if !n.staleFrame(first) || n.staleFrame(audio.Frame{}) {
		t.Fatal("shut: the room's frame heard, or a remote one dropped")
	}
	if _, open := c.Gate(); open {
		t.Fatal("the capture may start while shut")
	}
	n.RoomGate(true)
	if !n.staleFrame(first) || n.staleFrame(read()) {
		t.Fatal("opened again: a frame from before heard, or one of this opening dropped")
	}
}
