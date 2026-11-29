package audio

import (
	"sync"
	"testing"
	"time"
)

// Each reply ends with half a second of silence, played before Done (her last word whole).
func TestAReplyEndsWithSilence(t *testing.T) {
	s := NewSpeaker("", 24000)
	var mu sync.Mutex
	var got []byte
	s.SetRemote(func(p []byte) { mu.Lock(); got = append(got, p...); mu.Unlock() })
	word := make([]byte, 4800) // 0.1 s
	for i := range word {
		word[i] = 0x40
	}
	s.Write(word)
	if !s.Finish() {
		t.Fatal("no reply open")
	}
	select {
	case <-s.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("never done")
	}
	mu.Lock()
	defer mu.Unlock()
	if want := len(word) + int(Tail.Seconds()*24000)*2; len(got) != want {
		t.Fatalf("played %d bytes, want %d (the word and %s of silence)", len(got), want, Tail)
	}
	for _, b := range got[len(word):] {
		if b != 0 {
			t.Fatal("the tail is not silence")
		}
	}
}
