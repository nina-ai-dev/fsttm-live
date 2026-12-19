package live

import (
	"strings"
	"testing"
	"time"
)

// Her turns carry the host's day (Clock: a harness's simulated one), not the machine's. CONTROL: her timing clock
// (Now) set elsewhere does not move it.
func TestHerTurnsCarryTheHostsDay(t *testing.T) {
	at := time.Date(2027, 3, 8, 9, 0, 0, 0, time.Local)
	Clock = func() time.Time { return at }
	Now = func() time.Time { return at.AddDate(0, 0, 40) }
	t.Cleanup(func() { Clock, Now = time.Now, time.Now })
	if got := nowLine(); !strings.Contains(got, "Monday, 8 March 2027, 09:00:00") {
		t.Fatalf("her turn's NOW: %q", got)
	}
}
