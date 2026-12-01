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

// Late gives an ended utterance's detection once, with the highest score since it began.
func TestLateIsTakenOnce(t *testing.T) {
	s := &Stream{label: "NINA"}
	s.Begin()
	s.End()
	if hit, _ := s.Late(); hit != "" {
		t.Errorf("a detection out of nothing: %q", hit)
	}
	s.hits, s.peak = []time.Time{time.Now()}, 0.75
	if hit, peak := s.Late(); hit != "NINA" || peak != 0.75 {
		t.Errorf("%q %v", hit, peak)
	}
	if hit, _ := s.Late(); hit != "" || s.Named() {
		t.Errorf("taken twice: %q", hit)
	}
}
