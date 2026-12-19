package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// scanAdapterFile is an adapter text whose commands.scan is scan.
func scanAdapterFile(scan string) string {
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	if scan != "" {
		toml += "scan = " + strconv.Quote(scan) + "\n"
	}
	return toml
}

func parseScanAdapter(t *testing.T, scan string) *adapter.Adapter {
	t.Helper()
	a, err := adapter.Parse([]byte(scanAdapterFile(scan)), "/x/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestScanTextRunsTheProjectsCommand(t *testing.T) {
	root := t.TempDir()
	a := parseScanAdapter(t, `cat > text.txt; printf %s "$HYPERION_SCAN_KIND" > kind.txt; pwd > pwd.txt; env > env.txt`)
	t.Setenv("GH_TOKEN", "t1")
	t.Setenv("GITHUB_TOKEN", "t2")
	t.Setenv("HYPERION_APP_ID", "t3")
	t.Setenv("HYPERION_APP_KEY", "t4")
	t.Setenv("HYPERION_BOARD_TOKEN", "t5")
	t.Setenv("HYPERION_SCAN_KIND", "stale")
	t.Setenv("KEEP_ME", "yes")

	text := "Closes acme/widgets#3\nnaïve ✓ text, no trailing newline"
	for _, kind := range []string{"pr_title", "pr_body", "issue_title", "issue_body", "comment"} {
		if err := scanText(context.Background(), root, a, kind, text); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if got := readFile(t, filepath.Join(root, "text.txt")); got != text {
			t.Errorf("%s: stdin was %q, want %q", kind, got, text)
		}
		if got := readFile(t, filepath.Join(root, "kind.txt")); got != kind {
			t.Errorf("HYPERION_SCAN_KIND = %q, want %q", got, kind)
		}
	}
	wantRoot, _ := filepath.EvalSymlinks(root)
	if got := strings.TrimSpace(readFile(t, filepath.Join(root, "pwd.txt"))); got != wantRoot {
		t.Errorf("ran in %q, want the project root %q", got, wantRoot)
	}
	env := readFile(t, filepath.Join(root, "env.txt"))
	for _, v := range []string{"GH_TOKEN=", "GITHUB_TOKEN=", "HYPERION_APP_ID=", "HYPERION_APP_KEY=", "HYPERION_BOARD_TOKEN="} {
		if strings.Contains(env, v) {
			t.Errorf("the scan saw %s", v)
		}
	}
	if !strings.Contains(env, "KEEP_ME=yes") {
		t.Error("the scan lost the rest of the environment")
	}
}

func TestScanTextStopsOnFailureAndTimeout(t *testing.T) {
	root := t.TempDir()
	a := parseScanAdapter(t, `echo "found a key" >&2; exit 3`)
	err := scanText(context.Background(), root, a, "issue_body", "x")
	if err == nil || !strings.Contains(err.Error(), "commands.scan stopped the issue_body") ||
		!strings.Contains(err.Error(), "exit code 3") || !strings.Contains(err.Error(), "found a key") {
		t.Fatalf("err %v", err)
	}

	old := scanTimeout
	scanTimeout = 200 * time.Millisecond
	defer func() { scanTimeout = old }()
	start := time.Now()
	err = scanText(context.Background(), root, parseScanAdapter(t, "sleep 20"), "comment", "x")
	if err == nil || !strings.Contains(err.Error(), "did not finish within") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the timeout did not stop the scan")
	}
}

func TestScanTextPassesWithoutAFilter(t *testing.T) {
	ctx := context.Background()
	if err := scanText(ctx, t.TempDir(), nil, "comment", "x"); err != nil {
		t.Errorf("no adapter: %v", err)
	}
	if err := scanText(ctx, t.TempDir(), parseScanAdapter(t, ""), "comment", "x"); err != nil {
		t.Errorf("no scan key: %v", err)
	}
	if err := scanText(ctx, t.TempDir(), parseScanAdapter(t, "true"), "tweet", "x"); err == nil {
		t.Error("an unknown kind passed")
	}
}

// scanLane is a lane whose project (a main checkout, apart from the worktree) sets scan.
func scanLane(t *testing.T, scan string) (laneDir, root string, api *fakeAPI) {
	t.Helper()
	laneDir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(scanAdapterFile(scan)), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: root}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	passHead(t, jr, rec.Project, rec.Item, laneDir)
	return laneDir, root, api
}

// A passing scan sees the title and then the body, as they will be sent, in the project's
// main checkout; and the push goes on as before.
func TestPushScansTitleAndBody(t *testing.T) {
	laneDir, root, api := scanLane(t, `cat >> scan.log; printf '\n--%s--\n' "$HYPERION_SCAN_KIND" >> scan.log`)
	body := filepath.Join(t.TempDir(), "body.md")
	os.WriteFile(body, []byte("Adds a widget."), 0o644)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir, "--body-file", body}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	want := "feat: add a widget\n--pr_title--\nAdds a widget.\n--pr_body--\n"
	if got := readFile(t, filepath.Join(root, "scan.log")); got != want {
		t.Fatalf("scan saw %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(laneDir, "scan.log")); err == nil {
		t.Error("the scan ran in the worktree")
	}
	if api.created["title"] != "feat: add a widget" || api.created["body"] != "Adds a widget." {
		t.Errorf("created %v", api.created)
	}
}

// A scan that stops the title or the body stops the push before any token exists: nothing is
// pushed and nothing posted. The lane's own copy of the adapter cannot turn the scan off.
func TestPushStopsWhenTheScanFails(t *testing.T) {
	for _, c := range []struct{ name, scan, kind string }{
		{"title", `echo "title has a secret" >&2; exit 1`, "pr_title"},
		{"body", `[ "$HYPERION_SCAN_KIND" = pr_body ] && { echo "body has a secret" >&2; exit 1; }; exit 0`, "pr_body"},
	} {
		t.Run(c.name, func(t *testing.T) {
			laneDir, _, api := scanLane(t, c.scan)
			os.WriteFile(filepath.Join(laneDir, ".hyperion.toml"), []byte(scanAdapterFile("true")), 0o644)
			var out, errb bytes.Buffer
			if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
				t.Fatalf("code %d, want 1\nout: %s", code, &out)
			}
			if !strings.Contains(errb.String(), "commands.scan stopped the "+c.kind) || !strings.Contains(errb.String(), "has a secret") {
				t.Errorf("err %q", &errb)
			}
			if len(api.perms) != 0 || api.revoked != 0 || api.created != nil {
				t.Errorf("a token was minted (%v), or a pull request opened (%v)", api.perms, api.created)
			}
			if got := gitIn(t, laneDir, "for-each-ref", "refs/remotes/origin/feat/x"); got != "" {
				t.Errorf("the branch was pushed: %q", got)
			}
		})
	}
}

// A push that opens no pull request, and a project with no scan, run nothing.
func TestPushWithoutScanOrWithNoPR(t *testing.T) {
	laneDir, root, api := scanLane(t, "echo ran > scan.log; exit 1")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 0 {
		t.Fatalf("--no-pr: code %d, err %q", code, &errb)
	}
	if _, err := os.Stat(filepath.Join(root, "scan.log")); err == nil {
		t.Error("--no-pr ran the scan")
	}
	if len(api.perms) != 1 {
		t.Errorf("tokens %v", api.perms)
	}

	laneDir, _, _ = scanLane(t, "")
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("no scan key: code %d, err %q", code, &errb)
	}
}

// Outside a lane the adapter is the repository's at -C.
func TestPushOutsideALaneScansWithTheRepositorysAdapter(t *testing.T) {
	repo, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	os.WriteFile(filepath.Join(repo, ".hyperion.toml"), []byte(scanAdapterFile("exit 7")), 0o644)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", repo}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "exit code 7") {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if len(api.perms) != 0 {
		t.Errorf("tokens %v", api.perms)
	}
}

// An adapter that cannot be read leaves unknown whether a filter is set, so nothing is sent.
// (In a lane, commands.pre_pr reads the same adapter first and stops the push.)
func TestPushStopsWhenTheAdapterIsUnreadable(t *testing.T) {
	repo, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	os.WriteFile(filepath.Join(repo, ".hyperion.toml"), []byte("not toml ["), 0o644)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", repo}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "commands.scan cannot be read") {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if len(api.perms) != 0 {
		t.Errorf("tokens %v", api.perms)
	}
}

// The needs-you line is scanned as a comment before it is posted. A line the scan stops is
// not posted: the item has moved, the journal says so, and a later call posts the line.
func TestNeedsYouScansItsLine(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	root := filepath.Join(sub, "..", "..")
	scan := `cat > scan.txt; printf %s "$HYPERION_SCAN_KIND" > scan.kind; [ ! -e block ] || { echo "blocked by the scan" >&2; exit 1; }`
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(goodAdapter+"scan = "+strconv.Quote(scan)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "block"), nil, 0o644)

	code, _, errb := hyp("needs-you", "-C", sub, "--kind", "choked", "--reason", "frozen", "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "commands.scan stopped the comment") || !strings.Contains(errb, "blocked by the scan") ||
		!strings.Contains(errb, "is in Needs you, but its line was not posted") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if len(gh.comments) != 0 {
		t.Fatalf("a stopped line was posted: %q", gh.comments)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	if len(es) != 1 || es[0].Fields["commented"] != false {
		t.Fatalf("journal %+v", es)
	}

	s.On("Items", "foreman-items-needsyou.json")
	os.Remove(filepath.Join(root, "block"))
	if code, _, errb = hyp("needs-you", "-C", sub, "--kind", "choked", "--reason", "frozen", "PVTI_claim0102"); code != 0 {
		t.Fatalf("retry: code %d, err %q", code, errb)
	}
	if len(gh.comments) != 1 {
		t.Fatalf("comments %q", gh.comments)
	}
	if got, want := readFile(t, filepath.Join(root, "scan.txt")), "hyperion: needs you (lane 2): choked: frozen"; got != want {
		t.Errorf("the scan saw %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(root, "scan.kind")); got != "comment" {
		t.Errorf("kind %q", got)
	}
}
