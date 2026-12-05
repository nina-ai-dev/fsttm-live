package mobile

import (
	"context"
	"errors"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/pkg/dialogue"
)

// PROTOTYPE (s-5621d2ba; the maintainer, 2026-12-05: her own pages only). The persona in its setup mode: the app opens
// its setup's guide at once (no start page before it, whatever key is missing); its next start (a restart with its
// keys) is whole: her panel. CONTROL: without a setup page set, her panel as before. Start serves no page.
func TestHerOwnPagesOnly(t *testing.T) {
	mu.Lock()
	panelURL, setupURL, setupMode = "http://127.0.0.1:8770/nina/shell.html", "", false
	mu.Unlock()
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("whole: %q", p)
	}
	SetupMode(true)
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("CONTROL: no setup page: %q", p)
	}
	SetSetupPanel("http://127.0.0.1:8770/nina/setup.html")
	if p := Panel(); p != "http://127.0.0.1:8770/nina/setup.html" {
		t.Fatalf("her setup: %q", p)
	}
	mu.Lock()
	persona = func(context.Context, string) (*dialogue.Dialogue, error) { return nil, errors.New("a test's") }
	mu.Unlock()
	if u, err := Start(t.TempDir(), "UTC", nil); err != nil || u != "" {
		t.Fatalf("Start: %q %v (no page of its own)", u, err)
	}
	if p := Panel(); p != "http://127.0.0.1:8770/nina/shell.html" {
		t.Fatalf("restarted: %q", p)
	}
	Stop()
}
