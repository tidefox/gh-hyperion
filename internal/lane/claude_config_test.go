package lane

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const fakeToken = "sk-ant-oat01-not-a-real-token"

func writeToken(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), ClaudeTokenFile)
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadClaudeTokenReturnsTheTrimmedToken(t *testing.T) {
	got, err := ReadClaudeToken(writeToken(t, fakeToken+"\n", 0o600))
	if err != nil || got != fakeToken {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadClaudeTokenRefusesAnUnusableFileAndNamesTheFix(t *testing.T) {
	dir := t.TempDir()
	notRegular := filepath.Join(dir, "dir-token")
	if err := os.Mkdir(notRegular, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing":      filepath.Join(dir, "nope"),
		"empty":        writeToken(t, " \n", 0o600),
		"group read":   writeToken(t, fakeToken, 0o640),
		"world read":   writeToken(t, fakeToken, 0o604),
		"inner space":  writeToken(t, "two words", 0o600),
		"not a file":   notRegular,
		"control char": writeToken(t, "ab\x00cd", 0o600),
	} {
		t.Run(name, func(t *testing.T) {
			tok, err := ReadClaudeToken(path)
			if err == nil {
				t.Fatalf("want a refusal, got token %q", tok)
			}
			if tok != "" {
				t.Errorf("a refusal returned %q", tok)
			}
			if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "claude setup-token") {
				t.Errorf("the refusal must name the file and the fix: %v", err)
			}
			if strings.Contains(err.Error(), fakeToken) || strings.Contains(err.Error(), "two words") {
				t.Errorf("the refusal holds the token: %v", err)
			}
		})
	}
}

func TestWithClaudeTokenLeavesTheRecordAlone(t *testing.T) {
	i := Info{Launch: Launch{Env: map[string]string{"HYPERION_MODEL": "m"}}}
	got := WithClaudeToken(i, fakeToken)
	if got.Launch.Env[ClaudeTokenEnv] != fakeToken || got.Launch.Env["HYPERION_MODEL"] != "m" {
		t.Errorf("env %v", got.Launch.Env)
	}
	if _, ok := i.Launch.Env[ClaudeTokenEnv]; ok {
		t.Errorf("the token reached the record's own map: %v", i.Launch.Env)
	}
}

func TestHarnessPointsClaudeAtThePrivateDirAndHoldsNoToken(t *testing.T) {
	look := func(string) (string, error) { return "/usr/bin/claude", nil }
	i := Info{Session: "s", Settings: "/state/x.settings.json", ConfigDir: "/state/x.claude"}
	got, err := Harness([]string{"claude"}, "claude-sonnet-5-5", i, "hyp", look)
	if err != nil {
		t.Fatal(err)
	}
	if got.Launch.Env[ClaudeConfigEnv] != "/state/x.claude" {
		t.Errorf("env %v", got.Launch.Env)
	}
	b, _ := json.Marshal(got)
	if bytes.Contains(b, []byte(ClaudeTokenEnv)) {
		t.Errorf("the record names the token variable: %s", b)
	}
	// agy has no config dir to point at.
	got, err = Harness([]string{"agy"}, "m", Info{Settings: "s", ConfigDir: "/state/x.claude"}, "hyp", func(string) (string, error) { return "/usr/bin/agy", nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Launch.Env[ClaudeConfigEnv]; ok {
		t.Errorf("an agy lane got %s", ClaudeConfigEnv)
	}
}

func TestSeedClaudeConfigTrustsOnlyTheLanesWorktree(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real", "wt")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "state", "item.claude")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SeedClaudeConfig(dir, filepath.Join(link, "wt")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("dir %v, %v", st, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != ".claude.json" {
		t.Errorf("the directory must hold .claude.json alone, got %v", entries)
	}
	p := filepath.Join(dir, ".claude.json")
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf(".claude.json mode %v", st.Mode().Perm())
	}
	var cfg struct {
		Onboarded bool `json:"hasCompletedOnboarding"`
		Projects  map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	b, _ := os.ReadFile(p)
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	if !cfg.Onboarded || len(cfg.Projects) != 1 || !cfg.Projects[resolved].Trusted {
		t.Errorf("want onboarding done and only %s trusted, got %s", resolved, b)
	}
	// A relaunch reuses the directory and what Claude Code put in it.
	if err := os.WriteFile(filepath.Join(dir, "projects.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SeedClaudeConfig(dir, real); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects.txt")); err != nil {
		t.Errorf("a second seed removed what the lane wrote: %v", err)
	}
	if err := SeedClaudeConfig(dir, ""); err == nil {
		t.Error("an empty worktree must be refused")
	}
}

func TestClaudeConfigDenyNamesTheLanesCredentialsFile(t *testing.T) {
	rule := ClaudeConfigDeny("/home/dana/.local/state/hyperion/acme-widgets/PVTI_x.claude")
	want := "Read(//home/dana/.local/state/hyperion/acme-widgets/PVTI_x.claude/.credentials.json)"
	if rule != want {
		t.Errorf("got %q, want %q", rule, want)
	}
	b, err := ClaudeSettings("/opt/hyp", 1800, "acme-widgets", "PVTI_x", rule)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range s.Permissions.Deny {
		found = found || r == rule
	}
	if !found || len(s.Permissions.Deny) != len(ClaudeDeny())+1 {
		t.Errorf("deny %v", s.Permissions.Deny)
	}
	if d := ClaudeDeny(); len(d) > 0 {
		d[0] = "changed"
		if ClaudeDeny()[0] == "changed" {
			t.Error("ClaudeDeny returns the shared list, not a copy")
		}
	}
}

func TestRemoveStateRemovesThePrivateConfigDir(t *testing.T) {
	jr, err := journal.New(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := jr.File("acme-widgets", "PVTI_x", lanerec.ConfigExt)
	if err != nil {
		t.Fatal(err)
	}
	if err := SeedClaudeConfig(dir, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "projects", "p"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := lanerec.RemoveState(jr, "acme-widgets", "PVTI_x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the config dir is still there: %v", err)
	}
	if err := lanerec.RemoveState(jr, "acme-widgets", "PVTI_x"); err != nil {
		t.Errorf("a second removal: %v", err)
	}
}

// Claude Code does not document the keys in .claude.json that skip onboarding and the folder
// trust prompt (ADR 0021, point 3). When claude is installed, this checks that the installed
// binary still knows each key the seed writes, so a release that renames one fails here and
// not at a prompt in an unattended lane.
func TestSeededKeysAreKnownToTheInstalledClaude(t *testing.T) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not installed")
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	f, err := os.Open(bin)
	if err != nil {
		t.Skip("cannot read claude: ", err)
	}
	defer f.Close()
	want := map[string]bool{"hasCompletedOnboarding": false, "hasTrustDialogAccepted": false, "hasCompletedProjectOnboarding": false}
	r := bufio.NewReaderSize(f, 1<<20)
	buf := make([]byte, 1<<20)
	var tail []byte
	for {
		n, err := r.Read(buf)
		chunk := append(tail, buf[:n]...)
		for k := range want {
			if bytes.Contains(chunk, []byte(k)) {
				want[k] = true
			}
		}
		if keep := 64; len(chunk) > keep {
			tail = append([]byte(nil), chunk[len(chunk)-keep:]...)
		} else {
			tail = append([]byte(nil), chunk...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Skip("cannot read claude: ", err)
		}
	}
	b, _ := ClaudeConfig(t.TempDir())
	for k, found := range want {
		if !bytes.Contains(b, []byte(k)) {
			t.Errorf("the seed no longer writes %s", k)
		}
		if !found {
			t.Errorf("the installed claude does not know %s: the seed in ClaudeConfig is stale", k)
		}
	}
}
