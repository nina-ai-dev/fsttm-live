package dialogue

import (
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

// The dialogue registers no plugin itself: a program embedding it carries only the plugins it imports (pkg/plugins/web,
// pkg/plugins/gpio). A car's core, gRPC only, must not get her panel's pages and a board's lines by importing the
// dialogue. (CONTROL: the blank imports back in pkg/dialogue make this fail with [gpio web].)
func TestTheDialogueRegistersNoPlugin(t *testing.T) {
	if n := plugin.Names(); len(n) != 0 {
		t.Fatalf("pkg/dialogue registered plugins %v: a program registers its own (pkg/plugins/...)", n)
	}
}
