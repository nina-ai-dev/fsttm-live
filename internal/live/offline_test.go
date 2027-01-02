package live

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genai"
)

func gone() error { return &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route")} }

// quickRedial: the tries after first, for one test.
func quickRedial(t *testing.T, first time.Duration) {
	was := RedialFirst
	RedialFirst = first
	t.Cleanup(func() { RedialFirst = was })
}

// outageMind is a mind on a network that down takes away.
type outageMind interface {
	Turn(context.Context, string) (int, error)
	Connected() bool
	Close()
}

func minds(t *testing.T, down *atomic.Bool) map[string]outageMind {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	t.Cleanup(srv.Close)
	srv.Config.SetKeepAlivesEnabled(false)
	text := &TextMind{URL: srv.URL, Model: "local", Out: make(chan MindEvent, 64),
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if down.Load() {
				return nil, gone()
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	voice := &Voice{Log: func(string, map[string]any) {}, ConnectWait: time.Second, Out: make(chan MindEvent, 64),
		Dial: func(context.Context, *genai.LiveConnectConfig) (VoiceSession, error) {
			if down.Load() {
				return nil, gone()
			}
			return &testVoiceSession{}, nil
		}}
	return map[string]outageMind{"text": text, "live": voice}
}

// idle waits for a text mind's turns to end: one still out would start the tries again after the test's Close, beside
// the next test's settings.
func idle(m outageMind) {
	text, ok := m.(*TextMind)
	for ok {
		text.mu.Lock()
		ok = len(text.activity) > 0
		text.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
}

// outage: the network goes, and a note's turn finds it gone.
func outage(t *testing.T, m outageMind, down *atomic.Bool) {
	t.Helper()
	down.Store(true)
	id, err := m.Turn(context.Background(), "NOTE")
	if err == nil { // the text mind learns it from its request
		for i := 0; m.Connected(); i++ {
			if i > 100 {
				t.Fatal("never found gone", id)
			}
			time.Sleep(5 * time.Millisecond)
		}
		idle(m)
	}
}

// Gone, a note fails, back, a typed line: it is answered at once, long before the next try of its own.
func TestAPersonsTurnAfterTheOutageTriesAndGoesThrough(t *testing.T) {
	quickRedial(t, time.Minute)
	for _, kind := range []string{"text", "live"} {
		down := &atomic.Bool{}
		m := minds(t, down)[kind]
		outage(t, m, down)
		down.Store(false)
		if _, err := m.Turn(WithByPerson(context.Background()), "How warm is it?"); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		idle(m)
		m.Close()
	}
}

// Gone for good: a person is told within 2 s, a turn of her own at once.
func TestAPersonsTurnInAnOutageFailsWithin2s(t *testing.T) {
	quickRedial(t, time.Minute)
	for _, kind := range []string{"text", "live"} {
		down := &atomic.Bool{}
		m := minds(t, down)[kind]
		outage(t, m, down)
		began := time.Now()
		_, err := m.Turn(context.Background(), "NOTE")
		if !dialFailed(err) || time.Since(began) > 50*time.Millisecond {
			t.Errorf("%s, her own: %v after %v", kind, err, time.Since(began))
		}
		began = time.Now()
		_, err = m.Turn(WithByPerson(context.Background()), "How warm is it?")
		if !dialFailed(err) || time.Since(began) > 2*time.Second {
			t.Errorf("%s: %v after %v", kind, err, time.Since(began))
		}
		m.Close()
	}
}

// Gone, nobody speaks, back: her own try finds it.
func TestTheNetworkIsFoundAgainWithNobodySpeaking(t *testing.T) {
	quickRedial(t, 20*time.Millisecond)
	for _, kind := range []string{"text", "live"} {
		down := &atomic.Bool{}
		m := minds(t, down)[kind]
		outage(t, m, down)
		time.Sleep(100 * time.Millisecond) // tries that fail
		if m.Connected() {
			t.Fatalf("%s: connected with the network gone", kind)
		}
		down.Store(false)
		for end := time.Now().Add(2 * time.Second); !m.Connected(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: not connected again", kind)
			}
		}
		m.Close()
	}
}
