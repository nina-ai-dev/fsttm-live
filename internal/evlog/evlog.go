// Package evlog writes the runtime's events as JSON lines: one object per event, with its
// kind ("ev") and its time in ms since the start ("t"). Plugins subscribe to the same stream.
package evlog

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"sync"
	"time"
)

type Log struct {
	mu   sync.Mutex
	t0   time.Time
	out  []io.Writer
	subs map[chan map[string]any]bool
	// Quiet kinds go to subscribers only (the ears' interim text: the panel's, not the file's)
	Quiet map[string]bool
	// Private fields, of an event of any kind, are in no line and go to no ordinary subscriber (her panel, and through
	// it her screens, is one): only to SubscribePrivate's. Set before the first event.
	Private map[string]bool
	private map[chan map[string]any]bool
}

func New(out ...io.Writer) *Log {
	return &Log{t0: time.Now(), out: out, subs: map[chan map[string]any]bool{}, Quiet: map[string]bool{},
		Private: map[string]bool{}, private: map[chan map[string]any]bool{}}
}

// Ev logs one event; f may be nil. Safe from any goroutine; a nil *Log logs nothing.
func (l *Log) Ev(kind string, f map[string]any) {
	if l == nil {
		return
	}
	m := map[string]any{"ev": kind, "t": time.Since(l.t0).Milliseconds()}
	var private map[string]any
	for k, v := range f {
		if l.Private[k] {
			if private == nil {
				private = map[string]any{}
			}
			private[k] = v
			continue
		}
		m[k] = v
	}
	whole := m
	if private != nil {
		whole = maps.Clone(m)
		maps.Copy(whole, private)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.Quiet[kind] {
		b, _ := json.Marshal(m)
		for _, w := range l.out {
			fmt.Fprintln(w, string(b))
		}
	}
	for c := range l.subs {
		e := m
		if l.private[c] {
			e = whole
		}
		select {
		case c <- e:
		default: // a slow subscriber loses events rather than stalling the dialog
		}
	}
}

// Subscribe returns the event stream and its cancel.
func (l *Log) Subscribe() (<-chan map[string]any, func()) { return l.subscribe(false) }

// SubscribePrivate is Subscribe with the private fields too (Private). Whoever takes it writes them nowhere.
func (l *Log) SubscribePrivate() (<-chan map[string]any, func()) { return l.subscribe(true) }

func (l *Log) subscribe(private bool) (<-chan map[string]any, func()) {
	c := make(chan map[string]any, 256)
	l.mu.Lock()
	l.subs[c] = true
	if private {
		l.private[c] = true
	}
	l.mu.Unlock()
	return c, func() {
		l.mu.Lock()
		if l.subs[c] {
			delete(l.subs, c)
			delete(l.private, c)
			close(c)
		}
		l.mu.Unlock()
	}
}
