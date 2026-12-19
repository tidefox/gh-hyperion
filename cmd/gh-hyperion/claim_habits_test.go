package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestClaimJournalsTheHabitVariantAndBriefsAccordingly(t *testing.T) {
	var onID, offID string
	for _, id := range []string{"PVTI_a", "PVTI_b", "PVTI_c", "PVTI_d", "PVTI_e", "PVTI_f"} {
		if lane.HabitVariant(id) == lane.HabitsOn && onID == "" {
			onID = id
		}
		if lane.HabitVariant(id) == lane.HabitsOff && offID == "" {
			offID = id
		}
	}
	if onID == "" || offID == "" {
		t.Fatal("test ids do not cover both variants")
	}
	for _, c := range []struct {
		name, item, adapter, env, want string
	}{
		{"default follows the hash, on", onID, claimAdapter, "", lane.HabitsOn},
		{"default follows the hash, off", offID, claimAdapter, "", lane.HabitsOff},
		{"adapter forces on", offID, claimAdapter + "\n[brief]\nhabits = \"on\"\n", "", lane.HabitsOn},
		{"adapter forces off", onID, claimAdapter + "\n[brief]\nhabits = \"off\"\n", "", lane.HabitsOff},
		{"environment beats the adapter", onID, claimAdapter + "\n[brief]\nhabits = \"on\"\n", "off", lane.HabitsOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := claimItemsDoc(modelIssueNode(c.item, "feat(export): Habit lane", 61, modelReadyBody()))
			e := newClaimEnv(t, c.adapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, doc)
			})
			t.Setenv(lane.HabitsEnv, c.env)

			code, out, errb := hyp("claim", "-C", e.root)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			if info.Habits != c.want {
				t.Errorf("record habits = %q, want %q", info.Habits, c.want)
			}
			es, err := e.jr.Read("acme-widgets", info.Item)
			if err != nil || len(es) != 1 {
				t.Fatalf("journal = %+v, err = %v", es, err)
			}
			if es[0].Fields["habits"] != c.want {
				t.Errorf("claim habits = %v, want %q", es[0].Fields["habits"], c.want)
			}
			brief, err := os.ReadFile(info.Brief)
			if err != nil {
				t.Fatal(err)
			}
			if has := strings.Contains(string(brief), "## Working habits"); has != (c.want == lane.HabitsOn) {
				t.Errorf("brief has the habit block = %v, variant %s:\n%s", has, c.want, brief)
			}
		})
	}
}

func TestClaimRefusesABadHabitsSetting(t *testing.T) {
	doc := claimItemsDoc(modelIssueNode("PVTI_a", "feat(export): Habit lane", 62, modelReadyBody()))
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, doc)
	})
	t.Setenv(lane.HabitsEnv, "sometimes")
	code, _, errb := hyp("claim", "-C", e.root)
	if code == 0 || !strings.Contains(errb, lane.HabitsEnv) {
		t.Fatalf("code %d, stderr %q; want a refusal naming %s", code, errb, lane.HabitsEnv)
	}
}
