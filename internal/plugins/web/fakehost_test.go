package web

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

// fakeHost: her core as the web plugin sees it, for a test that runs the whole plugin: her prefs, a status, the actions
// done, an event broadcast to every subscriber (the plugin subscribes once for its facts, and once per event stream).
type fakeHost struct {
	mu    sync.Mutex
	prefs config.Prefs
	done  [][2]string
	subs  []chan map[string]any
	logs  []map[string]any
	logCh chan map[string]any
	web   *Web // the panel run on it (runWeb): its streams are counted with the subscribers
	floor string
	kinds map[string]plugin.Kind // the kinds this host declares (Kinds); nil: none
	panel http.Handler           // the routes the panel gave this host (plugin.Paneled)
}

// SetPanel: the panel's routes, for a call inside the process (plugin.Paneled).
func (h *fakeHost) SetPanel(p http.Handler) { h.mu.Lock(); h.panel = p; h.mu.Unlock() }

// Kinds: the host's declared kinds (plugin.Kinds).
func (h *fakeHost) Kinds() map[string]plugin.Kind { return h.kinds }

func newFakeHost() *fakeHost {
	return &fakeHost{prefs: config.Prefs{Mic: true, Voice: true}, logCh: make(chan map[string]any, 64)}
}

func (h *fakeHost) Prefs() config.Prefs { h.mu.Lock(); defer h.mu.Unlock(); return h.prefs }
func (h *fakeHost) SetPrefs(f func(*config.Prefs)) (config.Prefs, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(&h.prefs)
	return h.prefs, nil
}
func (h *fakeHost) Status() plugin.Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.floor != "" {
		return plugin.Status{Floor: h.floor, Awake: true, Mind: true}
	}
	return plugin.Status{Floor: "FREEs", Awake: true, Mind: true}
}

// takeFloor: her status changes (told on her streams at their next look, 250 ms).
func (h *fakeHost) takeFloor(who string) { h.mu.Lock(); h.floor = who; h.mu.Unlock() }
func (h *fakeHost) Subscribe() (<-chan map[string]any, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := make(chan map[string]any, 64)
	h.subs = append(h.subs, c)
	return c, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, s := range h.subs {
			if s == c {
				h.subs = append(h.subs[:i], h.subs[i+1:]...)
				return
			}
		}
	}
}
func (h *fakeHost) Do(action, arg string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.done = append(h.done, [2]string{action, arg})
	return nil
}
func (h *fakeHost) Choices() map[string][]string {
	return map[string][]string{"local": {"", "paradee"}}
}
func (h *fakeHost) Log(kind string, f map[string]any) {
	e := map[string]any{"kind": kind}
	for k, v := range f {
		e[k] = v
	}
	h.mu.Lock()
	h.logs = append(h.logs, e)
	ev := map[string]any{"ev": kind} // to every subscriber too, as her core's event log does (evlog.Ev)
	for k, v := range f {
		ev[k] = v
	}
	for _, s := range h.subs {
		select {
		case s <- ev:
		default:
		}
	}
	h.mu.Unlock()
	h.logCh <- e
}

// emit: an event of hers, to every subscriber.
func (h *fakeHost) emit(e map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.subs {
		s <- e
	}
}

// subscribers: who is told an event emitted now: her panel's own subscription (it numbers her events and keeps her
// facts), and each stream her panel tells them on to (order.go; before, each stream subscribed to the host itself).
func (h *fakeHost) subscribers() int {
	h.mu.Lock()
	n, w := len(h.subs), h.web
	h.mu.Unlock()
	if w != nil {
		w.mu.Lock()
		n += len(w.streams)
		w.mu.Unlock()
	}
	return n
}

// logged: the first log line of kind with key, waited for.
func (h *fakeHost) logged(t *testing.T, kind, key string) map[string]any {
	t.Helper()
	h.mu.Lock()
	for _, e := range h.logs {
		if e["kind"] == kind && e[key] != nil {
			h.mu.Unlock()
			return e
		}
	}
	h.mu.Unlock()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-h.logCh:
			if e["kind"] == kind && e[key] != nil {
				return e
			}
		case <-deadline:
			t.Fatalf("no %s log with %s", kind, key)
		}
	}
}

// runWeb: the web plugin running on h until the test ends.
func runWeb(t *testing.T, w *Web, h *fakeHost) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.mu.Lock()
	h.web = w
	h.mu.Unlock()
	go func() { defer close(done); _ = w.Run(ctx, h) }()
	t.Cleanup(func() { cancel(); <-done })
}
