package dialogue

import (
	"strings"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// A text mind on this machine's Ollama (the SITL on a local model, 2026-12-05): its OpenAI-compatible endpoint, no key, a
// model whose own name has a colon. CONTROLS: OpenRouter keeps its key file; a Live model is no text mind.
func TestATextMindOnOllama(t *testing.T) {
	t.Setenv("OLLAMA_BASE_URL", "")
	c := &config.Config{}
	c.Models.Mind = "ollama:gpt-oss:20b,gemma4:e4b"
	url, key, models, ok := textMind(c)
	if !ok || url != "http://127.0.0.1:11434/v1/chat/completions" || key != "" || len(models) != 2 || models[0] != "gpt-oss:20b" {
		t.Fatalf("%q %q %q %v", url, key, models, ok)
	}
	t.Setenv("OLLAMA_BASE_URL", "http://10.0.0.5:11434/v1/")
	if url, _, _, _ := textMind(c); url != "http://10.0.0.5:11434/v1/chat/completions" {
		t.Errorf("another Ollama: %q", url)
	}
	c.Models.Mind = "openrouter:deepseek/deepseek-v4.1-flash"
	if _, key, _, ok := textMind(c); !ok || !strings.HasSuffix(key, "openrouter.env") {
		t.Errorf("CONTROL: OpenRouter's key: %q", key)
	}
	c.Models.Mind = "gemini-3.1-flash-live-preview"
	if _, _, _, ok := textMind(c); ok {
		t.Error("CONTROL: a Live model taken for a text mind")
	}
}
