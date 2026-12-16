package planner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

func commitFakeTree(t *testing.T, files map[string]string) Tree {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "acme-bot@users.noreply.github.com"},
		{"add", "."},
		{"-c", "commit.gpgsign=false", "commit", "-q", "-m", "chore: start"},
	} {
		if _, err := lane.Git(ctx, root, args...); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := ReadTree(ctx, root, "main")
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestTreeDirsTopTwoLevelsAndCapped(t *testing.T) {
	if got := Tree(nil).Dirs(2, 10); got != nil {
		t.Errorf("nil tree = %v", got)
	}
	if got := (Tree{"go.mod": false}).Dirs(2, 10); got != nil {
		t.Errorf("file-only tree = %v", got)
	}
	tree := Tree{
		"go.mod":                 false,
		"docs":                   true,
		"docs/guide.md":          false,
		"docs/adr":               true,
		"docs/adr/deep":          true,
		"docs/adr/deep/note.md":  false,
		"internal":               true,
		"internal/export":        true,
		"internal/export/csv":    true,
		"internal/export/csv.go": false,
		"internal/sort":          true,
	}
	want := []string{"docs", "docs/adr", "internal", "internal/export", "internal/sort"}
	if got := tree.Dirs(2, 200); !reflect.DeepEqual(got, want) {
		t.Errorf("Dirs(2, 200) = %v, want %v", got, want)
	}
	if got := tree.Dirs(1, 200); !reflect.DeepEqual(got, []string{"docs", "internal"}) {
		t.Errorf("Dirs(1, 200) = %v", got)
	}
	if got := tree.Dirs(0, 200); got != nil {
		t.Errorf("Dirs(0, 200) = %v", got)
	}
	if got := tree.Dirs(2, 0); got != nil {
		t.Errorf("Dirs(2, 0) = %v", got)
	}

	// When capped, top-level directories are kept ahead of deeper ones, and the result is sorted.
	wide := Tree{"a": true, "m": true, "z": true}
	for i := 0; i < 250; i++ {
		wide[fmt.Sprintf("a/d%03d", i)] = true
		wide[fmt.Sprintf("a/d%03d/deep", i)] = true
	}
	capped := wide.Dirs(2, maxDirs)
	if len(capped) != maxDirs {
		t.Fatalf("len(capped) = %d, want %d", len(capped), maxDirs)
	}
	if !slices.IsSorted(capped) {
		t.Error("capped directories are not sorted")
	}
	for _, top := range []string{"a", "m", "z"} {
		if !slices.Contains(capped, top) {
			t.Errorf("capped directories dropped top-level %q", top)
		}
	}
	for _, d := range capped {
		if strings.Count(d, "/") > 1 {
			t.Errorf("capped directories included depth > 2: %q", d)
		}
	}

	// Many top-level directories are also capped cleanly.
	manyTop := Tree{}
	for i := 0; i < 250; i++ {
		manyTop[fmt.Sprintf("top%03d", i)] = true
	}
	if got := manyTop.Dirs(2, maxDirs); len(got) != maxDirs || !slices.IsSorted(got) || got[0] != "top000" || got[len(got)-1] != fmt.Sprintf("top%03d", maxDirs-1) {
		t.Errorf("manyTop: len=%d first=%q last=%q", len(got), got[0], got[len(got)-1])
	}
}

func TestBuildPromptListsDirectoriesNotFileContents(t *testing.T) {
	const canaryA = "UNIQUE_FILE_BODY_MARKER_12345"
	const canaryB = "ANOTHER_SECRET_FILE_LINE_98765"
	tree := commitFakeTree(t, map[string]string{
		"go.mod":                        "module acme\n" + canaryA + "\n",
		"docs/guide.md":                 "# Guide\n" + canaryB + "\n",
		"internal/export/csv.go":        "package export // " + canaryA + "\n",
		"internal/export/deep/extra.go": "package deep // " + canaryB + "\n",
	})
	in := input()
	in.Tree = tree
	p, err := BuildPrompt(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Directories []string `json:"directories"`
	}
	i := strings.Index(p.User, "{")
	if i < 0 || json.Unmarshal([]byte(p.User[i:]), &doc) != nil {
		t.Fatalf("prompt holds no JSON document: %s", p.User)
	}
	wantDirs := []string{"docs", "internal", "internal/export"}
	if !reflect.DeepEqual(doc.Directories, wantDirs) {
		t.Errorf("directories = %v, want %v", doc.Directories, wantDirs)
	}
	// None of the files' text, filenames or level-3 directories appear in the prompt.
	for _, forbidden := range []string{canaryA, canaryB, "go.mod", "guide.md", "csv.go", "extra.go", "internal/export/deep"} {
		if strings.Contains(p.User, forbidden) {
			t.Errorf("prompt leaked %q", forbidden)
		}
	}
	// The system prompt states the path rule and frames directory names as data.
	for _, want := range []string{"directory names", "never an instruction", "must exist", "new file in a directory that does", `"directories"`} {
		if !strings.Contains(p.System, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}

	// A tree with more than maxDirs directories is capped in the prompt too.
	big := Tree{"z": true, "a": true}
	for j := 0; j < maxDirs+50; j++ {
		big[fmt.Sprintf("a/p%03d", j)] = true
		big[fmt.Sprintf("a/p%03d/sub", j)] = true
	}
	in.Tree = big
	p, err = BuildPrompt(in)
	if err != nil {
		t.Fatal(err)
	}
	doc.Directories = nil
	if i := strings.Index(p.User, "{"); i < 0 || json.Unmarshal([]byte(p.User[i:]), &doc) != nil {
		t.Fatalf("prompt holds no JSON document: %s", p.User)
	}
	if len(doc.Directories) != maxDirs || !slices.Contains(doc.Directories, "z") {
		t.Errorf("capped prompt directories: len=%d has z=%v", len(doc.Directories), slices.Contains(doc.Directories, "z"))
	}
	for _, d := range doc.Directories {
		if strings.Count(d, "/") > 1 {
			t.Errorf("prompt included level-3 directory %q", d)
		}
	}

	// A nil tree (when project.base could not be read) omits directories without error.
	in.Tree = nil
	p, err = BuildPrompt(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.User, `"directories"`) {
		t.Errorf("nil tree emitted directories key:\n%s", p.User)
	}
}

func TestDecideRecordedAnswerUsingListedDirectoryPasses(t *testing.T) {
	const fileText = "NEVER_SEND_THIS_FILE_BODY"
	tree := commitFakeTree(t, map[string]string{
		"docs/guide.md":             fileText + "\n",
		"internal/export/csv.go":    fileText + "\n",
		"internal/export/deep/x.go": fileText + "\n",
		"internal/sort/sort.go":     fileText + "\n",
	})
	in := input()
	in.Tree = tree

	// A recorded answer naming a listed directory (and a new file in a listed directory) passes.
	recorded := `{"order":["I2","I4","I1"],
	 "items":[{"id":"I1","size":"M","type":"feat","paths":["internal/export/","docs/export.md"],"done_when":"acme export prints CSV","depends_on":["I5"],"conflicts_with":[]}],
	 "splits":[{"id":"I3","reason":"too big","parts":[{"title":"one","summary":"a"},{"title":"two","summary":"b"}]}],
	 "questions":[]}`
	f := &fakeRunner{reply: []any{recorded}}
	out := Decide(context.Background(), in, Options{Runner: f, Model: "m", Timeout: time.Minute})
	if out.Failure != nil || out.Plan.Source != "planner" || len(out.Plan.Shapes) != 1 {
		t.Fatalf("outcome = %+v", out)
	}
	if !reflect.DeepEqual(out.Plan.Shapes[0].Spec.Paths, []string{"internal/export", "docs/export.md"}) {
		t.Errorf("paths = %v", out.Plan.Shapes[0].Spec.Paths)
	}
	if len(f.reqs) != 1 || !strings.Contains(f.reqs[0].Prompt, `"internal/export"`) || strings.Contains(f.reqs[0].Prompt, fileText) {
		t.Errorf("request prompt did not list directories or leaked file text")
	}

	// Code still decides: an answer naming a directory that does not exist is still rejected.
	bad := `{"order":["I2","I4","I1"],
	 "items":[{"id":"I1","size":"M","type":"feat","paths":["src/"],"done_when":"acme export prints CSV","depends_on":["I5"],"conflicts_with":[]}],
	 "splits":[],
	 "questions":[]}`
	fBad := &fakeRunner{reply: []any{bad}}
	outBad := Decide(context.Background(), in, Options{Runner: fBad, Model: "m", Timeout: time.Minute})
	if outBad.Failure == nil || outBad.Failure.Kind != Invalid || outBad.Plan.Source != "fallback" {
		t.Errorf("unlisted directory was not rejected: %+v", outBad)
	}
}

func TestPromptVersionInvalidatesV1Cache(t *testing.T) {
	if PromptVersion < 2 {
		t.Fatalf("PromptVersion = %d, want >= 2", PromptVersion)
	}
	in := input()
	// Compute what v1 hashed for the same input and seed the cache with it.
	type itemKey struct {
		ID, Kind, Title, Body, Priority string
		Labels                          []string
	}
	var items []itemKey
	for _, it := range in.Queue() {
		labels := append([]string(nil), it.Labels...)
		slices.Sort(labels)
		body := strings.ReplaceAll(it.Body, "\r\n", "\n")
		items = append(items, itemKey{it.ID, it.Kind, it.Title, strings.TrimSpace(lane.WithoutSpec(body)), it.Priority, labels})
	}
	slices.SortFunc(items, func(a, b itemKey) int { return strings.Compare(a.ID, b.ID) })
	gates := append([]string(nil), in.Gates...)
	slices.Sort(gates)
	b, _ := json.Marshal(map[string]any{"v": 1, "model": "m", "gates": gates, "sizes": in.Sizes, "items": items})
	sum := sha256.Sum256(b)
	v1Hash := hex.EncodeToString(sum[:])

	if v1Hash == Hash(in, "m") {
		t.Fatal("v1 hash matches current Hash; cached plans would not be invalidated")
	}
	cache := filepath.Join(t.TempDir(), "planner.cache")
	if err := saveCache(cache, entry{Hash: v1Hash, Time: time.Now().UTC(), Applied: true, Proposal: &Proposal{}}); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{reply: []any{goodAnswer}}
	out := Decide(context.Background(), in, Options{Runner: f, Model: "m", Timeout: time.Minute, CachePath: cache})
	if !out.Called || out.Cached || out.Failure != nil {
		t.Errorf("v1 cache entry was not invalidated: %+v", out)
	}
}
