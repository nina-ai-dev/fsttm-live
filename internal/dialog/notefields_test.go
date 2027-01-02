package dialog

import (
	"fmt"
	"testing"
)

// A note's turn says what it is in fields: no one looks for it in the words, in any language.
func TestANotesTurnCarriesItsFields(t *testing.T) {
	r := newRig(t, Config{})
	var turn map[string]any
	log := r.e.Log
	r.e.Log = func(ev string, f map[string]any) {
		if ev == "turn" {
			turn = f
		}
		log(ev, f)
	}
	r.e.onNote(Note{Level: Important, Text: "Dein Tee ist fertig.", Key: "tea"})
	r.e.onNote(Note{Level: Urgent, Text: "Ușa este deschisă.", Ask: true, Key: "door"})
	r.e.tryNote()
	got := fmt.Sprintln(turn["note"], turn["level"], turn["kind"], turn["keys"])
	if got != "true urgent ask [tea door]\n" {
		t.Fatalf("%s", got)
	}
	if len(r.mind.turns) != 1 || r.mind.turns[0] != "NOTE (urgent): Dein Tee ist fertig.\nUșa este deschisă." {
		t.Fatalf("her mind got %q", r.mind.turns)
	}
}
