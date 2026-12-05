package dialogue

import (
	"sync"

	"github.com/nina-ai-dev/fsttm-live/internal/dialog"
)

// Husher stops a sound of the house while the person and Nina talk (the maintainer, 2026-12-05, build 61: "when her
// name is detected, ALL sound output from any source STOPS"; afterwards "continue playing" resumes it, only if needed).
//
// Hush: her name was heard, or, awake, an utterance meant for her opened: what plays now is paused, and remembered.
// Continue: the exchange is over (she went to sleep, or the floor has been free 2 s after her reply), or the person
// asked ("continue", "continue playing", "play again", "resume", the engine's own command): only what was paused at
// Hush resumes, and only if nothing stopped or changed it since (the person said "stop the radio": not restarted).
// Both idempotent. Her own voice and her narrator are never hushed.
type Husher interface {
	Hush()
	Continue()
}

// hushers: each registered one, called in its own goroutine, in order, with recover; the engine never waits.
type hushers struct {
	mu  sync.Mutex
	all []chan bool
	log func(string, map[string]any)
}

// OnHush registers a husher (several allowed). The engine's hush and continue events (hush {why}, continue {why}) go
// to it; they are on her screens' event stream too.
func (n *Dialogue) OnHush(h Husher) {
	n.hush.mu.Lock()
	defer n.hush.mu.Unlock()
	ch := make(chan bool, 64)
	n.hush.all = append(n.hush.all, ch)
	go func() {
		for on := range ch {
			func() {
				defer func() {
					if r := recover(); r != nil && n.hush.log != nil {
						n.hush.log("hush_error", map[string]any{"err": r, "hush": on})
					}
				}()
				if on {
					h.Hush()
				} else {
					h.Continue()
				}
			}()
		}
	}()
}

// fan: the engine's hush (on) or continue to every husher, without blocking (a husher 64 behind: this one dropped).
func (n *Dialogue) fan(on bool, why string) {
	n.hush.mu.Lock()
	defer n.hush.mu.Unlock()
	for _, ch := range n.hush.all {
		select {
		case ch <- on:
		default:
			if n.hush.log != nil {
				n.hush.log("hush_dropped", map[string]any{"hush": on, "why": why})
			}
		}
	}
}

// wireHush: the engine's hush to the hushers.
func (n *Dialogue) wireHush(e *dialog.Engine, log func(string, map[string]any)) {
	n.hush.log = log
	e.SetHush(n.fan)
}

// Resume is a Husher for one player (a radio, a media player): it pauses what plays at Hush and, at Continue, plays
// that again only when it is still the same and still paused (stopped or changed meanwhile: left as it is).
type Resume struct {
	Now   func() (what string, playing bool) // what the player holds ("" none) and whether it plays
	Pause func()
	Play  func(what string)

	mu   sync.Mutex
	held string
}

func (r *Resume) Hush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held != "" {
		return
	}
	if what, playing := r.Now(); playing && what != "" {
		r.Pause()
		r.held = what
	}
}

func (r *Resume) Continue() {
	r.mu.Lock()
	defer r.mu.Unlock()
	held := r.held
	r.held = ""
	if held == "" {
		return
	}
	if what, playing := r.Now(); what == held && !playing {
		r.Play(held)
	}
}
