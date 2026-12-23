package ghapp

import (
	"io"
	"net/http"
	"time"
)

// retryBase is the wait before a read's first retry; the next wait is twice the last. Tests
// set it to something short.
var retryBase = 500 * time.Millisecond

// maxAttempts is the number of tries a read gets, the first included.
const maxAttempts = 3

// send sends req and reads up to limit bytes of the answer's body, which it closes. With
// stream set, the body of a 2xx answer is instead left unread and open for the caller.
//
// A GET answered by 429 or a 5xx, or one whose connection fails before the answer is read, is
// tried again after a wait that doubles. Any other method is sent once: a write whose answer
// was lost may already have happened. It stops at once when the request's context is done,
// and what it returns is always the last try's.
func (c *Client) send(req *http.Request, limit int64, stream bool) (*http.Response, []byte, error) {
	ctx := req.Context()
	wait := retryBase
	for attempt := 1; ; attempt++ {
		resp, data, err := c.try(req, limit, stream)
		if req.Method != http.MethodGet || attempt >= maxAttempts || ctx.Err() != nil || !transient(resp, err) {
			return resp, data, err
		}
		select {
		case <-ctx.Done():
			return resp, data, err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// try is one attempt of send.
func (c *Client) try(req *http.Request, limit int64, stream bool) (*http.Response, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if stream && resp.StatusCode/100 == 2 {
		return resp, nil, nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp, data, err
}

// transient says a later try of a read may not see this failure.
func transient(resp *http.Response, err error) bool {
	return err != nil || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode/100 == 5
}
