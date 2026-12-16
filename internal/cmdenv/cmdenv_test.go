package cmdenv

import (
	"reflect"
	"testing"
)

// An adapter command sees none of the HYPERION_ variables hyp or its lane carry, and keeps
// the rest of the environment.
func TestAdapterDropsEveryHyperionVariable(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/home/x",
		"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=m", "HYPERION_MAX_LANES=3",
		"HYPERION_PLANNER_MODEL=p", "HYPERION_TRAILER=Assisted-by", "HYPERION_HYP=/bin/hyp",
		"HYPERION_APP_ID=1", "HYPERION_BOARD_TOKEN=t",
		"NOT_HYPERION_X=1", "HYPERIONX=1", "KEEP=a=b",
	}
	got := Adapter(in)
	want := []string{"PATH=/usr/bin", "HOME=/home/x", "NOT_HYPERION_X=1", "HYPERIONX=1", "KEEP=a=b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Adapter = %v\nwant     %v", got, want)
	}
}

// Variables hyp sets on purpose are added after the filter, and win over an inherited one of
// the same name.
func TestAdapterAddsWhatTheCallerSets(t *testing.T) {
	in := []string{"PATH=/usr/bin", "HYPERION_SCAN_KIND=stale", "HYPERION_MODEL=m"}
	got := Adapter(in, "HYPERION_SCAN_KIND=pr_body")
	want := []string{"PATH=/usr/bin", "HYPERION_SCAN_KIND=pr_body"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Adapter = %v, want %v", got, want)
	}
}

func TestAdapterLeavesItsInputAlone(t *testing.T) {
	in := []string{"A=1", "HYPERION_MODEL=m", "B=2"}
	keep := append([]string(nil), in...)
	Adapter(in, "C=3")
	if !reflect.DeepEqual(in, keep) {
		t.Errorf("input changed: %v", in)
	}
}

func TestAdapterOfNoEnvironment(t *testing.T) {
	if got := Adapter(nil); len(got) != 0 {
		t.Errorf("Adapter(nil) = %v", got)
	}
}
