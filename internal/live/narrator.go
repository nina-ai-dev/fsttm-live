package live

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/genai"
)

// Narrator is her second voice connection (PROTOTYPE s-5621d2ba; the maintainer, 2026-12-05: "move narration
// explanation to the secondary connection, make it unblocking"): a Live session of its own (her voice's key, her
// voice's name, audio out only, no tools, no microphone) that reads a given text aloud exactly. Her explanation is
// spoken by it, never as a turn of her main session, which stays free to answer. Opened on demand, closed after
// Idle with nothing to read.
type Narrator struct {
	Open      func(context.Context) (*genai.Client, error)
	Model     string
	VoiceName string
	Idle      time.Duration // closed after this long unused (0: one minute)
	Log       func(string, map[string]any)

	mu    sync.Mutex
	sess  narratorSession
	gen   int
	job   *narration
	timer *time.Timer
	// dial: a test's session; nil: a Live session
	dial func(ctx context.Context) (narratorSession, error)
}

// narratorSession is what the narrator uses of a Live session (genai.Session; a test's fake).
type narratorSession interface {
	SendClientContent(genai.LiveClientContentInput) error
	Receive() (*genai.LiveServerMessage, error)
	Close() error
}

type narration struct {
	out  func([]byte)
	done func(error)
	end  sync.Once
	gone bool
}

// NarratorSystem: what the narrator is told: to read, nothing else.
const NarratorSystem = "You are a reader. Each message is a text to read aloud to the person: read it exactly, word for word, in " +
	"its language, in a warm, natural voice. Never add, leave out, introduce, summarize, answer or comment on anything."

func (n *Narrator) config() *genai.LiveConnectConfig {
	c := &genai.LiveConnectConfig{
		ResponseModalities: []genai.Modality{genai.ModalityAudio},
		SystemInstruction:  &genai.Content{Parts: []*genai.Part{{Text: NarratorSystem}}},
	}
	if n.VoiceName != "" {
		c.SpeechConfig = &genai.SpeechConfig{VoiceConfig: &genai.VoiceConfig{
			PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: n.VoiceName}}}
	}
	return c
}

func (n *Narrator) log(k string, f map[string]any) {
	if n.Log != nil {
		n.Log(k, f)
	}
}

// Speak reads text aloud: its audio to out as it comes, then done(nil); done(err) when it could not be read (its
// session did not open: nothing was given to out). stop ends it at once (done is not called then). One at a time: a
// new one stops the one reading.
func (n *Narrator) Speak(text string, out func([]byte), done func(error)) (stop func()) {
	j := &narration{out: out, done: done}
	stop = func() { n.stop(j) }
	go func() {
		s, gen, err := n.session()
		if err != nil {
			n.log("narrator_failed", map[string]any{"err": err.Error()})
			j.end.Do(func() { done(err) })
			return
		}
		n.mu.Lock()
		if j.gone {
			n.mu.Unlock()
			return
		}
		if old := n.job; old != nil && old != j { // one reading at a time: the older one stops
			n.mu.Unlock()
			n.stop(old)
			s, gen, err = n.session()
			if err != nil {
				j.end.Do(func() { done(err) })
				return
			}
			n.mu.Lock()
		}
		n.job = j
		n.mu.Unlock()
		tc := true
		if err := s.SendClientContent(genai.LiveClientContentInput{Turns: []*genai.Content{{Role: "user",
			Parts: []*genai.Part{{Text: text}}}}, TurnComplete: &tc}); err != nil {
			n.drop(gen)
			j.end.Do(func() { done(err) })
		}
	}()
	return stop
}

// stop: the reading ends now; its session is closed (what it would still send is not wanted), the next opens anew.
func (n *Narrator) stop(j *narration) {
	n.mu.Lock()
	j.gone = true
	cur := n.job == j
	if cur {
		n.job = nil
	}
	n.mu.Unlock()
	j.end.Do(func() {})
	if cur {
		n.Close()
	}
}

// session is the open session, else a new one (and its receiver).
func (n *Narrator) session() (narratorSession, int, error) {
	n.mu.Lock()
	if n.sess != nil {
		s, g := n.sess, n.gen
		n.mu.Unlock()
		return s, g, nil
	}
	cfg := n.config()
	n.mu.Unlock()
	t := time.Now()
	var s narratorSession
	var err error
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if n.dial != nil {
		s, err = n.dial(ctx)
	} else {
		var c *genai.Client
		if n.Open == nil {
			return nil, 0, errors.New("narrator: no client")
		}
		if c, err = n.Open(ctx); err == nil {
			var ls *genai.Session
			if ls, err = c.Live.Connect(ctx, n.Model, cfg); err == nil {
				s = ls
			}
		}
	}
	if err != nil {
		return nil, 0, err
	}
	n.mu.Lock()
	if n.sess != nil { // opened meanwhile
		s.Close()
		s2, g := n.sess, n.gen
		n.mu.Unlock()
		return s2, g, nil
	}
	n.gen++
	n.sess = s
	gen := n.gen
	n.idleLocked()
	n.mu.Unlock()
	n.log("narrator_open", map[string]any{"ms": time.Since(t).Milliseconds(), "model": n.Model})
	go n.receive(s, gen)
	return s, gen, nil
}

func (n *Narrator) receive(s narratorSession, gen int) {
	for {
		m, err := s.Receive()
		n.mu.Lock()
		if gen != n.gen {
			n.mu.Unlock()
			return
		}
		j := n.job
		if err != nil {
			n.sess, n.job = nil, nil
			n.mu.Unlock()
			if j != nil {
				j.end.Do(func() { j.done(err) })
			}
			return
		}
		n.idleLocked()
		n.mu.Unlock()
		if j == nil || m.ServerContent == nil {
			continue
		}
		if mt := m.ServerContent.ModelTurn; mt != nil {
			for _, p := range mt.Parts {
				if p.InlineData != nil && len(p.InlineData.Data) > 0 {
					n.mu.Lock()
					live := !j.gone
					n.mu.Unlock()
					if live {
						j.out(p.InlineData.Data)
					}
				}
			}
		}
		if m.ServerContent.TurnComplete {
			n.mu.Lock()
			if n.job == j {
				n.job = nil
			}
			n.mu.Unlock()
			j.end.Do(func() { j.done(nil) })
		}
	}
}

// drop closes the session of generation gen (a failed send).
func (n *Narrator) drop(gen int) {
	n.mu.Lock()
	if gen == n.gen && n.sess != nil {
		n.sess.Close()
		n.sess = nil
		n.gen++
	}
	n.mu.Unlock()
}

// idleLocked: the session closes after Idle with nothing received or read. Called with n.mu held.
func (n *Narrator) idleLocked() {
	d := n.Idle
	if d <= 0 {
		d = time.Minute
	}
	if n.timer != nil {
		n.timer.Stop()
	}
	gen := n.gen
	n.timer = time.AfterFunc(d, func() {
		n.mu.Lock()
		idle := gen == n.gen && n.job == nil
		n.mu.Unlock()
		if idle {
			n.Close()
		}
	})
}

// Close ends the session now (the next Speak opens one).
func (n *Narrator) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.sess != nil {
		n.gen++
		n.sess.Close()
		n.sess = nil
		n.log("narrator_closed", nil)
	}
}

// SetVoiceName: the next session reads in this voice (the one open is closed).
func (n *Narrator) SetVoiceName(name string) {
	n.mu.Lock()
	same := n.VoiceName == name
	n.VoiceName = name
	n.mu.Unlock()
	if !same {
		n.Close()
	}
}
