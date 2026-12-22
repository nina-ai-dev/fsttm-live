package plugin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"gopkg.in/yaml.v3"
)

type host struct{ logged chan string }

func (h *host) Prefs() config.Prefs                                { return config.Prefs{} }
func (h *host) SetPrefs(func(*config.Prefs)) (config.Prefs, error) { return config.Prefs{}, nil }
func (h *host) Status() Status                                     { return Status{} }
func (h *host) Subscribe() (<-chan map[string]any, func()) {
	return make(chan map[string]any), func() {}
}
func (h *host) Do(action, arg string) error            { return nil }
func (h *host) Choices() map[string][]string           { return nil }
func (h *host) Log(kind string, fields map[string]any) { h.logged <- kind }

type runs func(ctx context.Context) error

func (r runs) Run(ctx context.Context, h Host) error { return r(ctx) }

func enabled(t *testing.T, names ...string) *config.Config {
	c := &config.Config{Plugins: map[string]yaml.Node{}}
	for _, n := range names {
		var node yaml.Node
		if err := node.Encode(map[string]any{"enabled": true}); err != nil {
			t.Fatal(err)
		}
		c.Plugins[n] = node
	}
	return c
}

func register(name string, r runs) {
	Register(name, func(c *config.Config) (Plugin, bool, error) {
		on, err := c.Plugin(name, &struct{}{})
		return r, on, err
	})
}

// A plugin that ends while its context runs is told to the program (with its error, logged as before); one that runs
// until the context ends is not; nor is anything once the context has ended.
func TestAPluginThatEndsIsTold(t *testing.T) {
	register("t-fails", func(ctx context.Context) error { return errors.New("cannot listen") })
	register("t-returns", func(ctx context.Context) error { return nil })
	register("t-runs", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	defer func() { delete(registry, "t-fails"); delete(registry, "t-returns"); delete(registry, "t-runs") }()
	h := &host{logged: make(chan string, 16)}
	ctx, cancel := context.WithCancel(context.Background())
	ended, err := StartWatched(ctx, enabled(t, "t-fails", "t-returns", "t-runs"), h)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]error{}
	for len(got) < 2 {
		select {
		case e := <-ended:
			got[e.Name] = e.Err
		case <-time.After(5 * time.Second):
			t.Fatalf("told only %v", got)
		}
	}
	if got["t-fails"] == nil || got["t-fails"].Error() != "cannot listen" {
		t.Errorf("t-fails: %v", got["t-fails"])
	}
	if e, ok := got["t-returns"]; !ok || e != nil {
		t.Errorf("t-returns: %v %v", e, ok)
	}
	cancel()
	select {
	case e := <-ended: // CONTROL: the plugin that ran until the end is not told as ended
		t.Fatalf("told %v after the context ended", e)
	case <-time.After(200 * time.Millisecond):
	}
}
