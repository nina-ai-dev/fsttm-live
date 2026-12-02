package web

import (
	"sync"
	"time"
)

// sessions: her remote terminals take turns (the user, 2026-12-02: "two PCs in the office: no deep sessions, the
// dialogue one after the other"). Each /api/audio connection is a terminal; one holds the floor: her microphone is
// its, her voice goes to it. A terminal asking for her (its mic or voice on) while she is in a conversation, here or
// with another, waits: it is told {"hold": true, "pos": N} (her screen plays the hold music, "busy, please wait").
// When she is free again (asleep, nothing heard, said or playing), the first waiting takes the floor: she wakes there
// and greets it ("Sorry for waiting" only when it waited). One asking while she is free takes the floor at once.
type remote interface {
	RemoteMic(bool)
	RemoteFrame([]byte)
	RemoteVoice(func([]byte))
}

type term struct {
	send    func([]byte)         // her voice to it (nil: a cut)
	note    func(map[string]any) // a text message to it (hold, floor)
	mic     bool
	voice   bool
	waiting time.Time // since when it waits for the floor (zero: it does not)
}

type sessions struct {
	mu sync.Mutex
	ra remote
	// status: whether she is awake, and active (hearing, replying or speaking). Her conversation is over when she is
	// asleep, or her turn done and nothing more for grace (the user, 2026-12-02: her loop finished, the next terminal
	// has her; not her 90 s awake after it)
	status     func() (awake, active bool)
	lastActive time.Time
	say        func(string) // her words on the floor (the greeting)
	now        func() time.Time
	terms      []*term
	floor      *term
}

// waitedLong: past this, the greeting says sorry for the waiting
const waitedLong = 3 * time.Second

// grace: her conversation's quiet after a turn before the next terminal has her (a follow-up from the same one first)
const grace = 8 * time.Second

// busy: she is in a conversation (with a terminal or the room): active, or awake and active within grace
func (s *sessions) busy() bool {
	awake, active := s.status()
	s.mu.Lock()
	defer s.mu.Unlock()
	if active {
		s.lastActive = s.now()
	}
	return awake && (active || s.now().Sub(s.lastActive) < grace)
}

func (s *sessions) join(send func([]byte), note func(map[string]any)) *term {
	t := &term{send: send, note: note}
	s.mu.Lock()
	s.terms = append(s.terms, t)
	s.mu.Unlock()
	return t
}

// leave: a terminal gone; the floor it held passes to the first waiting, or is free (the room's microphone and
// speakers again).
func (s *sessions) leave(t *term) {
	s.mu.Lock()
	for i, x := range s.terms {
		if x == t {
			s.terms = append(s.terms[:i], s.terms[i+1:]...)
			break
		}
	}
	held := s.floor == t
	if held {
		s.floor = nil
	}
	s.mu.Unlock()
	if held {
		s.ra.RemoteMic(false)
		s.ra.RemoteVoice(nil)
	}
	s.queueNotes()
	s.tick()
}

// want: a terminal's mic and voice switches (nil: unchanged).
func (s *sessions) want(t *term, mic, voice *bool) {
	busy := s.busy() // asked before the lock: busy takes it
	s.mu.Lock()
	if mic != nil {
		t.mic = *mic
	}
	if voice != nil {
		t.voice = *voice
	}
	if s.floor == t { // the floor's: as before, her microphone and voice follow its switches
		s.mu.Unlock()
		if mic != nil {
			s.ra.RemoteMic(*mic)
		}
		if voice != nil {
			s.ra.RemoteVoice(s.sink(t))
		}
		return
	}
	asks := t.mic || t.voice
	if !asks { // it asks for her no more: out of the line
		was := !t.waiting.IsZero()
		t.waiting = time.Time{}
		s.mu.Unlock()
		if was {
			t.note(map[string]any{"hold": false})
			s.queueNotes()
		}
		return
	}
	free := !busy // in a conversation with another terminal or with the room (no terminal's floor): it waits
	if !free {
		if t.waiting.IsZero() {
			t.waiting = s.now()
		}
		s.mu.Unlock()
		s.queueNotes()
		return
	}
	s.mu.Unlock()
	s.take(t, false)
}

func (s *sessions) sink(t *term) func([]byte) {
	if t.voice {
		return t.send
	}
	return nil
}

// take: t holds the floor (the one before loses it); greet: she says hello there, sorry when it waited long.
func (s *sessions) take(t *term, greet bool) {
	s.mu.Lock()
	prev := s.floor
	s.floor = t
	s.lastActive = s.now() // its conversation starts: the grace to speak, before another may have her
	waited := !t.waiting.IsZero() && s.now().Sub(t.waiting) >= waitedLong
	t.waiting = time.Time{}
	s.mu.Unlock()
	if prev != nil && prev != t {
		prev.note(map[string]any{"floor": false})
	}
	t.note(map[string]any{"floor": true, "hold": false})
	s.ra.RemoteVoice(s.sink(t))
	s.ra.RemoteMic(false) // its microphone now: turned on again, she wakes there
	s.ra.RemoteMic(t.mic)
	s.queueNotes()
	if greet {
		if waited {
			s.say("Sorry for waiting. How can I help you?")
		} else {
			s.say("How can I help you?")
		}
	}
}

// frame: a terminal's microphone sound, heard only from the floor's.
func (s *sessions) frame(t *term, pcm []byte) {
	s.mu.Lock()
	mine := s.floor == t
	s.mu.Unlock()
	if mine {
		s.ra.RemoteFrame(pcm)
	}
}

// tick: she is free and someone waits: the first waiting takes the floor, greeted.
func (s *sessions) tick() {
	if s.busy() {
		return
	}
	s.mu.Lock()
	var next *term
	for _, t := range s.terms {
		if !t.waiting.IsZero() && (next == nil || t.waiting.Before(next.waiting)) {
			next = t
		}
	}
	s.mu.Unlock()
	if next != nil {
		s.take(next, true)
	}
}

// queueNotes: each waiting terminal told its place in the line (from 1, the first waiting).
func (s *sessions) queueNotes() {
	s.mu.Lock()
	var line []*term
	for _, t := range s.terms {
		if !t.waiting.IsZero() {
			line = append(line, t)
		}
	}
	s.mu.Unlock()
	for i := range line {
		for j := i + 1; j < len(line); j++ {
			if line[j].waiting.Before(line[i].waiting) {
				line[i], line[j] = line[j], line[i]
			}
		}
	}
	for i, t := range line {
		t.note(map[string]any{"hold": true, "pos": i + 1})
	}
}
