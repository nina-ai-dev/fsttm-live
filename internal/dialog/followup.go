package dialog

import (
	"fmt"
	"strings"
)

// A REPLY'S RECORD AND WHAT FOLLOWS IT. What happened in a reply is one record; what follows a reply that left the
// person with nothing is chosen from it in one place (next). The lines for her mind that go with its next turn have one
// writer (tell), which adds and never overwrites.

// replyRecord: what happened in one reply. beginReply starts it; heard, said, note and whole are filled at its end.
type replyRecord struct {
	calls, quiet int   // its tool calls, and those whose result owed the person nothing (live.Quiet)
	gaveUp       bool  // no answer came (timeout, stall, failure): nothing follows
	wordless     bool  // her mind had nothing that can be said (live.MindWordless)
	failed       error // why her mind failed (live.MindFailed); nil: it did not
	note         bool  // a note's turn
	said         string
	heard        bool // her voice played something of it
	whole        bool // her mind ended it itself
}

type followUp int

const (
	followNothing       followUp = iota
	followSayAgain               // words and no sound: her mind says them again
	followWhatBecame             // a tool called and nothing said: she says what became of it
	followSilentByRight          // every call quiet and nothing said: her mind is told so with its next turn
)

// floorNow: what of the moment a follow-up depends on.
type floorNow struct {
	canResay bool // her replies are her mind's own sound
	nudged   bool // this reply is a follow-up: no second one
	free     bool // the person is not speaking and she is awake
}

func (r replyRecord) next(now floorNow) followUp {
	switch {
	case r.note:
		return followNothing
	case r.said != "" && !r.heard && r.whole && now.canResay && !now.nudged && now.free:
		return followSayAgain
	case r.gaveUp || r.calls == 0 || r.said != "":
		return followNothing
	case r.quiet == r.calls:
		return followSilentByRight
	case !r.heard && !now.nudged && now.free:
		return followWhatBecame
	}
	return followNothing
}

// tell adds a line for her mind to its next turn.
func (e *Engine) tell(line string) {
	if !strings.Contains(e.cutNote, line) {
		e.cutNote += line
	}
}

// follow does what follows the reply that r records. True: she has taken the floor to say it again.
func (e *Engine) follow(r replyRecord) bool {
	switch r.next(floorNow{canResay: e.cfg.Spoken && !e.cfg.Silent && !e.cfg.LocalVoice, nudged: e.nudged, free: !e.open && e.Attn.Awake()}) {
	case followSayAgain:
		// words and no sound (the user's test, 2026-12-01: "Yes?" was shown and not heard; the mind's usage had no
		// reply tokens): once, the mind says it again, in its own voice and language. Its tools are done already
		e.Log("silent_reply", nil)
		e.tell(fmt.Sprintf("(Your last reply had no sound, and the person did not hear it. Say it again aloud, in the same words: %q. Use no tool for it.)\n", r.said))
		e.nudgeNext = true
		e.send("", false)
		return true
	case followSilentByRight:
		// its empty reply is no example to follow, and nothing is asked of it now
		e.mind.Context(e.cfg.Words.ToolQuiet)
	case followWhatBecame:
		// (pero, 2026-11-26: the model closed its turn after the screen tool's result, silent): once, she says what she did
		e.Log("silent_after_tool", nil)
		e.tell(e.cfg.Words.ToolSilent)
		e.nudgeNext = true
		e.send("", false)
	}
	return false
}
