package view

import (
	"reflect"
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

func TestEventsOfALaneFromJournalAndStream(t *testing.T) {
	l := newVerifyLane(t, board.Done, verifyBlock)
	l.stream(
		bashCall("01:00", "c1", "git commit -m 'feat: a row'"), callResult("01:01", "c1", true),
		bashCall("02:00", "c2", "git add -A && git commit -m 'feat: a row'"), callResult("02:01", "c2", false),
		bashCall("03:00", "v1", verifyCmd), refusedResult("03:01", "v1"),
		stopHook("04:00", "hook_started", ""), stopHook("06:00", "hook_response", ""),
	)
	for _, e := range []struct {
		clock, kind string
		fields      map[string]any
	}{
		{"06:00", lanerec.KindVerifyPassed, nil},
		{"07:00", lanerec.KindPush, map[string]any{"pr": 7}},
		{"08:00", lanerec.KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1, "reason": "lint"}},
		{"09:00", lanerec.KindNeedsYou, map[string]any{"failure_kind": foreman.KindRuling, "reason": "which cache?"}},
		{"10:00", lanerec.KindRuling, map[string]any{"answer": "the small one"}},
		{"11:00", lanerec.KindReview, nil},
		{"12:00", lanerec.KindNeedsYou, map[string]any{"failure_kind": foreman.KindGate, "reason": "a person decides"}},
		{"13:00", lanerec.KindClose, map[string]any{"status": board.Done}},
		{"13:00", lanerec.KindClaim, nil}, // the same time: the order of the journal holds
		{"14:00", foreman.KindStop, nil},
		{"14:00", lanerec.KindClose, map[string]any{"stopped": true, "to": board.Ready}},
	} {
		l.journal(e.clock, e.kind, e.fields)
	}
	// The second claim's run has no headless turn, so give it one: the stream is read for it.
	l.journal("14:01", "headless_turn", nil)

	type ev struct {
		Kind, Detail string
		PR, Wake     int
	}
	var got []ev
	evs := l.view().Events
	for _, e := range slices.Backward(evs) {
		got = append(got, ev{e.Kind, e.Detail, e.PR, e.Wake})
	}
	want := []ev{
		{Kind: opbrief.Claimed},
		{Kind: EventCommitted},
		{Kind: EventVerifyStarted},
		{Kind: EventVerifyPassed},
		{Kind: EventPushed, PR: 7},
		{Kind: EventWoken, Detail: "ci_failed", PR: 7, Wake: 1},
		{Kind: EventAsked, Detail: "which cache?", PR: 7},
		{Kind: EventRuled, Detail: "the small one", PR: 7},
		{Kind: opbrief.InReview, PR: 7},
		{Kind: EventReady, Detail: "a person decides", PR: 7},
		{Kind: EventMerged, PR: 7},
		{Kind: opbrief.Claimed, PR: 7},
		{Kind: EventStopped, Detail: board.Ready, PR: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v\nwant     %+v", got, want)
	}

	v := build(t, Options{Root: l.root, Project: "acme-widgets", Now: fixtureNow, Verify: verifyCmd, Events: 2})
	if !reflect.DeepEqual(v.Events, evs[:2]) {
		t.Errorf("the two newest = %+v, want %+v", v.Events, evs[:2])
	}
}

// The stream is read once: a second build takes its events from the cache.
func TestStreamEventsSurviveTheCache(t *testing.T) {
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	l.stream(bashCall("02:00", "c1", "git commit -m x"), callResult("02:01", "c1", false))
	ld := NewLoader(Options{Root: l.root, Project: "acme-widgets", Now: fixtureNow, Verify: verifyCmd})
	for i := range 2 {
		l.journal("03:00", lanerec.KindCISeen, nil) // a change that is no event
		v, changed, err := ld.Reload()
		if err != nil || !changed {
			t.Fatalf("reload %d: changed %v, %v", i, changed, err)
		}
		if len(v.Events) != 2 || v.Events[0].Kind != EventCommitted {
			t.Errorf("reload %d: events = %+v", i, v.Events)
		}
	}
}
