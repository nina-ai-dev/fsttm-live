package dialogue

import (
	"reflect"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// The person's language holds her transcriber (the Pixel, 2026-12-19: "Stop" over her written as Hindi "yes"): her
// settings' first, then the config's, then the device's own. CONTROL: no locale known, none (the transcriber detects).
func TestHerTranscriberIsHeldToThePersonsLanguage(t *testing.T) {
	cfg := &config.Config{}
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "ro_RO.UTF-8")
	if got := languages(config.Prefs{}, cfg); !reflect.DeepEqual(got, []string{"ro-RO"}) {
		t.Fatalf("the device's: %v", got)
	}
	cfg.Dialog.Languages = []string{"en_us", "fr"}
	if got := languages(config.Prefs{}, cfg); !reflect.DeepEqual(got, []string{"en-US", "fr"}) {
		t.Fatalf("the config's: %v", got)
	}
	if got := languages(config.Prefs{Language: "en-GB"}, cfg); !reflect.DeepEqual(got, []string{"en-GB"}) {
		t.Fatalf("her settings': %v", got)
	}
	cfg.Dialog.Languages = nil
	t.Setenv("LANG", "C.UTF-8")
	if got := languages(config.Prefs{}, cfg); got != nil {
		t.Fatalf("CONTROL: no locale, still %v", got)
	}
	for in, want := range map[string]string{"en_US.UTF-8": "en-US", "ro": "ro", "POSIX": "", "": "", "x": "", "de-de@euro": "de-DE"} {
		if got := bcp47(in); got != want {
			t.Fatalf("bcp47(%q) = %q, want %q", in, got, want)
		}
	}
}
