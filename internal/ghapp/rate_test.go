package ghapp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGraphQLRateReadsTheLimitAndItsRefusals(t *testing.T) {
	const reset = 1798200000
	at := time.Unix(reset, 0).UTC()
	for name, c := range map[string]struct {
		header  map[string]string
		code    int
		body    string
		refused bool
		after   time.Duration
		reset   time.Time
		failed  bool
	}{
		"an answer":            {map[string]string{"X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "4000", "X-RateLimit-Reset": "1798200000"}, 200, `{"data": {}}`, false, 0, time.Time{}, false},
		"used up, 200":         {map[string]string{"X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1798200000"}, 200, `{"errors": [{"message": "API rate limit exceeded"}]}`, true, 0, at, true},
		"used up, 403":         {map[string]string{"X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1798200000"}, 403, `{"message": "no"}`, true, 0, at, true},
		"secondary, told when": {map[string]string{"Retry-After": "90"}, 403, `{"message": "slow down"}`, true, 90 * time.Second, time.Time{}, true},
		"secondary, not told":  {nil, 403, `{"message": "You have exceeded a secondary rate limit"}`, true, 0, time.Time{}, true},
		"429":                  {map[string]string{"Retry-After": "5"}, 429, `{}`, true, 5 * time.Second, time.Time{}, true},
		"not permitted":        {map[string]string{"X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "4000"}, 403, `{"message": "Resource not accessible by integration"}`, false, 0, time.Time{}, true},
		"another error":        {nil, 200, `{"errors": [{"message": "Could not resolve"}]}`, false, 0, time.Time{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked++
				for k, v := range c.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(c.code)
				w.Write([]byte(c.body))
			}))
			defer srv.Close()
			rate, err := NewClient(srv.URL, "tok", nil).GraphQLRate(context.Background(), "query { x }", nil, nil)
			var e *RateLimitError
			if refused := errors.As(err, &e); refused != c.refused || (err != nil) != c.failed || asked != 1 {
				t.Fatalf("err %v, refused %v, asked %d times", err, refused, asked)
			}
			if c.refused && (e.RetryAfter != c.after || !e.Reset.Equal(c.reset)) {
				t.Errorf("wait %s, reset %s", e.RetryAfter, e.Reset)
			}
			if c.header["X-RateLimit-Remaining"] == "4000" && (rate.Limit != 5000 || rate.Remaining != 4000) {
				t.Errorf("rate %+v", rate)
			}
		})
	}
}
