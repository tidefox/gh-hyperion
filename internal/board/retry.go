package board

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Retry policy for one GraphQL request: a timeout, a dropped connection or a 5xx from GitHub
// is tried again after a growing wait, and only then does the call fail. Tests set RetryBase
// to something short.
var (
	// RetryBase is the wait before the first retry; each next wait is twice the last.
	RetryBase = 500 * time.Millisecond
	// RequestTimeout bounds one attempt, so one hung connection does not use up the whole
	// command's deadline; the retry gets a fresh one.
	RequestTimeout = 45 * time.Second
)

// maxAttempts is the number of tries a request gets, the first included.
const maxAttempts = 4

// statusError is a reply that was not 2xx.
type statusError struct {
	op   string
	code int
	text string
}

func (e *statusError) Error() string { return e.op + ": " + e.text }

// replayable says a request has the same effect when it is sent twice, so it may be sent
// again after an answer was lost. A write that makes something (a draft, a field, an item
// copy) is not on the list: it is repeated only when GitHub plainly refused it.
var replayable = map[string]bool{
	"Project": true, "Items": true, "Repo": true, "Position": true, "StatusUse": true,
	"SetField": true, "SetStatus": true, "SetItemField": true, "ClearField": true, "UpdateField": true,
	"UpdateDraft": true, "UpdateIssue": true, "RetitleDraft": true, "RetitleIssue": true,
}

// transient says err is a failure that a later try may not see: whether it is, for a request
// that may have reached GitHub, depends on whether the request can be repeated.
func transient(op string, err error) bool {
	var se *statusError
	if errors.As(err, &se) {
		switch se.code {
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			return true // refused before it ran
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout:
			return replayable[op]
		}
		return false
	}
	var ne net.Error
	var oe *net.OpError
	switch {
	case errors.As(err, &oe) && oe.Op == "dial":
		return true // never connected, so nothing ran
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &ne):
		return replayable[op]
	}
	return false
}

// do sends one GraphQL operation and decodes its data, trying again, after a wait that
// doubles, when the failure is transient. It stops at once when ctx is done.
func (g *GitHub) do(ctx context.Context, op, query string, vars map[string]any, out any) error {
	wait := RetryBase
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(ctx, RequestTimeout)
		err := g.send(actx, op, query, vars, out)
		cancel()
		if err == nil || ctx.Err() != nil || attempt >= maxAttempts || !transient(op, err) {
			if err != nil && attempt > 1 {
				err = fmt.Errorf("%w (after %d tries)", err, attempt)
			}
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}
