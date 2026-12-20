package board_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func init() { board.RetryBase = time.Millisecond }

func count(s *boardtest.Server, op string) int {
	n := 0
	for _, o := range s.Ops() {
		if o == op {
			n++
		}
	}
	return n
}

func TestARequestIsRetriedOnATransientFailureThenStops(t *testing.T) {
	// A listing is read-only: a 504 then a 503 are tried again and the third try lands.
	s := boardtest.New(t).On("Project", "project.json").OnRaw("Items", 504, "").OnRaw("Items", 503, "").On("Items", "items-2.json")
	g := open(t, s, acme)
	if _, err := g.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if n := count(s, "Items"); n != 3 {
		t.Errorf("Items sent %d times, want 3", n)
	}
	// A failure that goes on stops after a few tries and says how many.
	s2 := boardtest.New(t).On("Project", "project.json").OnRaw("Items", 502, "")
	g2 := open(t, s2, acme)
	_, err := g2.List(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "after 4 tries") {
		t.Errorf("err = %v", err)
	}
	if n := count(s2, "Items"); n != 4 {
		t.Errorf("Items sent %d times, want 4", n)
	}
	// A refusal that a retry cannot change is not retried.
	s3 := boardtest.New(t).On("Project", "project.json").OnRaw("Items", 403, `{"message":"no"}`)
	g3 := open(t, s3, acme)
	if _, err := g3.List(context.Background(), ""); err == nil || count(s3, "Items") != 1 {
		t.Errorf("err %v, sent %d times", err, count(s3, "Items"))
	}
}

// A draft is made by a request that is not safe to send twice: after a 5xx, which may have
// made it, it is sent once; after a 503, which refuses before it runs, it is sent again.
func TestAddDraftIsRetriedOnlyWhenItCannotHaveRun(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnRaw("AddDraft", 502, "")
	g := open(t, s, acme)
	if _, err := g.Add(context.Background(), "A draft", ""); err == nil || count(s, "AddDraft") != 1 {
		t.Errorf("after a 502: err %v, sent %d times", err, count(s, "AddDraft"))
	}
	s2 := boardtest.New(t).On("Project", "project.json").OnRaw("AddDraft", 503, "").On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json")
	g2 := open(t, s2, acme)
	if _, err := g2.Add(context.Background(), "A draft", ""); err != nil || count(s2, "AddDraft") != 2 {
		t.Errorf("after a 503: err %v, sent %d times", err, count(s2, "AddDraft"))
	}
}

// A draft that was made but not put in Inbox comes back with its ID, so the caller can finish.
func TestAddDraftReturnsTheIDOfADraftItMadeButCouldNotMove(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("AddDraft", "add-draft.json").OnRaw("SetStatus", 400, `{"message":"no"}`)
	g := open(t, s, acme)
	it, err := g.Add(context.Background(), "A draft", "")
	if err == nil || it.ID != "PVTI_lADOacme0008" {
		t.Errorf("item %+v, err %v", it, err)
	}
}
