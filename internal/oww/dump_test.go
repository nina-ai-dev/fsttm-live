package oww

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// With prefs.mic_dump on, an utterance's end keeps what the wake word heard: the utterance and the 3 s before it, as a
// WAV (nina-controller, 2026-12-18: to see where a phone's capture cuts a name); off, nothing is kept.
func TestAnUtteranceIsKeptAsWhatTheWakeWordHeard(t *testing.T) {
	dir := t.TempDir()
	s := &Stream{label: "NINA", in: make(chan []byte, 1000)}
	frame := func(i int) []byte { return bytes.Repeat([]byte{byte(i), byte(i >> 8)}, 320) } // 20 ms, its number in it
	for i := 0; i < 100; i++ {
		s.Hear(frame(i)) // off: nothing kept
	}
	s.SetDump(dir)
	for i := 0; i < 500; i++ { // 10 s: more than the ring holds
		s.Hear(frame(i))
	}
	s.Begin()
	s.End()
	var fs []string
	for w := 0; w < 100 && len(fs) == 0; w++ {
		fs, _ = filepath.Glob(filepath.Join(dir, "mic-*.wav"))
		time.Sleep(20 * time.Millisecond)
	}
	if len(fs) != 1 {
		t.Fatalf("%d files kept, want 1", len(fs))
	}
	b, _ := os.ReadFile(fs[0])
	if string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || binary.LittleEndian.Uint32(b[24:]) != 16000 {
		t.Fatalf("not a 16 kHz WAV: % x", b[:44])
	}
	pcm := b[44:]
	if n := len(pcm); n < 3*32000 || n > 3*32000+3200 {
		t.Errorf("%d bytes kept, want the 3 s before an utterance that just began (%d)", n, 3*32000)
	}
	if !bytes.Equal(pcm[len(pcm)-640:], frame(499)) {
		t.Error("the last frame heard is not the last kept")
	}
	if fi, _ := os.Stat(fs[0]); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v: her sound is hers (0600)", fi.Mode().Perm())
	}
	s.SetDump("")
	s.Begin()
	s.End()
	time.Sleep(100 * time.Millisecond)
	if fs, _ = filepath.Glob(filepath.Join(dir, "mic-*.wav")); len(fs) != 1 {
		t.Errorf("switched off, %d files (one more kept)", len(fs))
	}
}

// Only the last dumpKeep are kept.
func TestOnlyTheLastDumpsAreKept(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < dumpKeep+3; i++ {
		writeDump(dir, make([]byte, 640), float32(i)/100, false)
		time.Sleep(2 * time.Millisecond) // a name each (milliseconds in it)
	}
	if fs, _ := filepath.Glob(filepath.Join(dir, "mic-*.wav")); len(fs) != dumpKeep {
		t.Errorf("%d kept, want %d", len(fs), dumpKeep)
	}
}
