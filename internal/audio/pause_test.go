package audio

import (
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

// A pause stops her voice at once and keeps her place (the user, 2026-12-19: "it should be a hard stop for speech"):
// the listener drops what it holds, nothing reaches it while paused, and the reply goes on from where it was heard,
// to its end. Each sample is its own position in the reply (mod 32768), so what the listener got says where.
func TestAPauseStopsHerVoiceAndKeepsHerPlace(t *testing.T) {
	type got struct {
		at  time.Time
		pcm []byte
	}
	var mu sync.Mutex
	var rx []got
	s := NewSpeaker("", 24000)
	s.SetRemote(func(p []byte) {
		mu.Lock()
		rx = append(rx, got{time.Now(), append([]byte(nil), p...)})
		mu.Unlock()
	})
	const n = 24000 // one second
	pcm := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(i%32768))
	}
	s.Write(pcm)
	s.Finish()
	time.Sleep(400 * time.Millisecond)
	s.Pause(true)
	paused := time.Now()
	if !s.Paused() || !s.Ducked() {
		t.Fatal("not paused")
	}
	time.Sleep(500 * time.Millisecond)
	s.Pause(false)
	resumed := time.Now()
	select {
	case ok := <-s.Done:
		if !ok {
			t.Fatal("the reply did not play out")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no end")
	}
	mu.Lock()
	defer mu.Unlock()
	first := func(p []byte) int { return int(binary.LittleEndian.Uint16(p)) }
	dropAt, heardTo := -1, 0
	for i, g := range rx {
		if g.pcm == nil {
			dropAt = i
			break
		}
	}
	if dropAt < 0 {
		t.Fatal("the listener was not told to drop what it holds")
	}
	for _, g := range rx[dropAt+1:] {
		if g.at.Before(resumed) {
			t.Fatalf("a piece sent while paused (%v after the pause)", g.at.Sub(paused))
		}
	}
	// where she was heard when paused: real time since the first piece, within the quarter second sent ahead
	heardTo = int(paused.Sub(rx[0].at).Seconds() * 24000)
	after := rx[dropAt+1:]
	if len(after) == 0 {
		t.Fatal("nothing after the pause")
	}
	if at := first(after[0].pcm); at > heardTo+480 || at < heardTo-2*480 {
		t.Fatalf("resumed at sample %d, heard to about %d", at, heardTo)
	}
	// and on, in order, to the end (her tail's silence after it)
	next := first(after[0].pcm)
	for _, g := range after {
		if v := first(g.pcm); v != next%32768 && !(v == 0 && next >= n) {
			t.Fatalf("a gap or a jump: sample %d, wanted %d", v, next)
		}
		next += len(g.pcm) / 2
	}
	if next < n {
		t.Fatalf("not played to the end: %d of %d", next, n)
	}
}

// CONTROL: a reply cut while paused ends (Done false), and nothing more is sent.
func TestACutEndsAPausedReply(t *testing.T) {
	var mu sync.Mutex
	sent := 0
	s := NewSpeaker("", 24000)
	s.SetRemote(func(p []byte) { mu.Lock(); sent++; mu.Unlock() })
	s.Write(make([]byte, 48000))
	time.Sleep(200 * time.Millisecond)
	s.Pause(true)
	s.Cut()
	select {
	case ok := <-s.Done:
		if ok {
			t.Fatal("a cut reply reported as played out")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a paused reply did not end when cut")
	}
	mu.Lock()
	n := sent
	mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if sent > n+1 {
		t.Fatalf("pieces sent after the cut: %d", sent-n)
	}
}
