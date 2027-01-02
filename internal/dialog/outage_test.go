package dialog

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
	"google.golang.org/genai"
)

// Her reachability is a state the host shows. She says it only as the answer to a person who just spoke or typed.

func gone() error { return &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route")} }

const sorryNet = "No mind here."

func outageRig(t *testing.T) (*rig, *fakeTTS) {
	tts := &fakeTTS{}
	r := newRig(t, Config{Fallback: tts, Unreachable: func(error) string { return sorryNet }})
	r.mind.err = gone()
	return r, tts
}

func (r *rig) tryNotes(n int) {
	for range n {
		r.e.noteRetryAt = time.Time{}
		r.e.tryNote()
	}
}

func TestANoteInAnOutageMakesNoSoundAndStays(t *testing.T) {
	r, tts := outageRig(t)
	for _, text := range []string{"The tea timer is up.", "Your agenda.", "The door is open."} {
		r.e.onNote(Note{Level: Urgent, Text: text})
		r.tryNotes(1)
	}
	r.tryNotes(2)
	if len(tts.said) != 0 || len(r.chunks) != 0 || r.spk.written != 0 || len(r.e.pending) != 3 || r.e.replying {
		t.Fatalf("spoken %q, shown %q, pending %v", tts.said, r.chunks, r.e.pending)
	}
}

func TestATypedLineInAnOutageGetsTheWordsOnce(t *testing.T) {
	r, tts := outageRig(t)
	r.e.onTyped("How warm is it?")
	r.e.onSpkDone(true)
	if len(tts.said) != 1 || tts.said[0] != sorryNet {
		t.Fatalf("spoken %q", tts.said)
	}
}

// A turn of her own (the follow-up of a silent tool call) that cannot be sent, or whose mind fails, says nothing.
func TestAFollowUpOfHerOwnSaysNothingInAnOutage(t *testing.T) {
	for _, sent := range []bool{false, true} {
		r, tts := outageRig(t)
		r.mind.err = nil
		r.e.onTyped("Open my window.")
		id := r.e.turnID
		r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindTool, Text: "cabin_open"})
		if !sent {
			r.mind.err = gone()
		}
		r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
		if sent {
			id = r.e.turnID
			r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindFailed, Err: gone()})
			r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
		}
		if !r.has("silent_after_tool") || len(tts.said) != 0 || r.e.replying {
			t.Fatalf("sent %v: spoken %q, events %v", sent, tts.said, r.evs)
		}
	}
}

// The outage cuts a person's turn: the words at most once, and none after her reply began.
func TestAReplyCutByTheOutage(t *testing.T) {
	for _, began := range []bool{false, true} {
		r, tts := outageRig(t)
		r.mind.err = nil
		r.e.onTyped("Tell me about the road.")
		id := r.e.turnID
		if began {
			r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindSaid, Text: "The road"})
		}
		r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindFailed, Err: gone()})
		r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
		want := 1
		if began {
			want = 0
		}
		if len(tts.said) != want {
			t.Fatalf("began %v: spoken %q", began, tts.said)
		}
	}
}

func TestAfterTheOutageTheNoteIsDeliveredOnce(t *testing.T) {
	r, tts := outageRig(t)
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.tryNotes(2)
	r.mind.err = nil
	r.tryNotes(1)
	id := r.e.turnID
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindAudio, PCM: make([]byte, 480)})
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
	r.e.onSpkDone(true)
	r.tryNotes(2)
	if len(r.mind.turns) != 1 || len(r.e.pending) != 0 || len(r.e.notesInTurn) != 0 || len(tts.said) != 0 {
		t.Fatalf("turns %q, pending %v, spoken %q", r.mind.turns, r.e.pending, tts.said)
	}
}

// The text mind after a dial that failed: the next turn fails at once, and the server is tried in the background.
func TestATextMindThatIsOffFailsAtOnceAndComesBack(t *testing.T) {
	was := live.DialWait
	live.DialWait = 300 * time.Millisecond
	defer func() { live.DialWait = was }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	url := srv.URL
	srv.Close() // the network gone: a dial is refused
	r := newRig(t, Config{Silent: true, Unreachable: func(error) string { return sorryNet }})
	m := &live.TextMind{URL: url, Model: "local", Out: r.e.MindEv}
	defer m.Close()
	r.e.mind = m
	r.e.onTyped("one")
	r.answered(t)
	began := time.Now()
	_, err := m.Turn(context.Background(), "two")
	if err == nil || time.Since(began) > 100*time.Millisecond || m.Connected() {
		t.Fatalf("err %v after %v", err, time.Since(began))
	}
	if len(r.chunks) != 1 || r.chunks[0] != sorryNet {
		t.Fatalf("shown %q", r.chunks)
	}
}

// Gone, a note fails, nobody speaks, back: the mind's own try finds it, and the note is delivered once.
func TestTheNoteGoesOutAfterTheMindFoundTheNetwork(t *testing.T) {
	was := live.RedialFirst
	live.RedialFirst = 20 * time.Millisecond
	defer func() { live.RedialFirst = was }()
	var down atomic.Bool
	down.Store(true)
	r := newRig(t, Config{Silent: true, Spoken: true, Unreachable: func(error) string { return sorryNet }})
	m := &live.Voice{Log: func(string, map[string]any) {}, ConnectWait: time.Second, Out: r.e.MindEv,
		Dial: func(context.Context, *genai.LiveConnectConfig) (live.VoiceSession, error) {
			if down.Load() {
				return nil, gone()
			}
			return &quietSession{}, nil
		}}
	defer m.Close()
	r.e.mind = m
	r.e.onNote(Note{Level: Urgent, Text: "The tea timer is up."})
	r.tryNotes(2)
	down.Store(false)
	for end := time.Now().Add(2 * time.Second); !m.Connected(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not connected again")
		}
	}
	r.tryNotes(1)
	id := r.e.turnID
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindSaid, Text: "The tea timer is up."})
	r.e.onMind(live.MindEvent{Turn: id, Kind: live.MindDone})
	r.tryNotes(2)
	if len(r.e.pending) != 0 || len(r.e.notesInTurn) != 0 || len(r.chunks) != 1 || r.chunks[0] != "The tea timer is up." {
		t.Fatalf("pending %v, shown %q", r.e.pending, r.chunks)
	}
}

// quietSession: a Live session that takes what is sent and gives nothing.
type quietSession struct{ closed chan struct{} }

func (s *quietSession) SendClientContent(genai.LiveClientContentInput) error { return nil }
func (s *quietSession) SendToolResponse(genai.LiveToolResponseInput) error   { return nil }
func (s *quietSession) Close() error                                         { return nil }
func (s *quietSession) Receive() (*genai.LiveServerMessage, error)           { select {} }
