package oww

import (
	"testing"
	"time"
)

// Named tells an untaken detection of the last 1.5 s, and takes nothing.
func TestNamedIsAnUntakenRecentDetection(t *testing.T) {
	s := &Stream{label: "NINA"}
	if s.Named() {
		t.Error("named with no detection")
	}
	s.hits = []time.Time{time.Now().Add(-2 * time.Second)}
	if s.Named() {
		t.Error("named by one of 2 s ago")
	}
	s.hits = append(s.hits, time.Now().Add(-300*time.Millisecond))
	if !s.Named() || !s.Named() {
		t.Error("not named by one of 0.3 s ago, or it was taken by asking")
	}
	s.Begin()
	if hit := s.Feed(nil); hit != "NINA" {
		t.Errorf("the utterance does not get it: %q", hit)
	}
	if s.Named() {
		t.Error("named by one an utterance has taken")
	}
}
