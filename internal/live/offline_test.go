package live

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/genai"
)

// A dial that failed: the next turn fails at once, and once the network is back its try in the background goes through.
func TestTheTextMindComesBackByItsOwnTry(t *testing.T) {
	was := DialWait
	DialWait = 100 * time.Millisecond
	defer func() { DialWait = was }()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	m := &TextMind{URL: srv.URL, Model: "local", Out: make(chan MindEvent, 16), unreached: true, dial: blackHole}
	began := time.Now()
	if _, err := m.Turn(context.Background(), "x"); !dialFailed(err) || time.Since(began) > 50*time.Millisecond {
		t.Fatalf("%v after %v", err, time.Since(began))
	}
	time.Sleep(200 * time.Millisecond)
	m.mu.Lock()
	m.dial = nil
	m.mu.Unlock()
	_, _ = m.Turn(context.Background(), "x") // tries it
	for end := time.Now().Add(2 * time.Second); !m.Connected(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not connected again")
		}
	}
}

// The Live voice the same: offline after a dial that failed, the turn does not wait for the next.
func TestTheLiveVoiceThatIsOffFailsAtOnce(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	v := &Voice{Log: func(string, map[string]any) {}, ConnectWait: time.Minute,
		Open: func(context.Context) (*genai.Client, error) {
			<-release // the try in the background, still out
			return nil, gone()
		}}
	v.offline = gone()
	began := time.Now()
	if _, err := v.Turn(context.Background(), "x"); !dialFailed(err) || time.Since(began) > 200*time.Millisecond {
		t.Fatalf("%v after %v", err, time.Since(began))
	}
}

func gone() error { return &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route")} }
