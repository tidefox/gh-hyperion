package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// While a quota gate is closed the foreman claims nothing, so an item a claim would otherwise
// take says so. An item with a wait of its own keeps that one.
func TestStatusSnapshotSaysReadyItemsWaitOnQuota(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	pools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	e := newNextEnv(t)
	newBaseCIFake(t)
	setClaimClock(t, now)
	writePoolsConfig(t, string(pools))
	seen := now.Add(-2 * time.Minute)
	if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
		"seven_day": {Used: 0.99, ResetsAt: now.Add(84 * time.Hour), SeenAt: seen, Source: quota.ClaudeSource},
		"five_hour": {Used: 0.10, ResetsAt: now.Add(2 * time.Hour), SeenAt: seen, Source: quota.ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	ready := func(id, extra string, n int) map[string]any {
		body := "```hyperion\nclass = \"routine\"\nacceptance = [\"a\"]\ndone_when = \"d\"\npaths = [\"internal/" + id + "\"]\n" + extra + "```\n"
		it := boardIssue(id, board.Ready, "docs: "+id, body, "P1", "", n)
		it["content"].(map[string]any)["author"] = map[string]any{"login": "acme", "__typename": "User"}
		it["size"] = map[string]any{"name": "S"}
		return it
	}
	e.setItems(ready("PVTI_free", "", 1), ready("PVTI_rule", "ruling = \"which way?\"\n", 2))
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	s := readSnapshotFile(t, e)
	if got := snapshotItem(t, s, "PVTI_free").Held; !strings.HasPrefix(got, "waits on quota (claude seven_day 99% used") {
		t.Errorf("claimable item: held = %q, want the quota gate", got)
	}
	if got := snapshotItem(t, s, "PVTI_rule").Held; got != "waits on a ruling" {
		t.Errorf("item with its own wait: held = %q", got)
	}
}

// The snapshot says why a claim would pass each Ready item over, and a view carries it.
func TestStatusSnapshotSaysWhyReadyItemsWait(t *testing.T) {
	e := newNextEnv(t)
	newBaseCIFake(t)
	spec := func(path, extra string) string {
		return "```hyperion\nclass = \"routine\"\nacceptance = [\"a\"]\ndone_when = \"d\"\npaths = [\"" + path + "\"]\n" + extra + "```\n"
	}
	by := func(it map[string]any, login string) map[string]any {
		it["content"].(map[string]any)["author"] = map[string]any{"login": login, "__typename": "User"}
		return it
	}
	sized := func(it map[string]any, size string) map[string]any {
		by(it, "acme") // the repository's owner
		it["size"] = map[string]any{"name": size}
		return it
	}
	ready := func(id, body, size string, n int) map[string]any {
		return sized(boardIssue(id, board.Ready, "docs: "+id, body, "P1", "", n), size)
	}
	e.setItems(
		sized(boardIssue("PVTI_run", board.InProgress, "feat: x", spec("internal/a", ""), "P1", "1", 1), "S"),
		ready("PVTI_free", spec("internal/b", ""), "S", 2),
		ready("PVTI_bare", "", "S", 3),
		ready("PVTI_big", spec("internal/c", ""), "L", 4),
		ready("PVTI_over", spec("internal/a", ""), "S", 5),
		ready("PVTI_rule", spec("internal/d", "ruling = \"which way?\"\n"), "S", 6),
		ready("PVTI_dep", spec("internal/e", "depends_on = [\"PVTI_run\"]\n"), "S", 7),
		by(ready("PVTI_else", spec("internal/f", ""), "S", 8), "stranger"),
	)
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	s := readSnapshotFile(t, e)
	v, err := view.Build(view.Options{Project: "acme-widgets", Now: e.now})
	if err != nil {
		t.Fatal(err)
	}
	group, _ := v.Group(view.GroupReady)
	shown := map[string]string{}
	for _, it := range group.Items {
		shown[it.ID] = it.Held
	}
	for id, want := range map[string]string{
		"PVTI_free": "",
		"PVTI_bare": "waits on its Ready contract (acceptance, paths, done_when, class)",
		"PVTI_big":  "waits on a split (Size L)",
		"PVTI_over": "waits on lane 1 (paths overlap)",
		"PVTI_rule": "waits on a ruling",
		"PVTI_dep":  "", // said by waits_on
		"PVTI_else": "waits on a trusted author",
	} {
		if got := snapshotItem(t, s, id).Held; got != want {
			t.Errorf("%s: snapshot held = %q, want %q", id, got, want)
		}
		if got, ok := shown[id]; !ok || got != want {
			t.Errorf("%s: view held = %q (listed %t), want %q", id, got, ok, want)
		}
	}
}
