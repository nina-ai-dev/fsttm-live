package live

import (
	"context"
	"errors"
	"net"
	"net/http"

	"google.golang.org/genai"
)

// NoAnswer: why no answer came, by the error's type or the server's status, never by its words.
type NoAnswer string

const (
	NoAnswerDial     NoAnswer = "dial"     // the network's way to the model does not stand
	NoAnswerRefused  NoAnswer = "refused"  // the server will not: a key, a request
	NoAnswerBusy     NoAnswer = "busy"     // the server cannot now: a quota, a fault of its own
	NoAnswerTimeout  NoAnswer = "timeout"  // nothing came in time
	NoAnswerWordless NoAnswer = "wordless" // the model answered with nothing that can be said
	NoAnswerFailed   NoAnswer = "failed"   // any other failure
)

// ServerError: the server answered, and its status says no.
type ServerError struct {
	Status int
	Err    error
}

func (e *ServerError) Error() string { return e.Err.Error() }
func (e *ServerError) Unwrap() error { return e.Err }

// WhyNoAnswer: the reason that err is.
func WhyNoAnswer(err error) NoAnswer {
	status := 0
	var se *ServerError
	var ge genai.APIError
	switch {
	case dialFailed(err):
		return NoAnswerDial
	case errors.As(err, &se):
		status = se.Status
	case errors.As(err, &ge):
		status = ge.Code
	}
	var ne net.Error
	switch {
	case busyStatus(status):
		return NoAnswerBusy
	case status >= http.StatusBadRequest:
		return NoAnswerRefused
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		return NoAnswerTimeout
	}
	return NoAnswerFailed
}
