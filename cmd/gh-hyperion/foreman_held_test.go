package main

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/view"
)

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
