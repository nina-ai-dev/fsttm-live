package dialog

import (
	"strings"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// Dictation: a mode of the dialogue in which what is heard is text for whoever asked (a field on a screen), and not a
// word to the voice. The hearing is the same: the same microphone, the same transcriber, its interim and final texts;
// only where the words go differs. While it is on, an utterance's words are told as the event "dictated" {seq, text,
// final} and go nowhere else: not to the mind, not to the conversation, and the name that wakes the voice is a word
// like any other.
//
// Whose an utterance is, is read ONCE, when its voice begins, and kept to its end (a sentence belongs whole to
// whoever owned the hearing when it began):
//   - begun while dictation is on: the field's. If dictation goes off before its end, the rest is dropped: no further
//     interim, no final, and never a turn of the voice's.
//   - begun while dictation is off: the voice's, as always; dictation turned on in its middle does not take it, and
//     starts with the next utterance.
//   - begun while the voice itself is speaking: her own sound until words say otherwise; with dictation on it is
//     dropped whole, so her speech is never written into a field.
//
// It goes off when asked, and by itself after DictationSilence with nothing final heard (counted from its start or
// from the last final words, not while an utterance is open).
//
// The hearing has a third owner: NOBODY (a field that holds a secret is before the person). An utterance begun then
// is dropped whole and its sound goes nowhere: not to the transcriber, which is a model too, and not to the spotter.
// It has no silence limit; it ends when asked, or by itself NobodyHold after it was last asked for: whoever asked
// repeats it while it must hold, so that a screen that is gone cannot leave the voice deaf.

// Hearer: whose the hearing is.
type Hearer int

const (
	HearHer    Hearer = iota // the voice's, as always
	HearField                // a field's: dictation
	HearNobody               // nobody's: nothing heard leaves the microphone
)

func (h Hearer) String() string { return [...]string{"her", "field", "nobody"}[h] }

// what an utterance begun under another owner than the voice is
const (
	dictField   = iota + 1 // the field's: its words are told
	dictOwn                // begun while the voice spoke: her own sound, dropped
	dictDone               // the field's, its final told
	dictDropped            // the field's, dictation ended before its end: nothing more of it
	dictNobody             // nobody's: its sound is sent nowhere
)

// defaultDictationSilence: how long dictation stays on with nothing final heard.
const defaultDictationSilence = 8 * time.Second

// NobodyHold: how long the hearing stays nobody's after it was last asked for.
const NobodyHold = 15 * time.Second

// Dictating: dictation is on. Hearer: whose the hearing is now.
func (e *Engine) Dictating() bool { return e.hearer == HearField }
func (e *Engine) Hearer() Hearer  { return e.hearer }

// Hear gives the hearing to h (why: who or what did it: "asked", "silence", "gone", a host's own word). The same owner
// again tells nothing; nobody, asked again, holds for NobodyHold from now.
func (e *Engine) Hear(h Hearer, why string) {
	if h == HearNobody {
		e.nobodyUntil = time.Now().Add(NobodyHold)
	}
	if h == e.hearer {
		return
	}
	if e.hearer == HearField { // what is being said now, or said and not yet written: dropped
		for seq, s := range e.dict {
			if s == dictField {
				e.dict[seq] = dictDropped
				if h == HearNobody && seq == e.seq && e.open { // and the rest of its sound goes nowhere
					e.dict[seq] = dictNobody
					e.ears.End()
				}
			}
		}
	}
	e.hearer = h
	if h == HearField {
		e.dictAt = time.Now()
		e.dictSaid = e.dictAt
	}
	e.Log("dictation", map[string]any{"on": h == HearField, "to": h.String(), "why": why})
}

// Dictate turns dictation on, or gives the hearing back to the voice.
func (e *Engine) Dictate(on bool, why string) {
	switch {
	case on:
		e.Hear(HearField, why)
	case e.hearer == HearField:
		e.Hear(HearHer, why)
	}
}

// hearingBegins: an utterance's voice begins (seq): its owner is read now. 0: the voice's, as always.
func (e *Engine) hearingBegins(seq int) int {
	delete(e.dict, seq-20)
	switch {
	case e.hearer == HearNobody:
		e.dict[seq] = dictNobody
	case e.hearer == HearField && e.replying:
		e.dict[seq] = dictOwn
	case e.hearer == HearField:
		e.dict[seq] = dictField
	}
	return e.dict[seq]
}

// heardDictated: the transcriber's text of an utterance begun under dictation. True: it was one, and is dealt with.
func (e *Engine) heardDictated(h live.Heard) bool {
	s, ok := e.dict[h.Seq]
	if !ok {
		return false
	}
	if !h.Final {
		if s == dictField && strings.TrimSpace(h.Text) != "" {
			e.Log("dictated", map[string]any{"seq": h.Seq, "text": h.Text, "final": false})
		}
		return true
	}
	if h.Seq == e.duckSeq { // her voice stopped for a sound over it: no words of the person's for her, she goes on
		e.unduck(h.Seq, "dictation")
	}
	delete(e.tent, h.Seq)
	delete(e.outlast, h.Seq)
	switch s {
	case dictField:
		e.dict[h.Seq] = dictDone
		if strings.TrimSpace(h.Text) != "" {
			e.dictAt = time.Now()
			e.dictSaid = e.dictAt
			e.Log("dictated", map[string]any{"seq": h.Seq, "text": h.Text, "final": true})
		} else if !e.fieldAwaitsWords() { // a sound with no words in it was not the person speaking: the silence
			e.dictAt = e.dictSaid // counts from where it did before that sound (K5), or a noisy place never ends it
		}
	case dictDropped, dictNobody: // dictNobody: one that was the field's until nobody heard; its words are in no event
		e.Log("dictation_dropped", map[string]any{"seq": h.Seq})
		e.dict[h.Seq] = dictDone
	case dictOwn:
		e.Log("dictation_own_voice", map[string]any{"seq": h.Seq})
		e.dict[h.Seq] = dictDone
	}
	return true
}

// fieldAwaitsWords: an utterance begun for the field has its words still to come (or its voice still going).
func (e *Engine) fieldAwaitsWords() bool {
	for _, s := range e.dict {
		if s == dictField {
			return true
		}
	}
	return false
}

// dictationTick: dictation off by itself after the silence (counted from the key, the last final words or the end of
// the person's last voice for the field: onVad); nobody's hearing back to the voice when nobody asks any more.
func (e *Engine) dictationTick() {
	switch e.hearer {
	case HearField:
		d := e.cfg.DictationSilence
		if d <= 0 {
			d = defaultDictationSilence
		}
		if !e.open && time.Since(e.dictAt) > d {
			e.Hear(HearHer, "silence")
		}
	case HearNobody:
		if time.Now().After(e.nobodyUntil) {
			e.Hear(HearHer, "gone")
		}
	}
}
