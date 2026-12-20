package usage

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/driver"
)

const accountPools = `
[pools.claude-main]
harness = "claude"
weekly_share = 0.5
window_reserve = 0.1

[pools.claude-work]
harness = "claude"
account = "work"
weekly_share = 0.5
window_reserve = 0.1

[pools.agy-gemini]
harness = "agy"
group = "Gemini Models"
weekly_share = 0.5
window_reserve = 0.1

[pools.agy-claude]
harness = "agy"
group = "claude-and-gpt-models"
weekly_share = 0.5
window_reserve = 0.1
`

func TestPoolMayNameAccountAndGroup(t *testing.T) {
	cfg, err := ParseConfig([]byte(accountPools), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Pools["claude-work"]; p.Account != "work" || p.Group != "" {
		t.Errorf("claude-work = %+v", p)
	}
	if p := cfg.Pools["agy-gemini"]; p.Group != "Gemini Models" || p.Account != "" {
		t.Errorf("agy-gemini = %+v", p)
	}
}

func TestPoolsWithoutAccountOrGroupWorkUnchanged(t *testing.T) {
	cfg, err := ParseConfig(poolFixture(t, "multi.toml"), "multi.toml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range cfg.Names() {
		p := cfg.Pools[name]
		if p.Account != "" || p.Group != "" {
			t.Errorf("pool %s has account %q, group %q", name, p.Account, p.Group)
		}
		got, ok := cfg.PoolFor(p.Harness, "", "")
		if !ok || got.Name != name && len(cfg.PoolsForHarness(p.Harness)) == 1 {
			t.Errorf("PoolFor(%s) = %v, %v", p.Harness, got.Name, ok)
		}
	}
}

func TestPoolForMatchesHarnessAccountAndGroup(t *testing.T) {
	cfg, err := ParseConfig([]byte(accountPools), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ harness, account, group, want string }{
		{"claude", "", "", "claude-main"},
		{"claude", "work", "", "claude-work"},
		{"claude", "other", "", ""},
		{"agy", "", "gemini-models", "agy-gemini"},
		{"agy", "", "Claude and GPT models", "agy-claude"},
		{"agy", "", "", ""},
		{"agy", "work", "gemini-models", ""},
	}
	for _, tc := range cases {
		p, ok := cfg.PoolFor(tc.harness, tc.account, tc.group)
		if (tc.want == "") == ok || p.Name != tc.want {
			t.Errorf("PoolFor(%q, %q, %q) = %q, %v; want %q", tc.harness, tc.account, tc.group, p.Name, ok, tc.want)
		}
	}
}

func TestFileReadingGoesToTheMatchingPool(t *testing.T) {
	cfg, err := ParseConfig([]byte(accountPools), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	w := map[string]Window{"seven_day": {Used: 0.3, ResetsAt: t0.AddDate(0, 0, 3), SeenAt: t0, Source: ClaudeSource}}
	p, err := FileReading(state, cfg, "claude", "work", "", w)
	if err != nil || p.Name != "claude-work" {
		t.Fatalf("FileReading = %q, %v", p.Name, err)
	}
	if _, err := Read(state, "claude-work"); err != nil {
		t.Errorf("claude-work not written: %v", err)
	}
	if _, err := Read(state, "claude-main"); err == nil {
		t.Error("a reading of the work account reached the default account's pool")
	}
	if _, err := FileReading(state, cfg, "claude", "stranger", "", w); err == nil {
		t.Error("a reading with no matching pool was filed")
	}
}

func TestKnownHarnessesComeFromTheDriverRegistry(t *testing.T) {
	for _, h := range driver.Names() {
		body := "[pools.x]\nharness = \"" + h + "\"\nweekly_share = 0.5\nwindow_reserve = 0.1\n"
		if _, err := ParseConfig([]byte(body), "pools.toml"); err != nil {
			t.Errorf("registered harness %q refused: %v", h, err)
		}
	}
	_, err := ParseConfig([]byte("[pools.x]\nharness = \"nope\"\nweekly_share = 0.5\nwindow_reserve = 0.1\n"), "pools.toml")
	if err == nil || !strings.Contains(err.Error(), strings.Join(driver.Names(), ", ")) {
		t.Errorf("unknown harness error = %v, want it to list %v", err, driver.Names())
	}
	if !slices.Equal(knownHarnesses(), driver.Names()) {
		t.Errorf("knownHarnesses = %v, want %v", knownHarnesses(), driver.Names())
	}
}

func TestAccountAndGroupMustNotBeEmpty(t *testing.T) {
	for _, line := range []string{`account = " "`, `group = ""`, `group = "---"`} {
		body := "[pools.x]\nharness = \"agy\"\nweekly_share = 0.5\nwindow_reserve = 0.1\n" + line + "\n"
		if _, err := ParseConfig([]byte(body), "pools.toml"); err == nil {
			t.Errorf("%s accepted", line)
		}
	}
}

func TestParseAgyGroupsFilesEveryGroup(t *testing.T) {
	got, err := ParseAgyGroups(agyFixture(t, "usage.json"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("groups = %d, want 2", len(got))
	}
	assertNear(t, "gemini seven_day", got["gemini-models"]["seven_day"].Used, 0.275)
	assertNear(t, "gemini five_hour", got["gemini-models"]["five_hour"].Used, 0.10)
	assertNear(t, "claude seven_day", got["claude-and-gpt-models"]["seven_day"].Used, 0.15)
	assertNear(t, "claude five_hour", got["claude-and-gpt-models"]["five_hour"].Used, 0.40)
}

func TestAgyPollFilesEachGroupToItsOwnPool(t *testing.T) {
	cfg, err := ParseConfig([]byte(accountPools), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	logPath := withFakeAgy(t)
	state := t.TempDir()
	// The model is irrelevant to a pool that names its group.
	if err := PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0); err != nil {
		t.Fatal(err)
	}
	g, err := Read(state, "agy-gemini")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Read(state, "agy-claude")
	if err != nil {
		t.Fatal(err)
	}
	assertNear(t, "agy-gemini seven_day", g.Windows["seven_day"].Used, 0.275)
	assertNear(t, "agy-claude seven_day", c.Windows["seven_day"].Used, 0.15)
	assertNear(t, "agy-claude five_hour", c.Windows["five_hour"].Used, 0.40)
	b, err := os.ReadFile(logPath)
	if err != nil || strings.Count(string(b), "usage --json") != 1 {
		t.Errorf("expected one poll for both pools, got %q (%v)", b, err)
	}
}

func TestAgyPollRefusesAPoolWhoseGroupIsNotReported(t *testing.T) {
	body := "[pools.agy-x]\nharness = \"agy\"\ngroup = \"No Such Group\"\nweekly_share = 0.5\nwindow_reserve = 0.1\n"
	cfg, err := ParseConfig([]byte(body), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	withFakeAgy(t)
	state := t.TempDir()
	err = PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0)
	if err == nil || !strings.Contains(err.Error(), "No Such Group") {
		t.Fatalf("err = %v, want one naming the group", err)
	}
	if _, err := Read(state, "agy-x"); err == nil {
		t.Error("a snapshot was written for a group agy did not report")
	}
}
