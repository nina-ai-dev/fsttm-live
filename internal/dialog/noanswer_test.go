package dialog

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/nina-ai-dev/fsttm-live/internal/live"
)

// One owner of "no answer": the reason by the error's type or the server's status, the host asked once.
func TestTheHostIsAskedOnceByTheReason(t *testing.T) {
	for want, err := range map[live.NoAnswer]error{
		live.NoAnswerDial:    &net.OpError{Op: "dial", Err: errors.New("unreachable")},
		live.NoAnswerRefused: &live.ServerError{Status: 401, Err: errors.New("key")},
		live.NoAnswerBusy:    &live.ServerError{Status: 429, Err: errors.New("quota")},
		live.NoAnswerTimeout: context.DeadlineExceeded,
		live.NoAnswerFailed:  errors.New("anything"),
	} {
		for _, path := range []string{"not sent", "failed"} {
			var asked []live.NoAnswer
			r := newRig(t, Config{NoAnswer: func(why live.NoAnswer, _ bool, _ error) (string, bool) {
				asked = append(asked, why)
				return "Words of the host's.", true
			}})
			if path == "not sent" {
				r.mind.err = err
				r.e.onTyped("How warm is it?")
			} else {
				r.e.onTyped("How warm is it?")
				r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindFailed, Err: err})
				r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindDone})
			}
			if len(asked) != 1 || asked[0] != want || len(r.dones) != 1 || r.dones[0] != "Words of the host's." {
				t.Errorf("%s %s: asked %v, replies %q", want, path, asked, r.dones)
			}
		}
	}
}

// A voice session that breaks with nothing of hers said is answered as a text mind's failure is.
func TestABrokenSessionWithNothingSaidIsAnswered(t *testing.T) {
	r := newRig(t, Config{})
	r.e.onTyped("How warm is it?")
	r.e.onMind(live.MindEvent{Turn: r.e.turnID, Kind: live.MindClosed, Text: "gone", Err: errors.New("gone")})
	if len(r.dones) != 1 || r.dones[0] != UnreachableWords {
		t.Fatalf("replies %q", r.dones)
	}
}
