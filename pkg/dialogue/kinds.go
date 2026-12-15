package dialogue

import (
	"maps"
	"sync"

	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

// Kind is what the web plugin does with one kind of event the host logs (Log): Shown on its pages as it comes, Sticky
// (its last one given to a page loading now), Recent (the activity list), Convo (the conversation shown again).
type Kind = plugin.Kind

// kinds: the host's declared event kinds (DeclareKinds).
type kinds struct {
	mu sync.Mutex
	m  map[string]Kind
}

// DeclareKinds: the event kinds the host itself logs, and what the web plugin does with each, beside fsttm-live's own.
// Call it before the plugins start (plugin.Start): the web plugin reads them as it starts. A later call adds to them.
func (n *Dialogue) DeclareKinds(m map[string]Kind) {
	n.kinds.mu.Lock()
	defer n.kinds.mu.Unlock()
	if n.kinds.m == nil {
		n.kinds.m = map[string]Kind{}
	}
	maps.Copy(n.kinds.m, m)
}

// Kinds: the declared kinds (plugin.Kinds).
func (n *Dialogue) Kinds() map[string]Kind {
	n.kinds.mu.Lock()
	defer n.kinds.mu.Unlock()
	return maps.Clone(n.kinds.m)
}

// a Dialogue declares its host's kinds to the plugins it runs (the web plugin reads them through plugin.Kinds)
var _ plugin.Kinds = (*Dialogue)(nil)
