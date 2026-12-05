package dialogue

import (
	"sync"
	"testing"
	"time"
)

type player struct {
	mu      sync.Mutex
	what    string
	playing bool
	plays   int
}

func (p *player) resume() *Resume {
	return &Resume{
		Now:   func() (string, bool) { p.mu.Lock(); defer p.mu.Unlock(); return p.what, p.playing },
		Pause: func() { p.mu.Lock(); p.playing = false; p.mu.Unlock() },
		Play:  func(w string) { p.mu.Lock(); p.what, p.playing = w, true; p.plays++; p.mu.Unlock() },
	}
}

// Continue resumes only what Hush paused, once (idempotent). CONTROL: the person stopped it meanwhile ("stop the
// radio"): not restarted; another station chosen meanwhile: left as it is; nothing playing at Hush: nothing played.
func TestContinueResumesOnlyWhatWasHushed(t *testing.T) {
	p := &player{what: "jazz", playing: true}
	r := p.resume()
	r.Hush()
	r.Hush()
	if p.playing {
		t.Fatal("not paused")
	}
	r.Continue()
	r.Continue()
	if !p.playing || p.plays != 1 {
		t.Fatalf("resumed %v, %d plays", p.playing, p.plays)
	}

	r.Hush()
	p.what = "" // the person: "stop the radio"
	r.Continue()
	if p.playing || p.plays != 1 {
		t.Fatal("CONTROL: restarted what the person stopped")
	}
	p.what, p.playing = "jazz", true
	r.Hush()
	p.what, p.playing = "news", true // another station, asked for in the exchange
	r.Continue()
	if p.what != "news" || p.plays != 1 {
		t.Fatal("CONTROL: the new station replaced")
	}
	q := &player{}
	rq := q.resume()
	rq.Hush()
	rq.Continue()
	if q.plays != 0 {
		t.Fatal("CONTROL: played with nothing playing")
	}
}

type countHusher struct {
	mu        sync.Mutex
	hush, con int
}

func (c *countHusher) Hush()     { c.mu.Lock(); c.hush++; c.mu.Unlock() }
func (c *countHusher) Continue() { c.mu.Lock(); c.con++; c.mu.Unlock() }

type panicHusher struct{}

func (panicHusher) Hush()     { panic("broken") }
func (panicHusher) Continue() { panic("broken") }

// Every registered husher gets the engine's hush and continue, in order, off the engine's goroutine; one that panics
// harms nothing. CONTROL: with none registered, the fan-out is a no-op.
func TestHushersAreCalledAndNeverBlock(t *testing.T) {
	n := &Dialogue{}
	n.fan(true, "none") // CONTROL
	c := &countHusher{}
	n.OnHush(panicHusher{})
	n.OnHush(c)
	n.fan(true, "name")
	n.fan(false, "free")
	for i := 0; i < 100; i++ {
		c.mu.Lock()
		ok := c.hush == 1 && c.con == 1
		c.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("hush %d continue %d", c.hush, c.con)
}
