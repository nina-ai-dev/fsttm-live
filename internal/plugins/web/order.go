package web

import (
	"net/http"
	"strconv"
)

// Her events in order (IVX-API-04; api/panel/v1/panel.proto, Event.seq). Before, every stream had its own subscription
// to her events and her snapshots another: a screen that took the stream and then read her state or her conversation
// could not tell an event that was in the snapshot already from a later one. Now her panel numbers each event once, as
// it takes it into her facts and her conversation, under the one lock her snapshots are read under; a snapshot says
// the last number it has ("through"), and every stream is told the same events with the same numbers.
//
// run names this run of her panel: the numbers begin at 1 again after a restart, under another name.

// The two headers of /api/conversation and /api/recent, whose bodies are lists and stay so.
const (
	HeaderThrough = "X-Panel-Through"
	HeaderRun     = "X-Panel-Run"
)

// numbered is one of her events with its number.
type numbered struct {
	n  uint64
	ev map[string]any
}

// order: the last number given, and the streams. Under Web.mu.
type order struct {
	seq     uint64
	run     string
	streams map[chan numbered]bool
}

// number gives the next event its number. With Web.mu held.
func (w *Web) number() uint64 {
	w.seq++
	return w.seq
}

// tell gives an event to every stream. With Web.mu held. A stream that has not taken the 256 before it is ended: a
// screen then takes the stream again and reads her snapshots, where an event dropped in silence would be lost to it.
func (w *Web) tell(e numbered) {
	for c := range w.streams {
		select {
		case c <- e:
		default:
			delete(w.streams, c)
			close(c)
		}
	}
}

// listen: a stream of her events from now on, and its end.
func (w *Web) listen() (<-chan numbered, func()) {
	c := make(chan numbered, 256)
	w.mu.Lock()
	if w.streams == nil {
		w.streams = map[chan numbered]bool{}
	}
	w.streams[c] = true
	w.mu.Unlock()
	return c, func() {
		w.mu.Lock()
		if w.streams[c] {
			delete(w.streams, c)
			close(c)
		}
		w.mu.Unlock()
	}
}

// through writes the two headers of a snapshot that is a list. With Web.mu held, in the same hold as the list is read.
func (w *Web) through(h http.Header) {
	h.Set(HeaderThrough, strconv.FormatUint(w.seq, 10))
	h.Set(HeaderRun, w.run)
}
