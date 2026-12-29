package dialogue

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// Her turn is given up after dialog.reply_timeout; without it after 10 s, as before it could be set (a local model of
// the SITL stand answers a 12k-token prompt in 9.3 s warm, and a second call could not come at all). The text mind's
// reasoning effort is read beside it, empty unless named.
func TestTheReplyTimeoutIsTheConfigsOrTenSeconds(t *testing.T) {
	load := func(y string) *config.Config {
		p := filepath.Join(t.TempDir(), "d.yaml")
		if err := os.WriteFile(p, []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
		c, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load("prefs:\n  mic: false\n")
	if got := replyTimeout(c.Dialog.ReplyTimeout); got != 10*time.Second || c.Models.MindEffort != "" {
		t.Fatalf("the default: %v, effort %q", got, c.Models.MindEffort)
	}
	c = load("dialog:\n  reply_timeout: 60s\nmodels:\n  mind_effort: low\n")
	if got := replyTimeout(c.Dialog.ReplyTimeout); got != time.Minute || c.Models.MindEffort != "low" {
		t.Fatalf("the stand's: %v, effort %q", got, c.Models.MindEffort)
	}
}
