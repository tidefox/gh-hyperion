// Keeps the main ruleset, the CI jobs and scripts/repo-settings.sh naming the same required
// checks (docs/adr/0002-repo-governance.md). A required check no job reports blocks every
// pull request.
package repo

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestRulesetChecksMatchCI(t *testing.T) {
	ruleset := rulesetChecks(t, ".github/rulesets/main.json")
	jobs := ciJobs(t, ".github/workflows/ci.yml")
	script := settingsChecks(t, "scripts/repo-settings.sh")

	if !slices.Equal(ruleset, jobs) {
		t.Errorf("ruleset requires %v, ci.yml has jobs %v", ruleset, jobs)
	}
	if !slices.Equal(ruleset, script) {
		t.Errorf("ruleset requires %v, repo-settings.sh checks %v", ruleset, script)
	}
}

func rulesetChecks(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rs struct {
		Rules []struct {
			Type       string `json:"type"`
			Parameters struct {
				Checks []struct {
					Context       string `json:"context"`
					IntegrationID int    `json:"integration_id"`
				} `json:"required_status_checks"`
			} `json:"parameters"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(b, &rs); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []string
	for _, r := range rs.Rules {
		if r.Type != "required_status_checks" {
			continue
		}
		for _, c := range r.Parameters.Checks {
			if c.IntegrationID != 15368 {
				t.Errorf("%s: check %q must come from GitHub Actions (integration_id 15368)", path, c.Context)
			}
			out = append(out, c.Context)
		}
	}
	slices.Sort(out)
	return out
}

// ciJobs lists the job ids under jobs: (two-space indent). A job with its own name: would
// report under that name instead; this repository's jobs have none.
func ciJobs(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, ok := strings.Cut(string(b), "\njobs:\n")
	if !ok {
		t.Fatalf("%s: no jobs: section", path)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^  ([A-Za-z0-9_-]+):\s*$`).FindAllStringSubmatch(jobs, -1) {
		out = append(out, m[1])
	}
	if regexp.MustCompile(`(?m)^    name:`).MatchString(jobs) {
		t.Errorf("%s: a job sets name:, so its check is not reported under its id", path)
	}
	slices.Sort(out)
	return out
}

func settingsChecks(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^checks=\(([^)]*)\)$`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatalf("%s: no checks=(...) line", path)
	}
	out := strings.Fields(m[1])
	slices.Sort(out)
	return out
}
