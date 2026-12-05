package live

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

type fakeSession struct{}

func (fakeSession) SendRealtimeInput(genai.LiveRealtimeInput) error { return nil }
func (fakeSession) Close() error                                    { return nil }

// rig: ears on a fake session; say sends the model's transcript of the open session.
func rig(t *testing.T) (*Ears, chan Heard, func(string), *[]string) {
	t.Helper()
	out := make(chan Heard, 64)
	var mu sync.Mutex
	var logged []string
	var texts chan<- earsText
	var gen int
	ready := make(chan struct{}, 1)
	e := &Ears{Settle: 200 * time.Millisecond, FinalWait: 1500 * time.Millisecond, MaxAge: time.Minute, Out: out,
		Log: func(k string, _ map[string]any) { mu.Lock(); logged = append(logged, k); mu.Unlock() }}
	e.dial = func(_ context.Context, g int, tx chan<- earsText) (earsSession, error) {
		texts, gen = tx, g
		ready <- struct{}{}
		return fakeSession{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.Start(ctx)
	first := true
	say := func(s string) {
		if first {
			<-ready
			first = false
		}
		texts <- earsText{gen: gen, text: s, interim: true}
		time.Sleep(30 * time.Millisecond)
	}
	return e, out, say, &logged
}

func final(t *testing.T, out chan Heard) Heard {
	t.Helper()
	for {
		select {
		case h := <-out:
			if h.Final {
				return h
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no final")
		}
	}
}

// A person pausing between sentences: the VAD ends an utterance at each pause and the next begins before the last
// one's final (as recorded on Pascal, 2026-12-05: five utterances of one story, only the last sentence reached her).
// Each continues the last: one final, the whole story. Both ways the transcriber writes: accumulating the session's
// text, and beginning each utterance anew. CONTROL: an utterance begun after the last one's final stands alone.
func TestSentencesAfterShortPausesReachHerWhole(t *testing.T) {
	for _, anew := range []bool{false, true} {
		e, out, say, logged := rig(t)
		acc := ""
		part := func(s string) {
			if anew {
				say(s)
			} else {
				acc += s
				say(acc)
			}
		}
		e.Begin(1)
		part("Listen to this little story.")
		e.End()
		time.Sleep(100 * time.Millisecond) // a pause between sentences, shorter than her wait for a final
		e.Begin(2)
		part("My friend went to the market.")
		e.End()
		time.Sleep(150 * time.Millisecond)
		e.Begin(3)
		part("What do you think she had for lunch?")
		e.End()
		h := final(t, out)
		if want := "Listen to this little story. My friend went to the market. What do you think she had for lunch?"; h.Seq != 3 || h.Text != want {
			t.Errorf("anew %v: heard %d %q", anew, h.Seq, h.Text)
		}
		n := 0
		for _, k := range *logged {
			if k == "ears_continued" {
				n++
			}
		}
		if n != 2 {
			t.Errorf("anew %v: continued %d times", anew, n)
		}
		e.Begin(4) // after the final: a new utterance
		part("Thank you.")
		e.End()
		if h := final(t, out); h.Seq != 4 || h.Text != "Thank you." {
			t.Errorf("CONTROL anew %v: the next one: %d %q", anew, h.Seq, h.Text)
		}
	}
}
