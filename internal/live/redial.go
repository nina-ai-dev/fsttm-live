package live

import (
	"context"
	"sync"
	"time"
)

// While the last dial failed for the network, the mind tries again by itself: RedialFirst after the failure, then
// twice as long each time up to RedialMax, one try at a time, until a dial goes through or the mind is closed.
// PersonWait: how long the turn of a person waits for one try before they are told.
var (
	RedialFirst = 2 * time.Second
	RedialMax   = 30 * time.Second
	PersonWait  = 1500 * time.Millisecond
)

type byPersonKey struct{}

// WithByPerson marks a turn that a person who just spoke or typed started (set where the turn is made).
func WithByPerson(ctx context.Context) context.Context {
	return context.WithValue(ctx, byPersonKey{}, true)
}

func byPerson(ctx context.Context) bool { b, _ := ctx.Value(byPersonKey{}).(bool); return b }

// redial: the network's state as the last dial left it, and the tries while it is gone. try is one dial: nil means the
// server was reached.
type redial struct {
	mu     sync.Mutex
	off    error // the last dial's failure; nil: none since a dial went through
	cancel context.CancelFunc
	tried  chan struct{} // closed when the try under way, or the next, has ended
	kick   chan struct{} // a try now
}

func (r *redial) err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.off
}

// lost: a dial failed.
func (r *redial) lost(err error, try func(context.Context) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.off = err
	r.start(try)
}

// keep: the tries go on, if they are due (a Close ended them).
func (r *redial) keep(try func(context.Context) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.off != nil {
		r.start(try)
	}
}

// found: a dial went through.
func (r *redial) found() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.off = nil
	r.end()
}

// stop: no more tries (the mind's Close).
func (r *redial) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.end()
}

// await: a try now, waited for at most PersonWait; what the network is then.
func (r *redial) await(ctx context.Context, try func(context.Context) error) error {
	r.mu.Lock()
	if r.off == nil {
		r.mu.Unlock()
		return nil
	}
	r.start(try)
	tried := r.tried
	select {
	case r.kick <- struct{}{}:
	default:
	}
	r.mu.Unlock()
	select {
	case <-tried:
	case <-time.After(PersonWait):
	case <-ctx.Done():
	}
	return r.err()
}

// start: the loop, unless one runs. Called with r.mu held.
func (r *redial) start(try func(context.Context) error) {
	if r.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.tried, r.kick = cancel, make(chan struct{}), make(chan struct{}, 1)
	go r.run(ctx, try, r.kick, RedialFirst, RedialMax)
}

// end: the loop ends, and who waits for it goes on. Called with r.mu held.
func (r *redial) end() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
		close(r.tried)
	}
}

func (r *redial) run(ctx context.Context, try func(context.Context) error, kick <-chan struct{}, wait, most time.Duration) {
	for ; ; wait = min(2*wait, most) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-kick:
		}
		err := try(ctx)
		r.mu.Lock()
		if ctx.Err() != nil { // found or stopped meanwhile
			r.mu.Unlock()
			return
		}
		if err == nil {
			r.off = nil
			r.end()
			r.mu.Unlock()
			return
		}
		r.off = err
		close(r.tried)
		r.tried = make(chan struct{})
		r.mu.Unlock()
	}
}
