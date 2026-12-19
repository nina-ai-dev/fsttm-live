package dialogue

import (
	"reflect"
	"testing"
)

// Her wake word's detector scores her name first, then the stop words (wakeDetector); the stop set's words are the
// stop words, then her name when it is one of them (loadStops): each score reaches its own word. CONTROLs: without her
// name among the stop words it is left out; scores short of the words are none.
func TestTheWakeWordsScoresReachTheirStopWords(t *testing.T) {
	got := stopOrder([]float32{0.9, 0.2, 0.7}, 2, true) // nina, stop, wait
	if want := []float32{0.2, 0.7, 0.9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("with her name: %v, want %v (stop, wait, nina)", got, want)
	}
	if got, want := stopOrder([]float32{0.9, 0.2, 0.7}, 2, false), []float32{0.2, 0.7}; !reflect.DeepEqual(got, want) {
		t.Fatalf("CONTROL, her name not a stop word: %v, want %v", got, want)
	}
	if got := stopOrder([]float32{0.9}, 2, true); got != nil {
		t.Fatalf("CONTROL, too few scores: %v", got)
	}
}
