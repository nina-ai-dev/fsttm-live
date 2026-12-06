package oww

import "testing"

// Another word swapped in (persona-plugin s-76e348cd): the detector, label and threshold now its, the hits of the word
// before let go.
func TestSwapListensForAnotherWord(t *testing.T) {
	a, b := &Detector{}, &Detector{}
	s := &Stream{d: a, label: "NINA", th: 0.3, in: make(chan []byte, 1)}
	s.hits = append(s.hits, s.last)
	s.Swap(b, "SOLENNE", 0.5)
	if s.d != b || s.label != "SOLENNE" || s.th != 0.5 || len(s.hits) != 0 {
		t.Fatalf("%+v", s)
	}
}
