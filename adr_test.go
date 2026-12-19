// Checks the form of the decision records in docs/adr (rules in docs/adr/0002-repo-governance.md).
package repo

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	adrName = regexp.MustCompile(`^(\d{4})-[a-z0-9]+(?:-[a-z0-9]+)*\.md$`)
	// Merging an ADR's pull request is the owner's acceptance, so a merged ADR is never
	// "proposed": it is written as accepted in the pull request that adds it.
	adrStatus = regexp.MustCompile(`(?m)^- Status: (accepted|superseded by (\d{4}))$`)
)

func TestADRs(t *testing.T) {
	dir := filepath.Join("docs", "adr")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[int]string{}
	for _, e := range entries {
		m := adrName.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("%s: name is not NNNN-kebab-title.md", e.Name())
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if _, dup := texts[n]; dup {
			t.Errorf("%s: number %s is taken; renumber after the other branch merged", e.Name(), m[1])
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		texts[n] = string(b)
	}
	for n := 1; n <= len(texts); n++ {
		text, ok := texts[n]
		if !ok {
			t.Errorf("ADR %04d is missing; numbers run 0001 upward without gaps", n)
			continue
		}
		for _, err := range checkADR(n, text, texts) {
			t.Errorf("ADR %04d: %v", n, err)
		}
	}
}

func checkADR(n int, text string, all map[int]string) []error {
	var errs []error
	if want := fmt.Sprintf("# %d. ", n); !strings.HasPrefix(text, want) {
		errs = append(errs, fmt.Errorf("first line must start %q", want))
	}
	m := adrStatus.FindStringSubmatch(text)
	switch {
	case m == nil:
		errs = append(errs, fmt.Errorf(`no "- Status: accepted|superseded by NNNN" line (merging the pull request accepts an ADR; there is no proposed)`))
	case m[2] != "":
		by, _ := strconv.Atoi(m[2])
		if _, ok := all[by]; !ok || by == n {
			errs = append(errs, fmt.Errorf("superseded by %s, which does not exist", m[2]))
		}
	}
	for _, h := range []string{"## Context", "## Decision", "## Consequences"} {
		if !strings.Contains(text, "\n"+h+"\n") {
			errs = append(errs, fmt.Errorf("no %q section", h))
		}
	}
	return errs
}

func TestCheckADR(t *testing.T) {
	good := "# 2. Thing\n\n- Status: superseded by 0001\n\n## Context\n\n## Decision\n\n## Consequences\n"
	all := map[int]string{1: "", 2: good}
	if errs := checkADR(2, good, all); len(errs) != 0 {
		t.Errorf("good ADR: %v", errs)
	}
	for name, text := range map[string]string{
		"wrong number":   strings.Replace(good, "# 2.", "# 3.", 1),
		"bad status":     strings.Replace(good, "superseded by 0001", "done", 1),
		"proposed":       strings.Replace(good, "superseded by 0001", "proposed", 1),
		"missing target": strings.Replace(good, "0001", "0009", 1),
		"no decision":    strings.Replace(good, "## Decision\n", "", 1),
	} {
		if errs := checkADR(2, text, all); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
}
