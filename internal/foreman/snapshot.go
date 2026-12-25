package foreman

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// The board snapshot gives a reader (the TUI, say) the board, the foreman's pull requests and
// their checks without a GitHub call of its own. Each foreman tick writes it to
// <state>/<project>/snapshot.json from what has already been read: the board's items (the
// tick's one board read, with each item's contract from its body) and the last reading of each
// lane's pull request, its tick's or a poll's (CIPoll), kept beside the lane's journal as
// <item>.pr. A later reading is put in the snapshot as it is made (WritePRSeen). Its one call to GitHub of its own is for the CI
// of the base branch (NextBaseCI), at most once a BaseCIInterval.
//
// A reader tells a stale snapshot by Taken: the time the board was read. A foreman that has
// stopped writes no more, so the snapshot's age (Age, Stale) grows. Each pull request carries
// Seen, when it was last looked at, which may be before Taken or after it.

const (
	// SnapshotFile is the snapshot's name in the project's state directory.
	SnapshotFile = "snapshot.json"
	// SnapshotVersion is the shape of the file; a reader refuses a higher one.
	SnapshotVersion = 1
	// PRSeenExt is the extension of the sidecar a lane's tick leaves its pull request in.
	PRSeenExt = ".pr"
	// BaseCIInterval is the least time between two reads of the base branch's CI.
	BaseCIInterval = time.Minute
)

// The CI verdicts of the base branch's head commit.
const (
	BaseCIPassing = "passing"
	BaseCIFailing = "failing"
	BaseCIPending = "pending"
	BaseCIUnknown = "unknown" // no check has reported, or the branch was never read
)

// Snapshot is the file.
type Snapshot struct {
	Version      int            `json:"version"`
	Project      string         `json:"project"`
	Taken        time.Time      `json:"taken"` // when the board was read, UTC
	Items        []SnapshotItem `json:"items"`
	PullRequests []SnapshotPR   `json:"pull_requests"` // open ones only
	// BaseCI is the base branch's CI; nil in a snapshot written without it.
	BaseCI *SnapshotBaseCI `json:"base_ci,omitempty"`
}

// SnapshotBaseCI is the CI of the base branch's head commit as last read.
type SnapshotBaseCI struct {
	Branch  string    `json:"branch"`
	SHA     string    `json:"sha,omitempty"`
	Verdict string    `json:"verdict"`
	Seen    time.Time `json:"seen,omitzero"`  // when SHA and Verdict were read, UTC; zero if never
	Tried   time.Time `json:"tried,omitzero"` // when a read was last tried, failed ones included
}

// NextBaseCI is the base CI for the next snapshot, where prev is the last one's. It calls read,
// for the head SHA and verdict of branch, only when the last try was BaseCIInterval or more
// before now. A failed read returns its error with prev's value and old Seen. A prev of
// another branch is dropped.
func NextBaseCI(prev *SnapshotBaseCI, branch string, now time.Time, read func() (sha, verdict string, err error)) (*SnapshotBaseCI, error) {
	now = now.UTC()
	next := SnapshotBaseCI{Branch: branch, Verdict: BaseCIUnknown}
	if prev != nil && prev.Branch == branch {
		next = *prev
		// A try dated after now (the clock was set back) does not hold the next one.
		if since := now.Sub(prev.Tried); since >= 0 && since < BaseCIInterval {
			return &next, nil
		}
	}
	next.Tried = now
	sha, verdict, err := read()
	if err != nil {
		return &next, err
	}
	next.SHA, next.Verdict, next.Seen = sha, verdict, now
	return &next, nil
}

// SnapshotItem is one board item.
type SnapshotItem struct {
	ID         string `json:"id"`
	Ref        string `json:"ref,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Lane       string `json:"lane"`
	Tier       string `json:"tier,omitempty"`
	Priority   string `json:"priority,omitempty"`
	Size       string `json:"size,omitempty"`
	Created    string `json:"created,omitempty"`
	AgeSeconds *int   `json:"age_seconds,omitempty"` // since the item joined the board, as of Taken
	// Contract is what the item's hyperion block asks for; nil if it has none that reads.
	Contract *SnapshotContract `json:"contract,omitempty"`
	// Held is why a claim would pass this Ready item over, in the claim's short words; empty
	// if it would not, and for a wait on depends_on, which Contract.DependsOn already says.
	Held string `json:"held,omitempty"`
}

// SetHeld records on each item why a claim would pass it over (lane.PassedOver).
func (s *Snapshot) SetHeld(passed map[string]lane.Skip) {
	for i := range s.Items {
		skip, ok := passed[s.Items[i].ID]
		if !ok || skip.OnDependency {
			continue
		}
		if s.Items[i].Held = skip.Waits; s.Items[i].Held == "" {
			s.Items[i].Held = skip.Reason
		}
	}
}

// SnapshotContract is an item's contract. The text is the item body's, so a viewer treats it
// as untrusted.
type SnapshotContract struct {
	Goal       string   `json:"goal,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	DoneWhen   string   `json:"done_when,omitempty"`
	// DependsOn are the IDs of the items that must be Done before this one is claimed. A
	// snapshot written before the field existed has none.
	DependsOn []string `json:"depends_on,omitempty"`
}

// contractOf is the contract in an item's body; nil for a body with no block, a block that
// cannot be read, or one that says none of the four.
func contractOf(body string) *SnapshotContract {
	s, _, err := lane.ParseSpec(body)
	if err != nil || len(s.Acceptance) == 0 && len(s.Paths) == 0 && s.DoneWhen == "" && len(s.DependsOn) == 0 {
		return nil
	}
	return &SnapshotContract{Goal: s.Goal, Acceptance: s.Acceptance, Paths: s.Paths, DoneWhen: s.DoneWhen, DependsOn: s.DependsOn}
}

// SnapshotPR is a lane's open pull request as its tick last saw it.
type SnapshotPR struct {
	Item    string         `json:"item"`
	PR      int            `json:"pr"`
	URL     string         `json:"url,omitempty"`
	Repo    string         `json:"repo,omitempty"`
	Head    string         `json:"head,omitempty"`
	Draft   bool           `json:"draft,omitempty"`
	State   string         `json:"state"` // open (the snapshot lists no other)
	Verdict string         `json:"verdict"`
	Reason  string         `json:"reason,omitempty"`
	Checks  SnapshotChecks `json:"checks"`
	Seen    time.Time      `json:"seen"` // when it was looked at, UTC
}

// SnapshotChecks is the check state: counts, and the names that are not yet green.
type SnapshotChecks struct {
	Counted    int      `json:"counted"`
	Passed     int      `json:"passed"`
	Failing    []string `json:"failing,omitempty"`
	Pending    []string `json:"pending,omitempty"`
	NotStarted []string `json:"not_started,omitempty"`
	Advisory   []string `json:"advisory,omitempty"`
}

// SnapshotPRFrom is what a tick's verdict says of a pull request, seen at now.
func SnapshotPRFrom(item string, v watch.Verdict, now time.Time) SnapshotPR {
	p := SnapshotPR{
		Item: item, PR: v.PR, URL: v.URL, Repo: v.Repo, Head: v.Head, Draft: v.Draft, State: v.State,
		Verdict: v.Verdict, Reason: v.Reason, Seen: now.UTC(),
		Checks: SnapshotChecks{
			Counted: v.Counted, Passed: v.Passed, Pending: v.Pending,
			NotStarted: v.NotStarted, Advisory: v.Advisory,
		},
	}
	for _, f := range v.Failing {
		p.Checks.Failing = append(p.Checks.Failing, f.Name)
	}
	return p
}

// DidNotRun says whether its checks are red because GitHub never started them: none of them failed.
func (p SnapshotPR) DidNotRun() bool { return strings.HasPrefix(p.Reason, watch.DidNotRun) }

// open says whether the pull request was open when seen; a merged or closed one is left out
// of the snapshot.
func (p SnapshotPR) open() bool {
	return p.PR > 0 && p.State == "open"
}

// BuildSnapshot is the snapshot of items read at now. tier names an item's tier. seen holds
// each lane's last pull request by item ID; only those of items still in a lane, and still
// open, are kept, in item order.
func BuildSnapshot(project string, now time.Time, items []board.Item, tier func(board.Item) string, seen map[string]SnapshotPR) Snapshot {
	now = now.UTC()
	s := Snapshot{Version: SnapshotVersion, Project: project, Taken: now, Items: []SnapshotItem{}, PullRequests: []SnapshotPR{}}
	for _, it := range items {
		si := SnapshotItem{ID: it.ID, Ref: it.Ref(), Kind: it.Kind, Title: it.Title, Status: it.Status, Lane: it.Lane, Priority: it.Priority, Size: it.Size, Created: it.Created, Contract: contractOf(it.Body)}
		if tier != nil {
			si.Tier = tier(it)
		}
		if t, err := time.Parse(time.RFC3339, it.Created); err == nil {
			age := int(now.Sub(t) / time.Second)
			if age < 0 {
				age = 0
			}
			si.AgeSeconds = &age
		}
		s.Items = append(s.Items, si)
		if p, ok := seen[it.ID]; ok && it.Lane != "" && p.open() {
			s.PullRequests = append(s.PullRequests, p)
		}
	}
	s.sortPRs()
	return s
}

// Age is how long before now the snapshot was taken.
func (s Snapshot) Age(now time.Time) time.Duration {
	return now.Sub(s.Taken)
}

// Stale says whether the snapshot is older than max at now. A snapshot with no time is stale.
func (s Snapshot) Stale(now time.Time, max time.Duration) bool {
	return s.Taken.IsZero() || s.Age(now) > max
}

// SnapshotPath is where the project's snapshot lives.
func SnapshotPath(jr *journal.Journal, project string) (string, error) {
	return jr.File(project, "snapshot", ".json")
}

// WriteSnapshot writes the snapshot atomically: a reader sees the old file or the new, never
// half of one.
func WriteSnapshot(jr *journal.Journal, s Snapshot) error {
	return UpdateSnapshot(jr, s.Project, func() (Snapshot, bool) { return s, true })
}

// UpdateSnapshot writes the snapshot that build returns, unless it says false. No other writer
// of the snapshot or of a pull request's sidecar gets between what build reads and the write.
func UpdateSnapshot(jr *journal.Journal, project string, build func() (Snapshot, bool)) error {
	unlock, err := lockSnapshot(jr, project)
	if err != nil {
		return err
	}
	defer unlock()
	return writeSnapshot(jr, project, build)
}

func writeSnapshot(jr *journal.Journal, project string, build func() (Snapshot, bool)) error {
	s, ok := build()
	if !ok {
		return nil
	}
	p, err := SnapshotPath(jr, project)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(data, '\n'))
}

// snapshotLockWait bounds the wait for the snapshot's lock, whose holders only read and write
// files: a reading that cannot be kept must not hold up the tick that made it.
const snapshotLockWait = 5 * time.Second

func lockSnapshot(jr *journal.Journal, project string) (unlock func(), err error) {
	path, err := jr.File(project, "snapshot", ".lock")
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(snapshotLockWait); ; time.Sleep(2 * time.Millisecond) {
		release, ok, err := lane.TryLock(path)
		switch {
		case err != nil:
			return nil, fmt.Errorf("snapshot lock: %w", err)
		case ok:
			return release, nil
		case time.Now().After(end):
			return nil, fmt.Errorf("snapshot lock: %s is held", path)
		}
	}
}

// ReadSnapshot reads the project's snapshot; fs.ErrNotExist if there is none yet.
func ReadSnapshot(jr *journal.Journal, project string) (Snapshot, error) {
	var s Snapshot
	if _, err := jr.Items(project); err != nil {
		return s, err
	}
	data, err := os.ReadFile(filepath.Join(jr.Root, project, SnapshotFile))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, fmt.Errorf("snapshot: %w", err)
	}
	if s.Version > SnapshotVersion {
		return Snapshot{}, fmt.Errorf("snapshot: version %d is newer than this program reads (%d)", s.Version, SnapshotVersion)
	}
	return s, nil
}

// seenDrift is how far two readings may be out of order: one dated later by more than that
// comes from a clock that was set back since, and is replaced.
const seenDrift = 10 * time.Minute

// WritePRSeen leaves a reading of a lane's pull request, a tick's or a poll's (CIPoll), for the
// next snapshot, and in the present one, whose board it leaves as it is. A reading older than
// the one there is dropped.
func WritePRSeen(jr *journal.Journal, project string, p SnapshotPR) error {
	path, err := jr.File(project, p.Item, PRSeenExt)
	if err != nil {
		return err
	}
	unlock, err := lockSnapshot(jr, project)
	if err != nil {
		return err
	}
	defer unlock()
	if old, ok := ReadPRSeenOf(jr, project, p.Item); ok && newer(old, p) {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(data, '\n')); err != nil {
		return err
	}
	return writeSnapshot(jr, project, func() (Snapshot, bool) {
		s, err := ReadSnapshot(jr, project)
		// One that is absent, or that cannot be read, is the next tick's to write.
		return s, err == nil && s.see(p)
	})
}

// newer says whether old is a later reading of p's pull request than p.
func newer(old, p SnapshotPR) bool {
	d := old.Seen.Sub(p.Seen)
	return old.PR == p.PR && old.Repo == p.Repo && d > 0 && d <= seenDrift
}

// see puts p in the snapshot and says whether that changed it. A pull request that ended stays
// as it was until the next one, with its item: the snapshot lists open ones only.
func (s *Snapshot) see(p SnapshotPR) bool {
	held := slices.ContainsFunc(s.Items, func(it SnapshotItem) bool { return it.ID == p.Item && it.Lane != "" })
	if !held || !p.open() {
		return false
	}
	if i := slices.IndexFunc(s.PullRequests, func(q SnapshotPR) bool { return q.Item == p.Item }); i >= 0 {
		s.PullRequests[i] = p
	} else {
		s.PullRequests = append(s.PullRequests, p)
	}
	s.sortPRs()
	return true
}

func (s *Snapshot) sortPRs() {
	sort.SliceStable(s.PullRequests, func(i, j int) bool { return s.PullRequests[i].PR < s.PullRequests[j].PR })
}

// ReadPRSeenOf reads the item's last seen pull request, and says false when it has none that
// can be read.
func ReadPRSeenOf(jr *journal.Journal, project, item string) (p SnapshotPR, ok bool) {
	path, err := jr.File(project, item, PRSeenExt)
	if err != nil {
		return p, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return p, false
	}
	if json.Unmarshal(data, &p) != nil || p.Item != item {
		return SnapshotPR{}, false
	}
	return p, true
}

// ReadPRSeen reads the pull request each of the items' lanes last looked at. An item with
// none, or with a sidecar that cannot be read, is left out: the snapshot is a view, and a
// bad sidecar is the next tick's to replace.
func ReadPRSeen(jr *journal.Journal, project string, items []board.Item) map[string]SnapshotPR {
	seen := map[string]SnapshotPR{}
	for _, it := range items {
		if it.Lane == "" {
			continue
		}
		if p, ok := ReadPRSeenOf(jr, project, it.ID); ok {
			seen[it.ID] = p
		}
	}
	return seen
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
