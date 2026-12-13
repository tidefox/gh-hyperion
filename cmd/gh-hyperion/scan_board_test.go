package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// withScan adds commands.scan to the adapter of a project made by project().
func withScan(t *testing.T, root, scan string) {
	t.Helper()
	text := goodAdapter + "scan = " + strconv.Quote(scan) + "\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

const blockScan = `cat > /dev/null; echo "has a secret" >&2; exit 1`

// A draft put on the board is text someone wrote, on its way to GitHub: the filter sees the
// title and the body before the board is even opened.
func TestBoardAddScansTheDraft(t *testing.T) {
	s, sub := boardEnv(t)
	root := filepath.Join(sub, "..", "..")
	withScan(t, root, logScan)
	s.On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json")
	body := writeText(t, "Cover the adapter.")
	if code, _, errb := hyp("board", "add", "--title", "Write the docs", "--body-file", body, "-C", sub); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if got := readFile(t, filepath.Join(root, "scan.log")); got != "[issue_title] Write the docs\n[issue_body] Cover the adapter.\n" {
		t.Errorf("the scan saw %q", got)
	}

	withScan(t, root, blockScan)
	n := len(s.Requests())
	code, _, errb := hyp("board", "add", "--title", "Write the docs", "--body-file", body, "-C", sub)
	if code != 1 || !strings.Contains(errb, "commands.scan stopped the issue_title") || !strings.Contains(errb, "has a secret") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if len(s.Requests()) != n {
		t.Errorf("a stopped draft reached the board: %v", s.Ops()[n:])
	}
}

// Converting a draft sends its text to a repository as an issue: the filter sees what is on
// the board, and an item that is already an issue is not scanned.
func TestBoardConvertScansTheDraft(t *testing.T) {
	s, sub := boardEnv(t)
	root := filepath.Join(sub, "..", "..")
	withScan(t, root, blockScan)
	s.On("Repo", "repo.json").On("Convert", "convert.json")
	code, _, errb := hyp("board", "convert", "PVTI_lADOacme0001", "--repo", "acme/widgets", "-C", sub)
	if code != 1 || !strings.Contains(errb, "commands.scan stopped the issue_title") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, op := range s.Ops() {
		if op == "Convert" {
			t.Fatal("a stopped draft was converted")
		}
	}

	withScan(t, root, logScan)
	if code, _, errb = hyp("board", "convert", "PVTI_lADOacme0001", "--repo", "acme/widgets", "-C", sub); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if got := readFile(t, filepath.Join(root, "scan.log")); !strings.HasPrefix(got, "[issue_title] Add widget export\n[issue_body] ") {
		t.Errorf("the scan saw %q", got)
	}
	os.Remove(filepath.Join(root, "scan.log"))
	if code, _, _ = hyp("board", "convert", "acme/widgets#12", "--repo", "acme/widgets", "-C", sub); code != 1 {
		t.Fatalf("an issue was converted: code %d", code)
	}
	if _, err := os.Stat(filepath.Join(root, "scan.log")); err == nil {
		t.Error("an item that is already an issue was scanned")
	}
}

// A claim turns a draft into an issue first; the filter sees the draft before that, and a
// draft it stops stays Ready, with nothing written.
func TestClaimScansTheDraftBeforeConverting(t *testing.T) {
	adapterText := strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "make clean"`+"\nscan = "+strconv.Quote(blockScan), 1)
	e := newClaimEnv(t, adapterText, "claim-items.json", writeOps)
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "is still Ready") || !strings.Contains(errb, "commands.scan stopped the issue_title") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("a stopped draft was written to the board: %v", w)
	}

	adapterText = strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "make clean"`+"\nscan = "+strconv.Quote(logScan), 1)
	e = newClaimEnv(t, adapterText, "claim-items.json", writeOps)
	if code, _, errb = hyp("claim", "-C", e.root); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if got := readFile(t, filepath.Join(e.root, "scan.log")); !strings.HasPrefix(got, "[issue_title] feat(export): Add widget export\n[issue_body] Body text.") {
		t.Errorf("the scan saw %q", got)
	}
	if got := e.writes(); len(got) == 0 || got[0] != "Convert" {
		t.Errorf("writes %v", got)
	}
}
