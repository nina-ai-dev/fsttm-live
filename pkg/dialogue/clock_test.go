package dialogue

import (
	"testing"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// SetClock is the day her turns carry; CONTROL: nil gives the machine's back.
func TestSetClockIsTheDayHerTurnsCarry(t *testing.T) {
	at := time.Date(2027, 3, 8, 9, 0, 0, 0, time.Local)
	SetClock(func() time.Time { return at })
	t.Cleanup(func() { SetClock(nil) })
	if got := live.Clock(); !got.Equal(at) {
		t.Fatalf("her turns' clock: %v", got)
	}
	SetClock(nil)
	if got := live.Clock(); time.Since(got).Abs() > time.Minute {
		t.Fatalf("CONTROL: nil, not the machine's clock: %v", got)
	}
}
