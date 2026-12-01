package live

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/genai"
)

// The key is read for each session: none, or an empty file, is an error each time (and never a key from the
// environment), and one saved later is used with no restart.
func TestTheKeyIsReadForEachSession(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "from-the-environment")
	t.Setenv("GEMINI_API_KEY", "from-the-environment")
	f := filepath.Join(t.TempDir(), "key")
	n := 0
	open := func(ctx context.Context) (*genai.Client, error) { n++; return NewClient(ctx, f) }
	logged := 0
	v := &Voice{Open: open, Model: "m", Log: func(string, map[string]any) { logged++ }}
	if err := v.Connect(context.Background()); err == nil || !os.IsNotExist(err) {
		t.Errorf("no key: %v", err)
	}
	os.WriteFile(f, []byte(" \n"), 0o600)
	if err := v.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("an empty key: %v", err)
	}
	e := &Ears{Open: open, Model: "m", Log: func(string, map[string]any) {}}
	if _, err := e.connect(context.Background(), 1, nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("the ears, an empty key: %v", err)
	}
	if n != 3 {
		t.Errorf("the key was read %d times, want 3", n)
	}
	os.WriteFile(f, []byte("saved-later\n"), 0o600)
	c, err := client(context.Background(), nil, open)
	if err != nil || c == nil || c.ClientConfig().APIKey != "saved-later" {
		t.Errorf("a key saved later: %v", err)
	}
}

// A warm-up with no key fails as a connection does: told, and the next turn may try again.
func TestAWarmUpWithNoKeyFailsAndEnds(t *testing.T) {
	v := &Voice{Open: func(ctx context.Context) (*genai.Client, error) { return NewClient(ctx, "/nowhere/key") }, Model: "m",
		handle: "an old one", Log: func(string, map[string]any) {}}
	if _, err := v.Turn(context.Background(), "hello"); err == nil || !os.IsNotExist(err) {
		t.Errorf("a turn: %v", err)
	}
	if v.warming != nil || v.sess != nil {
		t.Error("still warming, or a session")
	}
}
