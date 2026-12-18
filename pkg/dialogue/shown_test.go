package dialogue

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/evlog"
)

// A screen that drew her reply says so ("shown"): the reply was delivered on the person's channel, by the screen, as
// her voice's playing it is (the engine's "delivered"). CONTROL: no words, nothing delivered.
func TestAShownReplyIsDeliveredByTheScreen(t *testing.T) {
	var out bytes.Buffer
	n := &Dialogue{Ev: evlog.New(&out)}
	if err := n.Do("shown", "  Did you mean Kit Ora or Kit Orr? "); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, `"ev":"delivered"`) || !strings.Contains(s, `"by":"screen"`) ||
		!strings.Contains(s, `"said":"Did you mean Kit Ora or Kit Orr?"`) {
		t.Errorf("logged: %s", s)
	}
	out.Reset()
	if err := n.Do("shown", " "); err == nil || out.Len() != 0 {
		t.Errorf("CONTROL: no words: %v %q", err, out.String())
	}
}
