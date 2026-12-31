package audio

import "testing"

// The FSTTM listens while she speaks (N09-1071, section 3.1: while she claims the floor the state is SYSTEM, BOTHs or
// BOTHu, told apart by whether the person is heard claiming it). Her endpointer's evidence of a voice over hers comes
// from what her microphone gives: a host that gives her silence while she speaks (a microphone shut by times) gives
// none, whatever the person says, and the overlap of the paper never begins. CONTROL: the same person heard is a
// barge after 8 of 15 voiced frames.
func TestPaperBargeInNeedsHerToHearTheVoice(t *testing.T) {
	person, shut := frameAt(370), make([]byte, 640) // ≈ -39 dBFS; the silence a shut microphone gives
	var heard barge
	got := false
	for i := 0; i < 15; i++ {
		got = heard.level(true, person).Voice >= -52 || got
	}
	if !got {
		t.Fatal("CONTROL: the person over her, heard, is no barge")
	}
	var silenced barge
	for i := 0; i < 100; i++ {
		if silenced.level(true, shut).Voice >= -52 {
			t.Fatal("a silenced microphone gave a barge")
		}
	}
}
