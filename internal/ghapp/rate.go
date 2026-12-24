package ghapp

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Rate is GitHub's hourly limit as the headers of one answer give it: how many points or
// requests there are, how many are left, and when they are renewed. It is the zero value when
// the answer had no such headers. Every token of one App installation shares it.
type Rate struct {
	Limit, Remaining int
	Reset            time.Time
}

// RateLimitError is GitHub refusing a request for its rate, the hourly limit or a secondary
// one. Asking again before it says to can get the App banned.
type RateLimitError struct {
	RetryAfter time.Duration // from the retry-after header, 0 without one
	Reset      time.Time     // when the hourly limit is renewed, if it is used up, else zero
	Err        error
}

func (e *RateLimitError) Error() string { return e.Err.Error() }
func (e *RateLimitError) Unwrap() error { return e.Err }

// GraphQLRate is GraphQL for a caller that paces itself: it also returns the limit's state, and
// a refusal for the rate is a *RateLimitError. GitHub answers one with 403 or 429, or, for
// GraphQL, with 200 and an error message.
func (c *Client) GraphQLRate(ctx context.Context, query string, vars map[string]any, out any) (Rate, error) {
	h, err := c.graphQL(ctx, query, vars, out)
	rate, known := rateOf(h)
	if err == nil {
		return rate, nil
	}
	spent := known && rate.Remaining == 0
	after, _ := strconv.Atoi(h.Get("Retry-After"))
	refused := strings.Contains(strings.ToLower(err.Error()), "rate limit")
	var status *StatusError
	if errors.As(err, &status) {
		refused = status.Code == http.StatusTooManyRequests || status.Code == http.StatusForbidden && (refused || spent || after > 0)
	}
	if !refused {
		return rate, err
	}
	e := &RateLimitError{RetryAfter: time.Duration(max(after, 0)) * time.Second, Err: err}
	if spent {
		e.Reset = rate.Reset
	}
	return rate, e
}

func rateOf(h http.Header) (r Rate, known bool) {
	limit, err1 := strconv.Atoi(h.Get("X-RateLimit-Limit"))
	left, err2 := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	if err1 != nil || err2 != nil {
		return Rate{}, false
	}
	r = Rate{Limit: limit, Remaining: left}
	if at, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		r.Reset = time.Unix(at, 0).UTC()
	}
	return r, true
}
