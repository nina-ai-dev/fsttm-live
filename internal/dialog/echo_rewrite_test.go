package dialog

import "testing"

// The emulator, 2026-12-19: her voice coming back under a sound of the person's (a hum) is written by the transcriber as
// a sentence like hers with words of its own in it, and those words cut her: the rest went to her as the person's turn
// and she answered her own reply. Each case: what was heard, and what she had said of that reply by then (her said
// events), as recorded.
func TestHerEchoRewrittenIsNoBargeIn(t *testing.T) {
	for _, c := range [][2]string{
		{"Still stuck on searches, but I can bring you the feeling of warm light and crisp air.",
			"I'm still stuck on searches, but I can paint a picture from my imagination for you. Warm light and crisp air, would you like me to do that?"},
		{"Really sorry, but my search is just not working. Can you try finding from a recipe",
			"I'm really sorry, but my searches just aren't working. We could try reading from a recipe if there's one around, or you could tell me what you know already?"},
		// "flower" for her "flour": the same sound (her reply's words here are reconstructed: that run did not keep them)
		{"A for things. Flower, water", "You need four things: flour, water, yeast and salt."},
	} {
		if n := Novel(c[0], c[1]); BargeIn(n) {
			t.Errorf("her echo %q read as a barge-in: novel %v", c[0], n)
		}
	}
}

// CONTROL: the person's own words over her still cut her: two new words, her tail then a request, a request half of
// whose words are hers, "stop" alone (also
// when she said "step", one letter off), and "stop" inside an echo of hers.
func TestThePersonOverHerEchoStillBargesIn(t *testing.T) {
	said := "I'm still stuck on searches, but I can paint a picture from my imagination for you. Warm light and crisp air, would you like me to do that?"
	for _, c := range [][2]string{
		{"What time is it?", said},
		{"Set a timer please.", said},
		{"Warm light and crisp air, now play some music", said},
		{"Set the warm light, play crisp music", said}, // half its words hers, out of a sentence of the person's
		{"Stop.", said},
		{"Stop.", "Take it one step at a time."},
		{"Still stuck on searches, but I can bring you the feeling of warm light, stop", said},
	} {
		if n := Novel(c[0], c[1]); !BargeIn(n) {
			t.Errorf("the person's %q lost: novel %v", c[0], n)
		}
	}
}

func TestSound(t *testing.T) {
	for _, c := range [][3]string{{"flower", "flour", "y"}, {"filler", "flour", "n"}, {"night", "knight", "y"}, {"what", "that", "n"}, {"phone", "fone", "y"}} {
		if got := slip(c[0], c[1]); got != (c[2] == "y") {
			t.Errorf("slip(%q, %q) = %v", c[0], c[1], got)
		}
	}
}

// A hum written as letters ("M M M M…", "hmmm") is no word of the person's (the emulator, 2026-12-19: fifteen "M"s
// over her cut her). CONTROL: a word with other letters ("ham", "mom") still is; and a real interrupter still cuts.
func TestAHumWrittenAsLettersIsNoWords(t *testing.T) {
	if BargeIn(Novel("M M M M M M M M M M M M M M M", "the leaves fall")) || BargeIn(Novel("Hmmm mmmm", "the leaves fall")) {
		t.Fatal("a hum as letters cut her")
	}
	if !BargeIn(Novel("ham mom", "the leaves fall")) {
		t.Fatal("CONTROL: two words with other letters did not cut")
	}
	if !BargeIn(Novel("M M stop", "the leaves fall")) {
		t.Fatal("CONTROL: stop among the hum did not cut")
	}
}
