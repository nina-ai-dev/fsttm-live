package dialogue

import (
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// A text mind's endpoint: its provider's own, or models.mind_url (any OpenAI-compatible server: a local model, a test's
// fake); openai names no endpoint of its own, so without mind_url it is no text mind (a Live model, as before).
func TestATextMindsEndpoint(t *testing.T) {
	for _, c := range []struct {
		mind, url, key, wantURL, wantKey string
		ok                               bool
	}{
		{"openrouter:m1", "", "", "https://openrouter.ai/api/v1/chat/completions", "~/.config/nina/openrouter.env", true},
		{"openrouter:m1", "http://127.0.0.1:9/v1/chat/completions", "", "http://127.0.0.1:9/v1/chat/completions", "~/.config/nina/openrouter.env", true},
		{"openai:local", "http://127.0.0.1:9/v1/chat/completions", "", "http://127.0.0.1:9/v1/chat/completions", "", true},
		{"openai:local", "http://127.0.0.1:9/v1/chat/completions", "k.env", "http://127.0.0.1:9/v1/chat/completions", "k.env", true},
		{"openai:local", "", "", "", "", false}, // CONTROL: no endpoint, no text mind
		{"gemini-live-2.5", "http://127.0.0.1:9/x", "", "", "", false},
	} {
		cfg := &config.Config{}
		cfg.Models.Mind, cfg.Models.MindURL, cfg.Models.MindKey = c.mind, c.url, c.key
		url, key, models, ok := textMind(cfg)
		if ok != c.ok || url != c.wantURL || key != c.wantKey || (ok && len(models) != 1) {
			t.Errorf("%s url=%q key=%q: got %q %q %v %v", c.mind, c.url, c.key, url, key, models, ok)
		}
	}
}
