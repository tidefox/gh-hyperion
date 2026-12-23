package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Claim locks (ADR 0019, ruling 1). The local flock serialises claims on one host; across
// hosts the board lags a write by seconds, so before a claim writes anything it creates a
// reference named for the item in the project's repository. GitHub creates a name once, so
// of two hosts claiming one item exactly one gets the reference and the other is told so.
const (
	claimRefPrefix = "refs/hyperion/claims/"
	claimRefSearch = "hyperion/claims/" // claimRefPrefix as matching-refs spells it
	// lockStaleAfter is how old a lock must be before a claim may break it and a brief calls
	// it stale: longer than the board lags, so a lane that is live shows its Lane first.
	lockStaleAfter = 15 * time.Minute
	// lockWait bounds the cleanup that runs after a claim has failed or been cancelled.
	lockWait = 30 * time.Second
)

// lockPerms is what taking and dropping a claim lock asks of GitHub: the reference and the
// tag object it points at are contents writes, within what ADR 0003 gives the App.
var lockPerms = map[string]string{"contents": "write", "metadata": "read"}

// claimLock is what a lock's tag message says. It is data Hyperion wrote: read back for
// display and for the stale rule, never as an instruction. Host is the random ID in the
// state directory, never the machine's name, because the repository's references are as
// public as the repository.
type claimLock struct {
	Project string `json:"project"`
	Item    string `json:"item"`
	Host    string `json:"host"`
	Time    string `json:"time"`
}

func (l claimLock) when() (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, l.Time)
	return t, err == nil
}

// age is how long the lock has stood at now. A lock whose time cannot be read has no age,
// so it is never stale: a reference something else made is not Hyperion's to break.
func (l claimLock) age(now time.Time) (time.Duration, bool) {
	t, ok := l.when()
	if !ok {
		return 0, false
	}
	return now.Sub(t), true
}

func claimRef(item string) string { return claimRefPrefix + item }

// hostIDFile is the host's random ID in the state directory.
const hostIDFile = "host.id"

// hostID returns this host's ID, creating it on first use. It is 32 hex characters from the
// system's random source, and is the same for every project on the host.
func hostID(stateRoot string) (string, error) {
	path := filepath.Join(stateRoot, hostIDFile)
	read := func() (string, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		id := strings.TrimSpace(string(b))
		if len(id) != 32 {
			return "", fmt.Errorf("%s is not a host ID (want 32 hex characters); remove it to make a new one", path)
		}
		if _, err := hex.DecodeString(id); err != nil {
			return "", fmt.Errorf("%s is not a host ID (want 32 hex characters); remove it to make a new one", path)
		}
		return id, nil
	}
	if id, err := read(); err == nil {
		return id, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return "", err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return read() // another claim on this host made it first
	}
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(hex.EncodeToString(raw[:]) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}
	return read()
}

// claimLocker takes and drops claim locks in one repository for one project.
type claimLocker struct {
	gh      *ghapp.Client
	owner   string
	repo    string
	project string
	host    string
	commit  string // a commit that exists on GitHub: the tag objects point at it
	jr      *journal.Journal
	now     func() time.Time
	stderr  io.Writer
	held    []string // item IDs whose lock this claim holds
}

// readLock reads the lock a reference stands for: its tag's message. A reference that is not
// a tag, or whose message is not a lock, is not readable (ok false).
func (l *claimLocker) readLock(ctx context.Context, ref ghapp.Ref) (claimLock, bool, error) {
	if ref.Object.Type != "tag" {
		return claimLock{}, false, nil
	}
	tag, err := l.gh.GetTag(ctx, l.owner, l.repo, ref.Object.SHA)
	if errors.Is(err, ghapp.ErrRefNotFound) {
		return claimLock{}, false, nil
	}
	if err != nil {
		return claimLock{}, false, err
	}
	var c claimLock
	if json.Unmarshal([]byte(tag.Message), &c) != nil || c.Host == "" {
		return claimLock{}, false, nil
	}
	return c, true, nil
}

// acquire creates the claim lock for itemID. It returns (nil, nil) when this claim now holds
// it, and the holder when another host does: a lock younger than lockStaleAfter is never
// broken. A lock older than that, on an item the caller has found free (Lane empty), is
// stale: it is deleted only if it still names the tag judged stale, journaled as lock_broken
// and said on stderr, and the create is tried again, which is the tie-break when two hosts
// break one lock at once. Any other API error refuses the claim.
func (l *claimLocker) acquire(ctx context.Context, itemID string) (*claimLock, error) {
	ref := claimRef(itemID)
	for attempt := 0; attempt < 4; attempt++ {
		msg, err := json.Marshal(claimLock{Project: l.project, Item: itemID, Host: l.host, Time: l.now().UTC().Format(time.RFC3339)})
		if err != nil {
			return nil, err
		}
		tag, err := l.gh.CreateTag(ctx, l.owner, l.repo, "hyperion-claim", string(msg), l.commit)
		if err != nil {
			return nil, fmt.Errorf("claim lock for %s: %w", itemID, err)
		}
		err = l.gh.CreateRef(ctx, l.owner, l.repo, ref, tag.SHA)
		if err == nil {
			l.held = append(l.held, itemID)
			return nil, nil
		}
		if !errors.Is(err, ghapp.ErrRefExists) {
			return nil, fmt.Errorf("claim lock for %s: %w", itemID, err)
		}
		cur, err := l.gh.GetRef(ctx, l.owner, l.repo, ref)
		if errors.Is(err, ghapp.ErrRefNotFound) {
			continue // dropped between our create and our read: try again
		}
		if err != nil {
			return nil, fmt.Errorf("claim lock for %s: %w", itemID, err)
		}
		holder, readable, err := l.readLock(ctx, cur)
		if err != nil {
			return nil, fmt.Errorf("claim lock for %s: %w", itemID, err)
		}
		age, aged := holder.age(l.now())
		if !readable || !aged || age <= lockStaleAfter {
			if !readable {
				holder = claimLock{Item: itemID, Host: "unknown"}
			}
			return &holder, nil
		}
		again, err := l.gh.GetRef(ctx, l.owner, l.repo, ref)
		if errors.Is(err, ghapp.ErrRefNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("claim lock for %s: %w", itemID, err)
		}
		if again.Object.SHA != cur.Object.SHA {
			continue // someone replaced it since we judged: judge again
		}
		if err := l.gh.DeleteRef(ctx, l.owner, l.repo, ref); err != nil && !errors.Is(err, ghapp.ErrRefNotFound) {
			return nil, fmt.Errorf("claim lock for %s is stale, and deleting it failed: %w", itemID, err)
		}
		fmt.Fprintf(l.stderr, "claim: broke a stale claim lock on %s (host %s, %s old; its lane was never on the board)\n", itemID, holder.Host, age.Round(time.Second))
		if _, jerr := l.jr.Append(l.project, itemID, lanerec.KindLockBroken, map[string]any{
			"ref": ref, "host": holder.Host, "since": holder.Time, "age_seconds": int(age / time.Second),
		}); jerr != nil {
			fmt.Fprintln(l.stderr, "claim: could not journal lock_broken:", jerr)
		}
	}
	return nil, fmt.Errorf("claim lock for %s kept changing under the claim; run it again", itemID)
}

// release drops the claim lock for itemID. A lock that is already gone is not an error.
func (l *claimLocker) release(ctx context.Context, itemID string) error {
	err := l.gh.DeleteRef(ctx, l.owner, l.repo, claimRef(itemID))
	if err != nil && !errors.Is(err, ghapp.ErrRefNotFound) {
		return err
	}
	return nil
}

// releaseHeld drops every lock this claim holds. It is the claim's way out when it fails
// after taking one, so a failed delete is a warning and a lock_release_failed journal line,
// never a second error over the first.
func (l *claimLocker) releaseHeld() {
	if len(l.held) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	for _, id := range l.held {
		if err := l.release(ctx, id); err != nil {
			fmt.Fprintf(l.stderr, "claim: could not release the claim lock on %s (%v); `hyp lane done --force %s` frees it\n", id, err, id)
			if _, jerr := l.jr.Append(l.project, id, lanerec.KindLockReleaseFail, map[string]any{"ref": claimRef(id), "error": err.Error()}); jerr != nil {
				fmt.Fprintln(l.stderr, "claim: could not journal lock_release_failed:", jerr)
			}
		}
	}
	l.held = nil
}

// keep forgets the lock for itemID without dropping it: the claim succeeded, and `lane done`
// drops it.
func (l *claimLocker) keep(itemID string) {
	for i, id := range l.held {
		if id == itemID {
			l.held = append(l.held[:i], l.held[i+1:]...)
			return
		}
	}
}

// heldMessage is why a claim passed over an item another host holds.
func heldMessage(h *claimLock, now time.Time) string {
	s := fmt.Sprintf("claimed on another host (host %s", h.Host)
	if t, ok := h.when(); ok {
		s += fmt.Sprintf(", %s ago", now.Sub(t).Round(time.Second))
	}
	return s + ")"
}

// staleLock is a claim lock a brief reports: it names an item the board shows with no lane,
// and it is older than lockStaleAfter.
type staleLock struct {
	Item       string `json:"item"`
	Ref        string `json:"ref,omitempty"`
	Title      string `json:"title,omitempty"`
	Host       string `json:"host"`
	Since      string `json:"since"`
	AgeSeconds int    `json:"age_seconds"`
	Command    string `json:"command"`
}

// findStaleLocks lists the claim locks that are stale against items, the board as just read:
// the lock is older than lockStaleAfter and its item has no Lane. An item this board does not
// have is another board's, and a lock whose message cannot be read is not Hyperion's: both
// are left out. It only reports; a claim of the item, or `lane done --force`, drops the lock.
func findStaleLocks(ctx context.Context, c *ghapp.Client, owner, repo string, items []board.Item, now time.Time) ([]staleLock, error) {
	refs, err := c.MatchingRefs(ctx, owner, repo, claimRefSearch)
	if err != nil {
		return nil, err
	}
	l := &claimLocker{gh: c, owner: owner, repo: repo}
	byID := map[string]board.Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	var out []staleLock
	for _, r := range refs {
		id := strings.TrimPrefix(r.Ref, claimRefPrefix)
		it, ok := byID[id]
		if !ok || it.Lane != "" {
			continue
		}
		lock, readable, err := l.readLock(ctx, r)
		if err != nil {
			return nil, err
		}
		if !readable {
			continue
		}
		age, aged := lock.age(now)
		if !aged || age <= lockStaleAfter {
			continue
		}
		out = append(out, staleLock{
			Item: id, Ref: it.Ref(), Title: oneLine(it.Title, 160), Host: lock.Host, Since: lock.Time,
			AgeSeconds: int(age / time.Second), Command: "hyp lane done --force " + id,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out, nil
}

func (s staleLock) line() string {
	return fmt.Sprintf("stale claim lock on %s %s: host %s, %s old, and the board shows no lane", labelOf(s.Ref, s.Item), s.Title, s.Host, ageSecs(s.AgeSeconds))
}

// lockReleasePending says the last thing `lane done` did about this item's claim lock was
// fail to delete it, so a rerun has that left to do even though the lane is already free.
func lockReleasePending(entries []journal.Entry) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lanerec.KindLockReleaseFail:
			return true
		case lanerec.KindLockReleased, lanerec.KindClaim:
			return false
		}
	}
	return false
}

// openClaimLocker opens the repository of project.base's remote for claim locks: the same
// repository on every host, whatever --repo says about where a draft's issue goes. The
// returned close revokes the installation token. With GitHub unreachable the claim refuses,
// as it could not have read the board either.
func openClaimLocker(ctx context.Context, a *adapter.Adapter, repo lane.Repo, root string, jr *journal.Journal, stderr io.Writer) (*claimLocker, func(), error) {
	rem, err := repo.Remote(ctx, a.Project.Base)
	if err != nil {
		return nil, nil, err
	}
	host, err := hostID(jr.Root)
	if err != nil {
		return nil, nil, err
	}
	commit, err := agentctx.ResolveLocalCommit(ctx, root, a.Project.Base)
	if err != nil {
		return nil, nil, err
	}
	gh, err := openGitHub(ctx, rem.Owner, rem.Repo, lockPerms, stderr)
	if err != nil {
		return nil, nil, err
	}
	return &claimLocker{
		gh: gh.Client, owner: rem.Owner, repo: rem.Repo, project: a.Project.Name, host: host, commit: commit,
		jr: jr, now: clock, stderr: stderr,
	}, gh.Close, nil
}

// lockClaimItem is the last per-item check of a pick: it takes the item's claim lock and, with
// the lock held, reads the board again, because a host that has not upgraded takes no lock and
// shows only as a Lane. It returns the reason to pass the item over and what the item waits on
// (lane.Skip.Waits), or an error that stops the claim.
func lockClaimItem(ctx context.Context, l *claimLocker, t board.Tracker, it board.Item, stderr io.Writer) (reason, waits string, err error) {
	holder, err := l.acquire(ctx, it.ID)
	if err != nil {
		return "", "", err
	}
	if holder != nil {
		return heldMessage(holder, l.now()), "is claimed on host " + holder.Host, nil
	}
	fresh, err := t.List(ctx, "")
	if err != nil {
		return "", "", err
	}
	for _, f := range fresh {
		if f.ID != it.ID || f.Lane == "" {
			continue
		}
		if err := l.release(ctx, it.ID); err != nil {
			fmt.Fprintf(stderr, "claim: could not release the claim lock on %s (%v); a later claim breaks it once it is stale\n", it.ID, err)
		}
		l.keep(it.ID)
		return "already in lane " + f.Lane + " (read again after taking its claim lock)", "is already in lane " + f.Lane, nil
	}
	return "", "", nil
}

// staleLocksFor lists the stale claim locks in the repository of project.base's remote, for a
// report. It reuses gh when that is a client for owner/repo (a read-only one is enough), and
// opens its own otherwise. It never changes anything on GitHub.
func staleLocksFor(ctx context.Context, e *laneEnv, gh *gitHub, owner, repo string, items []board.Item, stderr io.Writer) ([]staleLock, error) {
	rem, err := lane.Repo{Dir: e.root}.Remote(ctx, e.a.Project.Base)
	if err != nil {
		return nil, nil // no remote to hold locks: nothing to report
	}
	c := gh
	if c == nil || rem.Owner != owner || rem.Repo != repo {
		if c, err = openGitHub(ctx, rem.Owner, rem.Repo, readPerms, stderr); err != nil {
			return nil, err
		}
		defer c.Close()
	}
	return findStaleLocks(ctx, c.Client, rem.Owner, rem.Repo, items, e.now)
}
