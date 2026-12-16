package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/push"
)

// fakeGh is a gh that records its arguments and environment, then behaves as asked:
// FAKE_EXIT is its exit code, FAKE_SLEEP makes it wait to be signalled.
func fakeGh(t *testing.T) (out string) {
	t.Helper()
	dir := t.TempDir()
	out = filepath.Join(dir, "rec")
	script := filepath.Join(dir, "gh")
	body := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_OUT.args"
env > "$FAKE_OUT.env"
ls -A "$GH_CONFIG_DIR" > "$FAKE_OUT.config" 2>&1 || echo missing > "$FAKE_OUT.config"
pwd > "$FAKE_OUT.pwd"
echo hello-from-gh
if [ -n "$FAKE_SLEEP" ]; then : > "$FAKE_OUT.started"; exec sleep 30; fi
exit ${FAKE_EXIT:-0}
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	old := ghBin
	ghBin = script
	t.Cleanup(func() { ghBin = old })
	t.Setenv("FAKE_OUT", out)
	return out
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func writeGhAdapter(t *testing.T, dir string) {
	t.Helper()
	const body = "[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGhRunsWithAReadOnlyTokenForOneProcess(t *testing.T) {
	lane, _, api := setup(t)
	writeGhAdapter(t, lane)
	rec := fakeGh(t)
	// What a script's own environment might hold, and gh must not get.
	t.Setenv("GH_TOKEN", "parent-token")
	t.Setenv("GH_DEBUG", "api")
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GITHUB_TOKEN", "parent-token-2")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "parent-token-3")
	t.Setenv("DEBUG", "1")
	t.Setenv("KEEP_ME", "yes")
	// A gh config of this user could route gh's requests through a socket of its own
	// (http_unix_socket) and so read the token; gh must not read it.
	t.Setenv("GH_CONFIG_DIR", t.TempDir())

	var out, errb bytes.Buffer
	// -R is absent: the repository is origin of -C.
	code := run([]string{"gh", "-C", lane, "--", "pr", "view", "5", "--json", "title"}, &out, &errb)
	if code != 0 {
		t.Fatalf("code %d, err %s", code, &errb)
	}
	if got := out.String(); got != "hello-from-gh\n" {
		t.Fatalf("gh's output did not pass through: %q", got)
	}
	if got, want := readLines(t, rec+".args"), []string{"pr", "view", "5", "--json", "title"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("gh got %q, want %q", got, want)
	}
	env := map[string]string{}
	for _, l := range readLines(t, rec+".env") {
		k, v, _ := strings.Cut(l, "=")
		env[k] = v
	}
	for k, want := range map[string]string{"GH_TOKEN": fakeToken, "GH_HOST": "github.com", "GH_REPO": "acme/widgets",
		"GH_PROMPT_DISABLED": "1", "GH_NO_UPDATE_NOTIFIER": "1", "KEEP_ME": "yes"} {
		if env[k] != want {
			t.Errorf("gh's %s = %q, want %q", k, env[k], want)
		}
	}
	for _, k := range []string{"GH_DEBUG", "GITHUB_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "DEBUG", "HYPERION_APP_ID", "HYPERION_APP_KEY"} {
		if v, ok := env[k]; ok {
			t.Errorf("gh got %s=%q", k, v)
		}
	}
	if cfg := env["GH_CONFIG_DIR"]; cfg == "" || cfg == os.Getenv("GH_CONFIG_DIR") {
		t.Errorf("gh's GH_CONFIG_DIR = %q, want a fresh directory of hyp's", cfg)
	} else if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Errorf("gh's config directory %s outlived gh: %v", cfg, err)
	}
	if got := readLines(t, rec+".config"); len(got) != 1 || got[0] != "" {
		t.Errorf("gh's config directory was not empty: %q", got)
	}
	if got := readLines(t, rec+".pwd")[0]; got != realPath(t, lane) {
		t.Errorf("gh ran in %q, want %q", got, lane)
	}

	want := []map[string]any{{"pull_requests": "read", "checks": "read", "statuses": "read", "contents": "read", "metadata": "read", "actions": "read"}}
	if !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("tokens minted with %v, want %v", api.perms, want)
	}
	if api.revoked != 1 {
		t.Fatalf("revoked %d of 1 token", api.revoked)
	}
	// The token lives in the child only.
	if os.Getenv("GH_TOKEN") != "parent-token" {
		t.Error("hyp changed its own GH_TOKEN")
	}
	if strings.Contains(out.String()+errb.String(), fakeToken) {
		t.Fatal("the token reached the output")
	}
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestGhExitCodeIsGhsAndTheTokenIsStillRevoked(t *testing.T) {
	lane, _, api := setup(t)
	writeGhAdapter(t, lane)
	fakeGh(t)
	t.Setenv("FAKE_EXIT", "3")
	var out, errb bytes.Buffer
	if code := run([]string{"gh", "-C", lane, "-R", "acme/widgets", "--", "issue", "list"}, &out, &errb); code != 3 {
		t.Fatalf("code %d, want gh's 3 (err %s)", code, &errb)
	}
	want := []map[string]any{{"issues": "read", "metadata": "read"}}
	if !reflect.DeepEqual(api.perms, want) || api.revoked != 1 {
		t.Fatalf("perms %v revoked %d, want %v and 1", api.perms, api.revoked, want)
	}
}

func TestGhMissingBinaryRevokes(t *testing.T) {
	lane, _, api := setup(t)
	writeGhAdapter(t, lane)
	old := ghBin
	ghBin = filepath.Join(t.TempDir(), "no-such-gh")
	t.Cleanup(func() { ghBin = old })
	var out, errb bytes.Buffer
	if code := run([]string{"gh", "-C", lane, "-R", "acme/widgets", "--", "repo", "view"}, &out, &errb); code != 127 {
		t.Fatalf("code %d, err %s", code, &errb)
	}
	if api.revoked != 1 {
		t.Fatalf("revoked %d of 1 token", api.revoked)
	}
}

func TestGhInterruptRevokes(t *testing.T) {
	lane, _, api := setup(t)
	writeGhAdapter(t, lane)
	rec := fakeGh(t)
	t.Setenv("FAKE_SLEEP", "1")
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(rec + ".started"); err == nil {
				syscall.Kill(os.Getpid(), syscall.SIGINT)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out, errb bytes.Buffer
	code := run([]string{"gh", "-C", lane, "-R", "acme/widgets", "--", "run", "list"}, &out, &errb)
	if code != 128+int(syscall.SIGINT) {
		t.Fatalf("code %d, want 130 (err %s)", code, &errb)
	}
	if api.revoked != 1 {
		t.Fatalf("revoked %d of 1 token after an interrupt", api.revoked)
	}
}

func TestGhRefusals(t *testing.T) {
	lane, _, api := setup(t)
	writeGhAdapter(t, lane)
	rec := fakeGh(t)
	for _, c := range []string{
		"auth status", "auth token", "pr create", "pr merge 5", "pr review 5", "issue create", "issue close 5",
		"repo delete", "repo view --hostname=ghe.example.com", "run rerun 1", "secret list", "workflow run ci.yml",
		"label create x", "release create v1", "pr", "pr --help", "--version", "extension list", "alias list",
		"pr view 5 --hostname ghe.example.com", "pr view 5 --hostname=ghe.example.com",
		"pr view 5 -R other/repo", "pr view 5 -Rother/repo", "pr view 5 --repo other/repo", "pr view 5 --repo=other/repo",
		"pr view 5 -R",
		"pr view https://github.com/other/repo/pull/5", "pr view https://ghe.example.com/acme/widgets/pull/5",
		"api", "api -X POST repos/acme/widgets/issues", "api -XPOST repos/acme/widgets/issues",
		"api --method POST x", "api --method=post x", "api --method=DELETE x", "api -X=PUT x", "api -X PATCH x",
		"api -f title=x repos/acme/widgets/issues", "api -ftitle=x x", "api -F title=x x", "api --field title=x x",
		"api --raw-field title=x x", "api --input body.json x", "api --input=body.json x",
		"api graphql", "api /graphql", "api GraphQL -f query=x", "api graphql?x=1",
		"api https://example.com/x", "api --hostname ghe.example.com x", "api x --hostname=ghe.example.com",
		"api -H X-HTTP-Method-Override:DELETE x",
		"api repos/x -R other/repo",
	} {
		var out, errb bytes.Buffer
		args := append([]string{"gh", "-C", lane, "-R", "acme/widgets", "--"}, strings.Fields(c)...)
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%q: code %d, want 2", c, code)
		}
		if !strings.Contains(errb.String(), "refused") {
			t.Errorf("%q: the message does not say it was refused: %q", c, &errb)
		}
	}
	if len(api.perms) != 0 || api.revoked != 0 {
		t.Fatalf("a refusal minted %d tokens and revoked %d", len(api.perms), api.revoked)
	}
	if _, err := os.Stat(rec + ".args"); err == nil {
		t.Fatal("gh ran for a refused command")
	}
}

func TestGhUsage(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"gh"},
		{"gh", "pr", "view", "5"}, // no --
		{"gh", "-R", "acme/widgets", "--"},
		{"gh", "-R", "acme/widgets", "pr", "--", "view"},
		{"gh", "-R", "not-a-repo", "--", "pr", "view"},
		{"gh", "-R", "acme/..", "--", "pr", "view"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%q: code %d, want 2", args, code)
		}
	}
}

func TestGhCheckPermissions(t *testing.T) {
	repo := push.Remote{Owner: "acme", Repo: "widgets"}
	pr := read("pull_requests", "checks", "statuses", "contents", "actions", "metadata")
	issues := read("issues", "metadata")
	actions := read("actions", "metadata")
	contents := read("contents", "metadata")
	all := read("pull_requests", "checks", "statuses", "contents", "issues", "actions", "metadata")
	for c, want := range map[string]map[string]string{
		"pr view 5":                                      pr,
		"pr list --state all":                            pr,
		"pr checks 5 --watch":                            pr,
		"pr diff 5":                                      pr,
		"pr status":                                      pr,
		"pr view 5 -R acme/widgets":                      pr,
		"pr view 5 --repo=Acme/Widgets":                  pr,
		"pr view 5 -R github.com/acme/widgets":           pr,
		"pr view https://github.com/acme/widgets/pull/5": pr,
		"issue view 3":                                   issues,
		"issue list":                                     issues,
		"issue status":                                   issues,
		"label list":                                     issues,
		"run list":                                       actions,
		"run download 9":                                 actions,
		"run view 9":                                     read("actions", "checks", "metadata"),
		"workflow list":                                  actions,
		"workflow view ci.yml":                           actions,
		"workflow view ci.yml --yaml":                    read("actions", "contents", "metadata"),
		"workflow view ci.yml -y":                        read("actions", "contents", "metadata"),
		"release list":                                   contents,
		"release view v1":                                contents,
		"repo view":                                      contents,
		"api repos/acme/widgets/pulls":                   all,
		"api /repos/acme/widgets/pulls -X GET":           all,
		"api -XGET repos/x":                              all,
		"api --method=get repos/x":                       all,
		"api --method get repos/x --jq .a":               all,
		"api -H Accept:application/vnd.github+json repos/x --paginate": all,
		"api graphql-not-really/x":                                     all,
	} {
		got, err := ghCheck(strings.Fields(c), repo)
		if err != nil {
			t.Errorf("%q: %v", c, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: perms %v, want %v", c, got, want)
		}
		for name, level := range got {
			if level != "read" {
				t.Errorf("%q: %s is %s, not read", c, name, level)
			}
		}
	}
}
