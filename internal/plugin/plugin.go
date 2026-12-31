// Package plugin is how the world reaches Nina: the web panel, a Raspberry Pi's buttons and
// lights, anything else. A plugin is instantiated from its block of the config (plugins.NAME,
// enabled or not); several run together (set her up on the panel, drive her with the buttons).
// Each sees the same Host: the preferences (changed by any plugin, saved in the config), the
// status, the event stream and the actions.
package plugin

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// Status is the dialog's state, as a plugin shows it.
type Status struct {
	Floor    string `json:"floor"`    // FSTTM: FREEu, FREEs, USER, SYSTEM, BOTHs, BOTHu
	Awake    bool   `json:"awake"`    // attention
	Hearing  bool   `json:"hearing"`  // an utterance is open
	Replying bool   `json:"replying"` // a turn is out to the voice
	Speaking bool   `json:"speaking"` // her sound is playing
	Mind     bool   `json:"mind"`     // the voice session is connected
	Pending  int    `json:"pending"`  // NOTEs waiting for the floor
	// Heeding: she attends: awake, or her name just heard (before she is awake). What plays with its sound stays
	// down while it holds (the user, 2026-11-30: "when the wake word is detected the music/video should go down and
	// keep down while Nina is awake").
	Heeding bool `json:"heeding"`
	// Ears: what hears her name while she sleeps: "local" (the wake word, on this device), "cloud" (the room's sound
	// goes to Google's transcription to catch it: the wake word off), "" (no microphone on). Her asleep screen says
	// which (the maintainer, 2026-12-05: the cloud listening while she sleeps was never shown).
	Ears string `json:"ears,omitempty"`
	// Aside: another window of hers is in front (dialogue "aside"): she hears nothing of this machine and says nothing
	// aloud here; her preferences unchanged
	Aside bool `json:"aside,omitempty"`
	// Unreachable: her mind could not be reached when it was last tried, in her words for it (the host's, from what
	// it knows: no key yet; else her own sentence); "" when nothing failed, and again once her voice's session is
	// open. While it stands nobody can speak with her: a screen says so in place of its invitation to speak, and
	// shows her microphone and voice as off whatever the preferences are (a person met "say her name" on a machine
	// with no key and asked what was broken: 2026-12-24).
	Unreachable string `json:"unreachable,omitempty"`
	// UnreachableWhy: why, as a word a screen can act on (say "no internet", not "no key yet"): "key" (none placed
	// yet, as the host knows), "network" (no answer from the network before a connection stood: its name not found,
	// its address not dialled, a timeout while dialling); "" for anything else (a key refused, a quota, a certificate
	// not yet valid on a wrong clock) and while nothing failed. Over with Unreachable. A screen reads a word it does
	// not know as "".
	UnreachableWhy string `json:"unreachable_why,omitempty"`
	// Dictating: what is heard is text for a field of a screen, not a word to her (the action "dictate"; the events
	// "dictated" and "dictation"). A screen shows its microphone as the field's while it stands.
	Dictating bool `json:"dictating,omitempty"`
	// HeardNone: nobody hears: a field that holds a secret is before the person ("dictate none"). Nothing heard leaves
	// the microphone; a screen says why she does not hear.
	HeardNone bool `json:"heard_none,omitempty"`
	// Deaf: why she does not hear though her microphone is switched on, in the host's words (a device where something
	// else decides who may hear its microphone: taken for a call, muted there, not granted); "" when she hears, when
	// it is switched off, and on every host that says nothing of it (the dialogue's Deaf).
	Deaf string `json:"deaf,omitempty"`
}

// Actions a plugin may ask for (Do):
//
//	talk         wake her, or stop her if she is speaking (a button's press)
//	wake, sleep  attention; sleep closes her voice session
//	stop         cut what she is saying
//	mic, voice   toggle (arg "on"/"off" sets)
//	type TEXT    the person's words, typed
//	note "LEVEL TEXT", say TEXT
type Host interface {
	Prefs() config.Prefs
	SetPrefs(func(*config.Prefs)) (config.Prefs, error)
	Status() Status
	Subscribe() (<-chan map[string]any, func())
	Do(action, arg string) error
	Choices() map[string][]string // the values each preference may take
	Log(kind string, fields map[string]any)
}

type Plugin interface {
	Run(ctx context.Context, h Host) error
}

// Paneled: a host that asks the panel inside its own process. The web plugin gives such a host its routes as it starts:
// the handlers a page reaches over HTTP, without the checks of a wire (the caller's address, a token, a guest's
// grant): the host is no caller from outside.
type Paneled interface{ SetPanel(http.Handler) }

// Factory makes a plugin from the config; enabled false: not configured to run.
type Factory func(c *config.Config) (p Plugin, enabled bool, err error)

var registry = map[string]Factory{}

func Register(name string, f Factory) { registry[name] = f }

func Names() []string {
	var n []string
	for k := range registry {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// Start runs every enabled plugin; a plugin's error is logged, not fatal to the others.
func Start(ctx context.Context, c *config.Config, h Host) error {
	_, err := StartWatched(ctx, c, h)
	return err
}

// Ended: a plugin that stopped while its context still ran (Err: why; nil, it returned without one).
type Ended struct {
	Name string
	Err  error
}

// StartWatched is Start, and tells the program of each plugin that ends while ctx still runs (logged as before, and
// sent on the channel, which is never closed): a program whose plugin is its only door (a car's core: her panel on
// gRPC alone) ends with it instead of running on unreachable.
func StartWatched(ctx context.Context, c *config.Config, h Host) (<-chan Ended, error) {
	for name := range c.Plugins {
		if _, ok := registry[name]; !ok {
			return nil, fmt.Errorf("plugins.%s: no such plugin (have %v)", name, Names())
		}
	}
	ended := make(chan Ended, len(registry))
	for _, name := range Names() {
		p, on, err := registry[name](c)
		if err != nil {
			return nil, err
		}
		if !on {
			continue
		}
		h.Log("plugin", map[string]any{"name": name})
		go func(name string, p Plugin) {
			err := p.Run(ctx, h)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				h.Log("plugin_error", map[string]any{"name": name, "err": err.Error()})
			}
			ended <- Ended{Name: name, Err: err}
		}(name, p)
	}
	return ended, nil
}

// Kind is what the web plugin does with an event of one kind: Shown, streamed to its pages (/api/events); Sticky, its
// last one kept for a page loading now (/api/state); Recent, in the activity list (/api/recent); Convo, in the
// conversation a screen shows again (/api/conversation).
type Kind struct {
	Shown, Sticky, Recent, Convo bool
}

// Kinds is a Host that declares its own event kinds (pkg/dialogue DeclareKinds): the web plugin treats them beside
// fsttm-live's own. A host that is not one has fsttm-live's alone.
type Kinds interface {
	Kinds() map[string]Kind
}
