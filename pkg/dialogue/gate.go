package dialogue

import (
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
)

// RoomGate is the host's gate on this machine's own microphone, for a device where something besides the person's
// switch decides when it may be recorded: the recorder runs only while the gate is open, and no frame read while it is
// shut, or before it opened, is heard. Never called: no gate. Called before Run for a microphone that starts shut. A
// remote microphone (RemoteMic, HomeMic) is not gated. Safe from any goroutine, and it does not wait for the recorder.
// Why she does not hear is the host's to say (Deaf).
func (n *Dialogue) RoomGate(open bool) {
	n.roomMu.Lock()
	defer n.roomMu.Unlock()
	s := n.room.Load()
	if open == (s&1 == 0) {
		return
	}
	next := (s>>1 + 1) << 1
	if !open {
		next |= 1
	}
	n.room.Store(next)
	if n.roomChange != nil {
		close(n.roomChange)
		n.roomChange = nil
	}
	if !open && n.roomCapture != nil {
		go n.roomCapture.StopShut() // its lock is held while a recorder starts
	}
}

func (n *Dialogue) roomShut() bool { return n.room.Load()&1 != 0 }

// gateCapture: the recording under the gate: its frames stamped with the opening they were read in (from 1).
func (n *Dialogue) gateCapture(c *audio.Capture) {
	c.Gate = func() (uint64, bool) { s := n.room.Load(); return s>>1 + 1, s&1 == 0 }
	n.roomMu.Lock()
	n.roomCapture = c
	n.roomMu.Unlock()
}

// staleFrame: a frame of the room's microphone read before the gate's last change, or while it is shut.
func (n *Dialogue) staleFrame(f audio.Frame) bool {
	s := n.room.Load()
	return f.Room != 0 && (s&1 != 0 || f.Room != s>>1+1)
}

// roomChanged is closed when the gate is no longer as s says.
func (n *Dialogue) roomChanged(s uint64) <-chan struct{} {
	n.roomMu.Lock()
	defer n.roomMu.Unlock()
	if n.roomChange == nil {
		n.roomChange = make(chan struct{})
	}
	ch := n.roomChange
	if n.room.Load() != s {
		close(ch)
		n.roomChange = nil
	}
	return ch
}

// endRoom: the gate has shut: the silence that ends a remote microphone's last utterance (endRemote), so that an
// utterance open then ends as a pause would end it, and nothing of before stays in the pre-roll or the listeners'
// windows; again where the endpointer's pre-roll and hang (held) are longer than one. Not while a remote microphone is
// what she hears.
func (n *Dialogue) endRoom(held time.Duration) {
	if n.remoteMic.Load() {
		return
	}
	for ; held > 0; held -= MicOffTail {
		n.endRemote()
	}
}
