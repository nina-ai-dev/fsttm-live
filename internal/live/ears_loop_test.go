package live

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

type fakeSession struct{}

func (fakeSession) SendRealtimeInput(genai.LiveRealtimeInput) error { return nil }
func (fakeSession) Close() error                                    { return nil }

// rig: ears on a fake session; say sends the model's interim transcript of the open session.
func rig(t *testing.T) (*Ears, chan Heard, func(string), *[]string) {
	e, out, say, _, logged := rigWhole(t)
	return e, out, say, logged
}

// rigWhole: rig, and whole sends the model's InputTranscription (not interim).
func rigWhole(t *testing.T) (*Ears, chan Heard, func(string), func(string), *[]string) {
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
	send := func(s string, interim bool) {
		if first {
			<-ready
			first = false
		}
		texts <- earsText{gen: gen, text: s, interim: interim}
		time.Sleep(30 * time.Millisecond)
	}
	return e, out, func(s string) { send(s, true) }, func(s string) { send(s, false) }, &logged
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
		if want := "Listen to this little story. My friend went to the market. What do you think she had for lunch?"; h.Seq != 3 || h.Text != want || h.First != 1 {
			t.Errorf("anew %v: heard %d %q, its words from %d on", anew, h.Seq, h.Text, h.First)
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
		if h := final(t, out); h.Seq != 4 || h.Text != "Thank you." || h.First != 0 {
			t.Errorf("CONTROL anew %v: the next one: %d %q", anew, h.Seq, h.Text)
		}
	}
}

// THE SAME WORDS TWICE REACH HER TWICE (the car's Pi, 2026-12-30: "Stop." over her, three takes in a row; the
// transcriber, beginning each utterance anew, wrote each "Stop." again, five letters each time, interim and whole,
// and each final was empty: the session's text was what it was at the utterance's start, so Cut found nothing after
// it, and she went on). Both ways the transcriber writes. CONTROLs: accumulating, the words after the session's text
// are the utterance's alone; an utterance with no text of its own is empty.
func TestTheSameWordsTwiceReachHerTwice(t *testing.T) {
	for _, anew := range []bool{true, false} {
		e, out, say, whole, _ := rigWhole(t)
		acc := ""
		part := func(s string) {
			if !anew {
				acc = strings.TrimSpace(acc + " " + s)
				s = acc
			}
			say(s)
			whole(s)
		}
		for seq := 1; seq <= 3; seq++ {
			e.Begin(seq)
			part("Stop.")
			e.End()
			if h := final(t, out); h.Seq != seq || h.Text != "Stop." {
				t.Fatalf("anew %v: take %d heard %d %q", anew, seq, h.Seq, h.Text)
			}
		}
		e.Begin(4)
		part("Thank you.")
		e.End()
		if h := final(t, out); h.Seq != 4 || h.Text != "Thank you." {
			t.Fatalf("CONTROL anew %v: after them: %d %q", anew, h.Seq, h.Text)
		}
		e.Begin(5) // nothing written in it
		e.End()
		if h := final(t, out); h.Seq != 5 || h.Text != "" {
			t.Fatalf("CONTROL anew %v: no text of its own: %d %q", anew, h.Seq, h.Text)
		}
	}
}

// THE LAST UTTERANCE'S LATE TRANSCRIPT IS NOT THE NEXT ONE'S WORDS (revisor, 2026-12-30: the transcriber writes late,
// ears_raw_late; one coming after the next Begin, the same words, would make a cough or her echo the person's last
// request again): an utterance heard from interim words only, its whole transcript after the next one began. Then
// nothing said: empty; the same words really said again: them, once.
func TestALateTranscriptIsTheLastUtterances(t *testing.T) {
	e, out, say, whole, _ := rigWhole(t)
	e.Begin(1)
	say("Turn on the radio.") // interim only: its final from them
	e.End()
	if h := final(t, out); h.Seq != 1 || h.Text != "Turn on the radio." {
		t.Fatalf("the first: %d %q", h.Seq, h.Text)
	}
	e.Begin(2)
	whole("Turn on the radio.") // the first one's, late
	e.End()
	if h := final(t, out); h.Seq != 2 || h.Text != "" {
		t.Fatalf("a cough after a late transcript: %d %q, want nothing", h.Seq, h.Text)
	}
	e.Begin(3)
	say("Stop.")
	e.End()
	if h := final(t, out); h.Seq != 3 || h.Text != "Stop." {
		t.Fatalf("CONTROL, then words: %d %q", h.Seq, h.Text)
	}
	e.Begin(4)
	whole("Stop.") // the third one's, late
	say("Stop.")   // and said again
	whole("Stop.")
	e.End()
	if h := final(t, out); h.Seq != 4 || h.Text != "Stop." {
		t.Fatalf("said again after a late transcript: %d %q", h.Seq, h.Text)
	}
}
