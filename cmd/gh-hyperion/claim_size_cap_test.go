package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

const sizeCapAdvice = "split it with hyp board split, or claim it with --self"

func sizeCapEnv(t *testing.T, nodes ...string) *claimEnv {
	t.Helper()
	doc := claimItemsDoc(nodes...)
	return newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, doc)
	})
}

func sizeCapNode(id, priority, size string, number int) string {
	body := routeBody("feat", "routine", []string{"internal/" + strings.ToLower(id)})
	return routeIssueNode(id, "feat: "+id, priority, size, number, body)
}

func claimedItem(t *testing.T, out string) string {
	t.Helper()
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("unmarshal: %v in %q", err, out)
	}
	return info.Item
}

func TestBareClaimPassesOverItemsAboveSizeM(t *testing.T) {
	e := sizeCapEnv(t,
		sizeCapNode("PVTI_big_l", "P0", "L", 90),
		sizeCapNode("PVTI_big_xl", "P0", "XL", 91),
		sizeCapNode("PVTI_fits_m", "P1", "M", 92),
	)
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if got := claimedItem(t, out); got != "PVTI_fits_m" {
		t.Errorf("claimed %s, want PVTI_fits_m", got)
	}
	for _, want := range []string{
		"passed over acme/widgets#90 (feat: PVTI_big_l): Size L",
		"passed over acme/widgets#91 (feat: PVTI_big_xl): Size XL",
	} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q: %q", want, errb)
		}
	}
	if n := strings.Count(errb, sizeCapAdvice); n != 2 {
		t.Errorf("advice appears %d times, want 2: %q", n, errb)
	}
}

func TestClaimWithoutSelfRefusesItemsAboveSizeM(t *testing.T) {
	cases := []struct {
		name string
		size string
		args []string
	}{
		{name: "bare, only an L item", size: "L"},
		{name: "named L", size: "L", args: []string{"PVTI_big"}},
		{name: "named XL", size: "XL", args: []string{"PVTI_big"}},
		{name: "attended does not lift the cap", size: "L", args: []string{"--attended", "PVTI_big"}},
		{name: "lower case on a text field", size: "xl", args: []string{"PVTI_big"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := sizeCapEnv(t, sizeCapNode("PVTI_big", "P0", tc.size, 90))
			code, out, errb := hyp(append([]string{"claim", "-C", e.root}, tc.args...)...)
			if code != 1 {
				t.Fatalf("code %d, want 1; stdout %q stderr %q", code, out, errb)
			}
			if !strings.Contains(errb, sizeCapAdvice) {
				t.Errorf("stderr = %q, want %q", errb, sizeCapAdvice)
			}
			if w := e.writes(); len(w) != 0 {
				t.Errorf("writes before the refusal: %v", w)
			}
		})
	}
}

func TestSelfClaimTakesAnySize(t *testing.T) {
	cases := []struct {
		name string
		size string
		args []string
	}{
		{name: "bare L", size: "L"},
		{name: "named XL", size: "XL", args: []string{"PVTI_big"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := sizeCapEnv(t, sizeCapNode("PVTI_big", "P0", tc.size, 90))
			args := append([]string{"claim", "-C", e.root, "--self", "--harness", "claude-code"}, tc.args...)
			code, out, errb := hyp(args...)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			if got := claimedItem(t, out); got != "PVTI_big" {
				t.Errorf("claimed %s, want PVTI_big", got)
			}
		})
	}
}

func TestBriefNextSkipsItemsAboveSizeMAndSaysWhy(t *testing.T) {
	a := &adapter.Adapter{}
	a.Project.MaxLanes = 2
	item := func(id, size string) board.Item {
		return board.Item{
			ID: id, Title: "feat: " + id, Kind: board.KindIssue, Status: board.Ready, Size: size,
			Body: "```hyperion\npaths = [\"internal/" + id + "\"]\n```\n",
		}
	}
	next := func(items ...board.Item) nextAction {
		t.Helper()
		ready, total := buildReady(items, a, 0, nil)
		acts := decideNext(nextReport{Ready: ready, ReadyTotal: total}, items, a)
		if len(acts) != 1 {
			t.Fatalf("actions = %+v, want one", acts)
		}
		return acts[0]
	}

	act := next(item("big", "L"), item("fits", "M"))
	if act.Kind != "claim" || act.Item != "fits" {
		t.Fatalf("action = %+v, want a claim of fits", act)
	}
	for _, want := range []string{"big", "Size L", sizeCapAdvice} {
		if !strings.Contains(act.Why, want) {
			t.Errorf("why %q lacks %q", act.Why, want)
		}
	}

	// Nothing the foreman may claim: the line still names each large item, not only the head.
	gated := item("held", "S")
	gated.Body = "```hyperion\nruling = \"which way?\"\n```\n"
	act = next(gated, item("big", "XL"))
	if act.Kind == "claim" {
		t.Fatalf("action = %+v, want no claim", act)
	}
	for _, want := range []string{"big", "Size XL", sizeCapAdvice} {
		if !strings.Contains(act.Why, want) {
			t.Errorf("why %q lacks %q", act.Why, want)
		}
	}

	// The operator brief clips a Ready item's block at 100 bytes; the way out must survive it.
	ready, _ := buildReady([]board.Item{item("big", "XL")}, a, 0, nil)
	if got := clipText(ready[0].Blocked, 100); !strings.Contains(got, sizeCapAdvice) {
		t.Errorf("clipped block %q lacks %q", got, sizeCapAdvice)
	}
}
