package board

import (
	"strings"
	"testing"
)

func TestParseStatus(t *testing.T) {
	for in, want := range map[string]string{
		"Inbox":       Inbox,
		"ready":       Ready,
		"In progress": InProgress,
		"in-progress": InProgress,
		"IN_REVIEW":   InReview,
		" needs  you": NeedsYou,
		"needs-you":   NeedsYou,
		"DONE":        Done,
	} {
		got, err := ParseStatus(in)
		if err != nil || got != want {
			t.Errorf("ParseStatus(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "blocked", "in", "needs"} {
		_, err := ParseStatus(in)
		if err == nil || !strings.Contains(err.Error(), "Needs you") {
			t.Errorf("ParseStatus(%q) error = %v; want one listing the statuses", in, err)
		}
	}
}

func TestParseSpec(t *testing.T) {
	got, err := ParseSpec("acme/3")
	if err != nil || got != (Spec{"acme", 3}) || got.String() != "acme/3" {
		t.Fatalf("ParseSpec = %+v, %v", got, err)
	}
	for _, in := range []string{"", "acme", "acme/", "/3", "acme/0", "acme/x", "acme/3/4", "acme/-1"} {
		if _, err := ParseSpec(in); err == nil {
			t.Errorf("ParseSpec(%q) accepted", in)
		}
	}
}

var findItems = []Item{
	{ID: "PVTI_lADOacme0001", Kind: KindDraft, Title: "Draft one"},
	{ID: "PVTI_lADOacme0002", Kind: KindIssue, Title: "Issue", Repo: "acme/widgets", Number: 12},
	{ID: "PVTI_lADOacme0003", Kind: KindIssue, Title: "Other", Repo: "acme/gadgets", Number: 12},
	{ID: "PVTI_lADOacme0004", Kind: KindPullRequest, Title: "PR", Repo: "acme/widgets", Number: 15},
}

func TestFind(t *testing.T) {
	for ref, want := range map[string]string{
		"PVTI_lADOacme0001":   "PVTI_lADOacme0001", // exact
		" PVTI_lADOacme0001 ": "PVTI_lADOacme0001",
		"PVTI_lADOacme0002":   "PVTI_lADOacme0002",
		"acme/widgets#12":     "PVTI_lADOacme0002",
		"ACME/Gadgets#12":     "PVTI_lADOacme0003",
		"#15":                 "PVTI_lADOacme0004",
		"PVTI_lADOacme0004":   "PVTI_lADOacme0004",
	} {
		got, err := Find(findItems, ref)
		if err != nil || got.ID != want {
			t.Errorf("Find(%q) = %q, %v; want %q", ref, got.ID, err, want)
		}
	}
	// A prefix works when it is long enough and unique.
	if got, err := Find(findItems[:1], "PVTI_lAD"); err != nil || got.ID != "PVTI_lADOacme0001" {
		t.Errorf("unique prefix: %q, %v", got.ID, err)
	}
	for ref, msg := range map[string]string{
		"":                  "no item given",
		"#99":               "no item",
		"acme/widgets#99":   "no item",
		"PVTI_lADOacme0009": "no item",
		"PVTI_l":            "no item", // too short to be a prefix
		"#12":               "ambiguous",
		"PVTI_lADOacme000":  "ambiguous",
		"nonsense":          "no item",
	} {
		_, err := Find(findItems, ref)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("Find(%q) error = %v; want it to say %q", ref, err, msg)
		}
	}
}

func TestItemRef(t *testing.T) {
	if got := (Item{Repo: "acme/widgets", Number: 12}).Ref(); got != "acme/widgets#12" {
		t.Errorf("Ref = %q", got)
	}
	if got := (Item{Kind: KindDraft}).Ref(); got != "" {
		t.Errorf("draft Ref = %q", got)
	}
}
