package config

import (
	"strings"
	"testing"
)

// Why a reading was cut is said in words her voice can take as they are, never as the engine's name for it (a host,
// 2026-12-14: "barge_in, surprises waiting" recorded as heard); a host's own words come first, the defaults after,
// and a reason nobody worded is still said in words. CONTROL: the text after it is untouched.
func TestACutReadingIsSaidInWordsNotTheEnginesNames(t *testing.T) {
	w := Words{}.Or(DefaultWords)
	for _, why := range []string{"barge_in", "reply", "sleep", "stop", "newer", "error: the connection closed", "unknown_reason"} {
		got := w.Cut(why)
		if strings.Contains(got, "("+why+")") || strings.Contains(got, "_") || strings.Contains(got, "{why}") || strings.Contains(got, "connection") {
			t.Fatalf("cut for %q: %q", why, got)
		}
	}
	if got := w.Cut("barge_in"); !strings.Contains(got, DefaultWords.CutWhy["barge_in"]) {
		t.Fatalf("the default words: %q", got)
	}
	own := Words{CutWhy: map[string]string{"barge_in": "someone talked"}}.Or(DefaultWords)
	if got := own.Cut("barge_in"); !strings.Contains(got, "someone talked") {
		t.Fatalf("a host's own words: %q", got)
	}
	if got := own.Cut("sleep"); !strings.Contains(got, DefaultWords.CutWhy["sleep"]) {
		t.Fatalf("a reason the host did not word: %q", got)
	}
}
