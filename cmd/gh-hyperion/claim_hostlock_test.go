package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// fakeRefs is GitHub's references and annotated tag objects, as far as claim locks use them:
// a name is created once (422 the second time), and everything else works as the REST API
// does. It stands in for several hosts, which differ only in their state directory.
type fakeRefs struct {
	mu         sync.Mutex
	refs       map[string]string // full name -> tag sha
	tags       map[string]string // tag sha -> message
	n          int
	failCreate bool // POST /git/refs answers 500
	failDelete bool // DELETE /git/refs answers 500
}

func newFakeRefs() *fakeRefs {
	return &fakeRefs{refs: map[string]string{}, tags: map[string]string{}}
}

// plant is another host's claim lock, made as that host made it.
func (f *fakeRefs) plant(item, host string, age time.Duration) {
	f.plantAt(item, host, time.Now().Add(-age))
}

// plantAt is plant with the time the lock was made.
func (f *fakeRefs) plantAt(item, host string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msg, _ := json.Marshal(claimLock{Project: "acme-widgets", Item: item, Host: host, Time: at.UTC().Format(time.RFC3339)})
	f.n++
	sha := fmt.Sprintf("%040x", f.n)
	f.tags[sha] = string(msg)
	f.refs[claimRef(item)] = sha
}

func (f *fakeRefs) has(item string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.refs[claimRef(item)]
	return ok
}

// holder is the lock's host, or "" when there is none.
func (f *fakeRefs) holder(t *testing.T, item string) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	sha, ok := f.refs[claimRef(item)]
	if !ok {
		return ""
	}
	var c claimLock
	if err := json.Unmarshal([]byte(f.tags[sha]), &c); err != nil {
		t.Fatalf("lock %s: %v in %q", item, err, f.tags[sha])
	}
	return c.Host
}

func (f *fakeRefs) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for r := range f.refs {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func (f *fakeRefs) serve(w http.ResponseWriter, r *http.Request, prefix string) bool {
	if f == nil || !strings.HasPrefix(r.URL.Path, prefix+"/git/") || strings.HasPrefix(r.URL.Path, prefix+"/git/trees/") {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rest := strings.TrimPrefix(r.URL.Path, prefix+"/git/")
	reply := func(code int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		io.WriteString(w, body)
	}
	switch {
	case r.Method == http.MethodPost && rest == "tags":
		var in struct{ Tag, Message, Object, Type string }
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &in)
		f.n++
		sha := fmt.Sprintf("%040x", f.n)
		f.tags[sha] = in.Message
		out, _ := json.Marshal(map[string]string{"sha": sha, "tag": in.Tag, "message": in.Message})
		reply(http.StatusCreated, string(out))
	case r.Method == http.MethodPost && rest == "refs":
		var in struct{ Ref, SHA string }
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &in)
		switch _, taken := f.refs[in.Ref]; {
		case f.failCreate:
			reply(http.StatusInternalServerError, `{"message":"injected failure"}`)
		case taken:
			reply(http.StatusUnprocessableEntity, `{"message":"Reference already exists"}`)
		default:
			f.refs[in.Ref] = in.SHA
			reply(http.StatusCreated, fmt.Sprintf(`{"ref":%q,"object":{"sha":%q,"type":"tag"}}`, in.Ref, in.SHA))
		}
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "ref/"):
		name := "refs/" + strings.TrimPrefix(rest, "ref/")
		if sha, ok := f.refs[name]; ok {
			reply(http.StatusOK, fmt.Sprintf(`{"ref":%q,"object":{"sha":%q,"type":"tag"}}`, name, sha))
		} else {
			reply(http.StatusNotFound, `{"message":"Not Found"}`)
		}
	case r.Method == http.MethodDelete && strings.HasPrefix(rest, "refs/"):
		name := "refs/" + strings.TrimPrefix(rest, "refs/")
		if _, ok := f.refs[name]; f.failDelete {
			reply(http.StatusInternalServerError, `{"message":"injected failure"}`)
		} else if !ok {
			reply(http.StatusUnprocessableEntity, `{"message":"Reference does not exist"}`)
		} else {
			delete(f.refs, name)
			w.WriteHeader(http.StatusNoContent)
		}
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "matching-refs/"):
		match := "refs/" + strings.TrimPrefix(rest, "matching-refs/")
		var out []map[string]any
		for name, sha := range f.refs {
			if strings.HasPrefix(name, match) {
				out = append(out, map[string]any{"ref": name, "object": map[string]string{"sha": sha, "type": "tag"}})
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i]["ref"].(string) < out[j]["ref"].(string) })
		b, _ := json.Marshal(out)
		if out == nil {
			b = []byte("[]")
		}
		reply(http.StatusOK, string(b))
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "tags/"):
		sha := strings.TrimPrefix(rest, "tags/")
		if msg, ok := f.tags[sha]; ok {
			out, _ := json.Marshal(map[string]string{"sha": sha, "tag": "hyperion-claim", "message": msg})
			reply(http.StatusOK, string(out))
		} else {
			reply(http.StatusNotFound, `{"message":"Not Found"}`)
		}
	default:
		reply(http.StatusNotFound, fmt.Sprintf(`{"message":"unhandled %s %s"}`, r.Method, r.URL.Path))
	}
	return true
}

// asHost makes the commands that follow run as another host: one more state directory, and so
// one more host ID, which it returns. The board and GitHub are the same.
func asHost(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	return thisHost(t)
}

// thisHost is the host ID the commands run now would use, made as the first claim makes it.
func thisHost(t *testing.T) string {
	t.Helper()
	root := filepath.Join(os.Getenv("XDG_STATE_HOME"), "hyperion")
	id, err := hostID(root)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

const lockedItem = "PVTI_claim0102"

func TestTwoHostsClaimingOneItemGiveOneLaneAndTheLoserNamesTheWinner(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	refs := e.ctxAPI.refs
	hostA := thisHost(t)

	if code, _, errb := hyp("claim", "-C", e.root, lockedItem); code != 0 {
		t.Fatalf("host A: code %d, stderr %q", code, errb)
	}
	if got := refs.holder(t, lockedItem); got != hostA {
		t.Fatalf("the lock's host = %q, want host A %q", got, hostA)
	}
	writes := e.writes()

	hostB := asHost(t)
	if hostB == hostA {
		t.Fatal("two state directories gave one host ID")
	}
	code, out, errb := hyp("claim", "-C", e.root, lockedItem)
	if code != 1 || out != "" {
		t.Fatalf("host B: code %d, stdout %q, stderr %q; want a refusal", code, out, errb)
	}
	if !strings.Contains(errb, "host "+hostA) || !strings.Contains(errb, "another host") {
		t.Errorf("the loser's message does not name the winner %q: %s", hostA, errb)
	}
	if got := e.writes(); strings.Join(got, ",") != strings.Join(writes, ",") {
		t.Errorf("host B wrote to the board: %v, after host A's %v", got, writes)
	}
	if got := refs.holder(t, lockedItem); got != hostA {
		t.Errorf("host B took over the lock: now %q", got)
	}
	// One lane: the winner's worktree and nothing else for this item.
	wts, _ := filepath.Glob(filepath.Join(e.wd, "acme-widgets-*"))
	if len(wts) != 1 {
		t.Errorf("worktrees = %v, want exactly the winner's", wts)
	}
	if es, _ := e.jr.Read("acme-widgets", lockedItem); len(es) == 0 {
		t.Error("host A's claim was not journaled")
	}
}

func TestABareClaimThatLosesTheRaceTakesTheNextReadyItem(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	e.ctxAPI.refs.plant(lockedItem, "otherhost", 0)

	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}
	if info.Item == lockedItem || info.Item == "" {
		t.Fatalf("claimed %q, want the next Ready item after the one another host holds", info.Item)
	}
	if !strings.Contains(errb, "passed over") || !strings.Contains(errb, "host otherhost") {
		t.Errorf("stderr does not say who holds the first item: %s", errb)
	}
	if got := e.ctxAPI.refs.holder(t, lockedItem); got != "otherhost" {
		t.Errorf("the other host's lock = %q, want it left alone", got)
	}
	t.Logf("claimed %s; locks %v; stderr %s", info.Item, e.ctxAPI.refs.names(), errb)
	if got, want := e.ctxAPI.refs.holder(t, info.Item), thisHost(t); got != want {
		t.Errorf("the claimed item's lock host = %q, want %q", got, want)
	}
}

func TestAClaimOnlyBreaksALockOlderThanFifteenMinutes(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	e.ctxAPI.refs.plant(lockedItem, "otherhost", 14*time.Minute)
	code, out, errb := hyp("claim", "-C", e.root, lockedItem)
	if code != 1 || !strings.Contains(errb, "host otherhost") {
		t.Fatalf("a 14 minute lock: code %d, stdout %q, stderr %q; want it respected", code, out, errb)
	}
	if got := e.ctxAPI.refs.holder(t, lockedItem); got != "otherhost" {
		t.Errorf("lock host = %q, want it left alone", got)
	}

	e.ctxAPI.refs.plant(lockedItem, "deadhost", 16*time.Minute)
	code, out, errb = hyp("claim", "-C", e.root, lockedItem)
	if code != 0 {
		t.Fatalf("a 16 minute lock: code %d, stdout %q, stderr %q; want it broken", code, out, errb)
	}
	if !strings.Contains(errb, "broke a stale claim lock") || !strings.Contains(errb, "deadhost") {
		t.Errorf("stderr does not say a lock was broken: %s", errb)
	}
	if got, want := e.ctxAPI.refs.holder(t, lockedItem), thisHost(t); got != want {
		t.Errorf("lock host = %q, want the claim's own %q", got, want)
	}
	es, _ := e.jr.Read("acme-widgets", lockedItem)
	var broken bool
	for _, en := range es {
		if en.Kind == lanerec.KindLockBroken && en.Fields["host"] == "deadhost" {
			broken = true
		}
	}
	if !broken {
		t.Errorf("no lock_broken line in the journal: %+v", es)
	}
}

func TestAClaimThatCannotTakeItsLockRefusesBeforeAnyWrite(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	e.ctxAPI.refs.failCreate = true
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 1 || out != "" || !strings.Contains(errb, "claim lock for") {
		t.Fatalf("code %d, stdout %q, stderr %q; want a refusal naming the lock", code, out, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("board writes after a refused lock: %v", w)
	}
	if n := e.ctxAPI.refs.names(); len(n) != 0 {
		t.Errorf("locks left behind: %v", n)
	}
}

func TestAClaimThatFailsAfterItsLockDropsTheLock(t *testing.T) {
	// The board takes the draft's conversion but not the lane, so the claim fails once it has
	// the lock, and takes its worktree back.
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo.json").On("Convert", "claim-convert.json").OnRaw("SetField", http.StatusBadGateway, `{"message":"Bad Gateway"}`)
	})
	code, out, errb := hyp("claim", "-C", e.root, lockedItem)
	if code != 1 || out != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want a failed claim", code, out, errb)
	}
	if e.ctxAPI.refs.has(lockedItem) {
		t.Error("the failed claim left its lock on GitHub")
	}
	if !strings.Contains(errb, "claim was undone") {
		t.Errorf("the claim did not fail after taking its lock: %s", errb)
	}
}

func TestLaneDoneDropsTheClaimLock(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	refs := e.ctxAPI.refs
	if !refs.has(lockedItem) {
		t.Fatalf("the claim took no lock: %v", refs.names())
	}
	code, out, errb := hyp("lane", "done", "-C", e.root, lockedItem)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if refs.has(lockedItem) {
		t.Error("lane done left the lock")
	}
	if !hasLine(out, "claim lock released") {
		t.Errorf("output lacks the step:\n%s", out)
	}
	// Again: the lock is gone, and that is not an error.
	code, out, errb = hyp("lane", "done", "-C", e.root, lockedItem)
	if code != 0 || !hasLine(out, "claim lock already gone") {
		t.Errorf("rerun: code %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestLaneDoneWithAFailedDeleteWarnsAndARerunFinishesIt(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	refs := e.ctxAPI.refs
	refs.failDelete = true
	code, out, errb := hyp("lane", "done", "-C", e.root, lockedItem)
	if code != 0 {
		t.Fatalf("a failed delete failed the close: code %d, stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(errb, "could not release the claim lock") || !refs.has(lockedItem) {
		t.Errorf("want a warning and the lock still there; stderr %q, locks %v", errb, refs.names())
	}
	es, _ := e.jr.Read("acme-widgets", lockedItem)
	if last := es[len(es)-1]; last.Kind != lanerec.KindLockReleaseFail {
		t.Fatalf("journal ends with %+v, want lock_release_failed", last)
	}

	// The lane is free on the board now; the rerun has only the lock left to do.
	refs.failDelete = false
	e.s.On("Items", "claim-items.json")
	code, out, errb = hyp("lane", "done", "-C", e.root, lockedItem)
	if code != 0 || refs.has(lockedItem) || !hasLine(out, "claim lock released") {
		t.Fatalf("rerun: code %d, stdout %q, stderr %q, locks %v", code, out, errb, refs.names())
	}
	es, _ = e.jr.Read("acme-widgets", lockedItem)
	if last := es[len(es)-1]; last.Kind != lanerec.KindLockReleased {
		t.Errorf("journal ends with %+v, want lock_released", last)
	}
	// And now it is finished: the lane is in none.
	if code, _, errb = hyp("lane", "done", "-C", e.root, lockedItem); code != 1 || !strings.Contains(errb, "is in no lane") {
		t.Errorf("third run: code %d, stderr %q; want it to refuse", code, errb)
	}
}

func TestLaneDoneForceDropsAStaleLockOnAnItemWithNoLane(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	e.ctxAPI.refs.plant(lockedItem, "deadhost", time.Hour)
	if code, _, errb := hyp("lane", "done", "-C", e.root, lockedItem); code != 1 || !strings.Contains(errb, "is in no lane") {
		t.Fatalf("without --force: code %d, stderr %q", code, errb)
	}
	if !e.ctxAPI.refs.has(lockedItem) {
		t.Fatal("a lane done without --force dropped the lock")
	}
	if code, out, errb := hyp("lane", "done", "--force", "-C", e.root, lockedItem); code != 0 || e.ctxAPI.refs.has(lockedItem) {
		t.Fatalf("--force: code %d, stdout %q, stderr %q, locks %v", code, out, errb, e.ctxAPI.refs.names())
	}
}

func TestHostIDIsMadeOnceAndKept(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	a, err := hostID(root)
	if err != nil || len(a) != 32 {
		t.Fatalf("hostID = %q, %v", a, err)
	}
	if b, err := hostID(root); err != nil || b != a {
		t.Errorf("second hostID = %q, %v; want %q", b, err, a)
	}
	if err := os.WriteFile(filepath.Join(root, hostIDFile), []byte("not an id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hostID(root); err == nil {
		t.Error("a damaged host.id was taken as an ID")
	}
	st, err := os.Stat(filepath.Join(root, hostIDFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("host.id mode = %v, %v", st, err)
	}
}

func TestAStaleClaimLockShowsInBriefNextAndStatus(t *testing.T) {
	e := newNextEnv(t)
	e.setItems(
		boardIssue("PVTI_ready", "Ready", "feat: first thing", "", "P0", "", 1),
		boardIssue("PVTI_old", "Ready", "feat: second thing", "", "P1", "", 2),
		boardIssue("PVTI_live", "In progress", "feat: running thing", "", "P1", "1", 3),
		boardIssue("PVTI_young", "Ready", "feat: third thing", "", "P1", "", 4),
	)
	refs := e.gh.refs
	// Past 15 minutes with the lane gone: stale. A live lane's lock, a young lock and a lock
	// for an item this board does not have are not.
	refs.plantAt("PVTI_old", "deadhost", e.now.Add(-40*time.Minute))
	refs.plantAt("PVTI_live", "otherhost", e.now.Add(-3*time.Hour))
	refs.plantAt("PVTI_young", "otherhost", e.now.Add(-2*time.Minute))
	refs.plantAt("PVTI_elsewhere", "otherhost", e.now.Add(-3*time.Hour))

	_, b := e.brief("--json")
	var got []briefAttention
	for _, a := range b.Attention {
		if a.Kind == "stale-lock" {
			got = append(got, a)
		}
	}
	if len(got) != 1 || got[0].Item != "PVTI_old" || !strings.Contains(got[0].Why, "deadhost") || got[0].Command != "hyp lane done --force PVTI_old" {
		t.Fatalf("stale-lock attention = %+v, want only PVTI_old", got)
	}
	if text, _ := e.brief(); !strings.Contains(text, "stale-lock") || !strings.Contains(text, "PVTI_old") {
		t.Errorf("the text brief does not show it:\n%s", text)
	}
	code, out, errb := hyp("next", "-C", e.root)
	if code != 0 || !strings.Contains(out, "Stale claim locks (1)") || strings.Contains(out, "PVTI_young") {
		t.Errorf("next: code %d, stderr %q:\n%s", code, errb, out)
	}
	if !refs.has("PVTI_old") {
		t.Error("reporting a stale lock deleted it")
	}
	code, out, errb = hyp("status", "-C", e.root, "--no-checks")
	if code != 0 || strings.Contains(out, "stale claim lock") {
		t.Errorf("status --no-checks reads no GitHub: code %d, stderr %q:\n%s", code, errb, out)
	}
	code, out, errb = hyp("status", "-C", e.root)
	if code != 0 || !strings.Contains(out, "stale claim lock on acme/widgets#2 feat: second thing") {
		t.Errorf("status: code %d, stderr %q:\n%s", code, errb, out)
	}
}
