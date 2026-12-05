package live

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

type fakeNarrSess struct {
	mu     sync.Mutex
	sent   []string
	in     chan *genai.LiveServerMessage
	closed bool
}

func (f *fakeNarrSess) SendClientContent(c genai.LiveClientContentInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, c.Turns[0].Parts[0].Text)
	return nil
}
func (f *fakeNarrSess) Receive() (*genai.LiveServerMessage, error) {
	m, ok := <-f.in
	if !ok {
		return nil, errors.New("closed")
	}
	return m, nil
}
func (f *fakeNarrSess) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.in)
	}
	return nil
}

func audioMsg(b []byte) *genai.LiveServerMessage {
	return &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{ModelTurn: &genai.Content{Parts: []*genai.Part{{InlineData: &genai.Blob{Data: b}}}}}}
}

// Her second connection reads the text given, its sound to out, then done; stopped, its session is closed and what
// it would still send is not given; the next reading opens a new one. CONTROL: a session that will not open: done
// with its error, nothing read.
func TestTheNarratorReadsAndStops(t *testing.T) {
	var sessions []*fakeNarrSess
	var mu sync.Mutex
	n := &Narrator{Idle: time.Hour, dial: func(ctx context.Context) (narratorSession, error) {
		mu.Lock()
		defer mu.Unlock()
		s := &fakeNarrSess{in: make(chan *genai.LiveServerMessage, 16)}
		sessions = append(sessions, s)
		return s, nil
	}}
	var got [][]byte
	done := make(chan error, 4)
	n.Speak("You moved on from jazz quickly.", func(b []byte) { mu.Lock(); got = append(got, b); mu.Unlock() }, func(err error) { done <- err })
	waitSent := func(i, want int) *fakeNarrSess {
		for k := 0; k < 200; k++ {
			mu.Lock()
			if len(sessions) > i {
				s := sessions[i]
				mu.Unlock()
				s.mu.Lock()
				ok := len(s.sent) >= want
				s.mu.Unlock()
				if ok {
					return s
				}
			} else {
				mu.Unlock()
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("session %d: nothing sent", i)
		return nil
	}
	s := waitSent(0, 1)
	if s.sent[0] != "You moved on from jazz quickly." {
		t.Fatalf("sent: %q", s.sent)
	}
	s.in <- audioMsg([]byte{1, 2})
	s.in <- &genai.LiveServerMessage{ServerContent: &genai.LiveServerContent{TurnComplete: true}}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(got) != 1 {
		t.Fatalf("its sound: %d", len(got))
	}
	mu.Unlock()
	stop := n.Speak("A second.", func(b []byte) { mu.Lock(); got = append(got, b); mu.Unlock() }, func(err error) { done <- err })
	s = waitSent(0, 2) // the same session, still open
	stop()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed {
		t.Fatal("stopped, its session still open")
	}
	n.Speak("A third.", func([]byte) {}, func(err error) { done <- err })
	waitSent(1, 1)

	bad := &Narrator{dial: func(context.Context) (narratorSession, error) { return nil, errors.New("no key") }}
	bad.Speak("x", func([]byte) { t.Error("CONTROL: read") }, func(err error) { done <- err })
	if err := <-done; err == nil {
		t.Fatal("CONTROL: no error")
	}
}
