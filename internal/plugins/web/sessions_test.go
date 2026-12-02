package web

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeHer is her dialogue as the sessions see it: whose microphone, whose voice, what she said, whether she is busy.
type fakeHer struct {
	mu     sync.Mutex
	mic    bool
	wakes  int
	voice  func([]byte)
	frames int
	said   []string
	busy   bool
}

func (f *fakeHer) RemoteMic(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on && !f.mic {
		f.wakes++
	}
	f.mic = on
}
func (f *fakeHer) RemoteFrame([]byte)         { f.mu.Lock(); f.frames++; f.mu.Unlock() }
func (f *fakeHer) RemoteVoice(s func([]byte)) { f.mu.Lock(); f.voice = s; f.mu.Unlock() }

type fakeTerm struct {
	name  string
	notes []map[string]any
	heard int
}

func (t *fakeTerm) last() map[string]any {
	if len(t.notes) == 0 {
		return nil
	}
	return t.notes[len(t.notes)-1]
}

func b(v bool) *bool { return &v }

// Two terminals: the first talks with her; the second, asking meanwhile, is told to wait (its place); when she is free
// the second takes the floor, she wakes there and greets it (sorry: it waited); only the floor's microphone is heard,
// her voice goes only to it; the first's leaving frees nothing it does not hold.
func TestTerminalsTakeTurns(t *testing.T) {
	her := &fakeHer{}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := &sessions{ra: her, now: func() time.Time { return now },
		status: func() (bool, bool) { her.mu.Lock(); defer her.mu.Unlock(); return her.busy, her.busy },
		say:    func(x string) { her.mu.Lock(); her.said = append(her.said, x); her.mu.Unlock() }}
	mk := func(name string) (*fakeTerm, *term) {
		ft := &fakeTerm{name: name}
		return ft, s.join(func([]byte) { ft.heard++ }, func(m map[string]any) { ft.notes = append(ft.notes, m) })
	}
	a, ta := mk("office A")
	bb, tb := mk("office B")

	s.want(ta, b(true), b(true)) // A asks: she is free, A has the floor at once, no greeting (A speaks first)
	if s.floor != ta || !her.mic || her.wakes != 1 || len(her.said) != 0 || a.last()["floor"] != true {
		t.Fatalf("A's ask: floor %v mic %v wakes %d said %v notes %v", s.floor == ta, her.mic, her.wakes, her.said, a.notes)
	}
	her.busy = true // she is talking with A
	s.want(tb, b(true), b(true))
	if s.floor != ta || bb.last()["hold"] != true || fmt.Sprint(bb.last()["pos"]) != "1" {
		t.Fatalf("B while she is busy: floor A %v, B told %v", s.floor == ta, bb.notes)
	}
	s.frame(tb, []byte{0, 0})
	s.frame(ta, []byte{0, 0})
	if her.frames != 1 {
		t.Fatalf("heard %d frames: only the floor's microphone", her.frames)
	}
	her.voice([]byte{1})
	if a.heard != 1 || bb.heard != 0 {
		t.Fatalf("her voice to A %d, to B %d", a.heard, bb.heard)
	}
	s.tick() // still busy: nothing changes
	if s.floor != ta {
		t.Fatal("the floor moved while she was busy")
	}
	now = now.Add(20 * time.Second)
	her.busy = false // she went to sleep on A
	wakes := her.wakes
	s.tick()
	if s.floor != tb || bb.last()["floor"] != true || a.last()["floor"] != false || her.wakes != wakes+1 {
		t.Fatalf("she free: floor B %v, B %v, A %v, woke %d", s.floor == tb, bb.notes, a.notes, her.wakes-wakes)
	}
	if len(her.said) != 1 || her.said[0] != "Sorry for waiting. How can I help you?" {
		t.Fatalf("her greeting: %q", her.said)
	}
	her.voice([]byte{1})
	if bb.heard != 1 || a.heard != 1 {
		t.Fatalf("her voice now to B: A %d, B %d", a.heard, bb.heard)
	}
	// A leaves: B keeps the floor
	s.leave(ta)
	if s.floor != tb || !her.mic {
		t.Fatal("A's leaving took B's floor")
	}
	// a short wait: greeted without the sorry
	c, tc := mk("office C")
	her.busy = true
	s.want(tc, b(true), b(true))
	now = now.Add(time.Second)
	her.busy = false
	s.tick()
	if s.floor != tc || her.said[len(her.said)-1] != "How can I help you?" || c.last()["floor"] != true {
		t.Fatalf("C after a short wait: %v %q", s.floor == tc, her.said)
	}
	// B gives up while waiting: out of the line, told so
	her.busy = true
	s.want(tb, b(true), nil)
	s.want(tb, b(false), b(false))
	if bb.last()["hold"] != false {
		t.Fatalf("B leaving the line: %v", bb.last())
	}
	her.busy = false
	s.tick()
	if s.floor != tc {
		t.Fatal("the floor went to one no longer waiting")
	}
	// the floor's terminal gone: her microphone and voice back to the room
	s.leave(tc)
	if s.floor != nil || her.mic || her.voice != nil {
		t.Fatalf("C gone: floor %v mic %v voice %v", s.floor, her.mic, her.voice != nil)
	}
}

// Three waiting: each told its place, by when it asked; the first to ask is the first to have her.
func TestTheLineIsByWhenTheyAsked(t *testing.T) {
	her := &fakeHer{busy: true}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := &sessions{ra: her, now: func() time.Time { return now }, status: func() (bool, bool) { return her.busy, her.busy }, say: func(string) {}}
	var fts []*fakeTerm
	var ts []*term
	for i := 0; i < 4; i++ {
		ft := &fakeTerm{}
		fts = append(fts, ft)
		ts = append(ts, s.join(func([]byte) {}, func(m map[string]any) { ft.notes = append(ft.notes, m) }))
	}
	her.busy = false
	s.want(ts[0], b(true), nil) // the floor
	her.busy = true
	for _, i := range []int{3, 1, 2} {
		now = now.Add(time.Second)
		s.want(ts[i], b(true), nil)
	}
	if fmt.Sprint(fts[3].last()["pos"], fts[1].last()["pos"], fts[2].last()["pos"]) != "1 2 3" {
		t.Fatalf("places: %v %v %v", fts[3].last(), fts[1].last(), fts[2].last())
	}
	her.busy = false
	s.tick()
	if s.floor != ts[3] || fmt.Sprint(fts[1].last()["pos"], fts[2].last()["pos"]) != "1 2" {
		t.Fatalf("the first to ask has her: %v, then %v %v", s.floor == ts[3], fts[1].last(), fts[2].last())
	}
}

// She in a conversation with the room (no terminal holds her floor): a terminal asking waits too, and has her when
// she is free.
func TestTheRoomsConversationIsWaitedFor(t *testing.T) {
	her := &fakeHer{busy: true}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := &sessions{ra: her, now: func() time.Time { return now }, status: func() (bool, bool) { return her.busy, her.busy },
		say: func(x string) { her.said = append(her.said, x) }}
	ft := &fakeTerm{}
	tt := s.join(func([]byte) {}, func(m map[string]any) { ft.notes = append(ft.notes, m) })
	s.want(tt, b(true), b(true))
	if s.floor != nil || her.mic || ft.last()["hold"] != true {
		t.Fatalf("she talks with the room: the terminal took her (%v, mic %v): %v", s.floor == tt, her.mic, ft.notes)
	}
	now = now.Add(10 * time.Second)
	her.busy = false
	s.tick()
	if s.floor != tt || !her.mic || len(her.said) != 1 || her.said[0] != "Sorry for waiting. How can I help you?" {
		t.Fatalf("she free: %v %v %q", s.floor == tt, her.mic, her.said)
	}
}

// Her turn done, she stays awake a while: a terminal waits out only the grace (a follow-up from the one she talked
// with), not her whole awake time; past it she is free, awake or not.
func TestHerLoopDoneTheNextHasHer(t *testing.T) {
	her := &fakeHer{}
	awake, active := true, true
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := &sessions{ra: her, now: func() time.Time { return now }, status: func() (bool, bool) { return awake, active }, say: func(string) {}}
	ft := &fakeTerm{}
	tt := s.join(func([]byte) {}, func(m map[string]any) { ft.notes = append(ft.notes, m) })
	s.want(tt, b(true), nil)
	if ft.last()["hold"] != true {
		t.Fatalf("she is replying: %v", ft.notes)
	}
	active = false // her turn done, still awake
	now = now.Add(3 * time.Second)
	s.tick()
	if s.floor == tt {
		t.Fatal("taken within the grace: no room for a follow-up")
	}
	now = now.Add(6 * time.Second)
	s.tick()
	if s.floor != tt {
		t.Fatal("still waiting past the grace, she awake but done")
	}
}

// A terminal that just took the floor (she woke there) has the grace to speak: another asking at once waits, and has
// her when the first stays silent past it, greeted.
func TestTheNewFloorHasTimeToSpeak(t *testing.T) {
	her := &fakeHer{}
	awake := false
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := &sessions{ra: her, now: func() time.Time { return now }, status: func() (bool, bool) { return awake, false },
		say: func(x string) { her.said = append(her.said, x) }}
	fa, fb := &fakeTerm{}, &fakeTerm{}
	ta := s.join(func([]byte) {}, func(m map[string]any) { fa.notes = append(fa.notes, m) })
	tb := s.join(func([]byte) {}, func(m map[string]any) { fb.notes = append(fb.notes, m) })
	s.want(ta, b(true), b(true))
	awake = true // she woke on A
	now = now.Add(1500 * time.Millisecond)
	s.want(tb, b(true), b(true))
	if s.floor != ta || fb.last()["hold"] != true {
		t.Fatalf("B took A's floor before A spoke: %v %v", s.floor == tb, fb.notes)
	}
	now = now.Add(8 * time.Second)
	s.tick()
	if s.floor != tb || len(her.said) != 1 || her.said[0] != "Sorry for waiting. How can I help you?" {
		t.Fatalf("A silent past the grace: %v %q", s.floor == tb, her.said)
	}
}
