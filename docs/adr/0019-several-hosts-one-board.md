# 19. Several hosts share one board through GitHub-held claim locks and a per-host overlay

- Status: proposed
- Date: 2026-12-19

## Context

Two hosts set up the same way can share one board. Running lanes are already safe: a lane is a
Lane value on the board (ADR 0005), and the foreman leaves a lane another host holds alone.
Three things are not settled.

- **Claims race.** `hyp claim` takes a flock on `claim.lock` in the host's own state directory,
  so it serialises one host only. The board lags a write by seconds; two hosts can read the
  same Ready item in that window and both claim it (seen 2026-12-17). Two hosts can also pick
  the same free slot for different items.
- **Host choices live in policy.** `[harness] order`, the model map and the lane width are in
  the committed `.hyperion.toml`, so one host cannot run Claude Code while another runs agy
  without a commit that changes both.
- **Counting.** `max_lanes` is a project ceiling and `--max-lanes` an operator's narrower
  width (`docs/adapter.md`), but nothing says whether a width counts every host's lanes or
  this host's.

Two constraints bound the answer. A lane holds no GitHub credential (ADR 0003), but Hyperion's
own code does, with `contents` write already granted. And ADR 0008 and ADR 0017 read every key
that constrains a lane from the default branch, never from a place an agent can write.

## Decision

**1. Claim locks are refs in the project's repository, created through the API.**

- **Where.** A claim takes two locks, in the repository of `project.base`'s remote (a draft's
  new issue goes there too): an **item lock** `refs/hyperion/claims/<item>` (the board item
  ID, unique across boards) and a **slot lock** `refs/hyperion/slots/<board-owner>/<board-number>/<n>`,
  `n` from 1 to `project.max_lanes`. The slot locks are what enforce the ceiling across hosts:
  only `max_lanes` of them can exist, however far the board lags.
- **Acquire.** After every refusal and before the first other change on GitHub (after step 4
  of "Claiming a lane"), the claim creates the item lock, then the lowest free slot lock, with
  `POST /git/refs`; GitHub refuses a second create of a name (HTTP 422). The local flock stays
  as a cheap first filter on one host. A refused item lock passes over that item (or refuses,
  naming the holder, when the operator named it). A refused slot lock tries the next slot;
  with none left, the item lock is released and the claim refuses, naming the ceiling. Any
  other API error refuses the claim and releases what it took (fail closed, as ADR 0017).
  After both are held the claim rereads the item's Lane on the board and refuses if it is set.
- **Content.** Each ref points at an annotated tag object whose message is JSON: project,
  item, slot, host and the time. It is data that Hyperion wrote, read back only for display
  and for the stale rule. The host is a random ID kept in the state directory (`host.id`,
  created at first claim), never the machine's name: the repository may be public, and its
  refs are public with it. The overlay may add a label (below).
- **Release.** `hyp lane done` clears Lane on the board first, then deletes both refs; a failed
  delete is a warning and a `lock_release_failed` journal line, and `lane done` is re-runnable.
  `hyp lane done --force` for another host's lane deletes them too. An aborted claim
  (`claim_aborted`) deletes what it took.
- **Stale locks.** A lock is stale when it is older than 15 minutes (longer than the board lags)
  and the board, read fresh, shows its item with Lane empty or holding another slot. Nothing
  else expires one: a live lane is shown by its Lane value, so no heartbeat is needed. A
  claim that finds a stale lock rereads the ref, deletes it only if it still has the SHA it
  judged stale, creates its own, and journals `lock_broken`. GitHub has no compare-and-delete,
  so two hosts breaking one stale lock can still interleave; the create that follows is the
  tie-break, and the board reread after acquire is the second line. A lock that is not
  stale is never broken by a claim; `hyp doctor` lists locks and names those it judges stale.
- **Where they sit.** Refs under `refs/hyperion/` are not branches or tags, so no branch
  ruleset, default `git fetch` or branch list sees them. The first implementing slice checks
  this against GitHub, and that creating one starts no workflow, before the ADR is accepted.

**2. A per-host overlay holds host keys only.**

- **Location.** `$XDG_CONFIG_HOME/hyperion/<project>.toml` (default `~/.config/hyperion/`),
  by `project.name`. It is read from there and from nowhere else: never from the project's
  checkout or a worktree, which an agent can write (ADR 0005), so there is no
  `.hyperion.local.toml` to ignore, commit by mistake or edit from a lane. A missing file
  changes nothing.
- **Allowed keys, a closed list.** `[host] name` (a label shown in `hyp status` and written in
  lock content), `[host] lanes` (this host's width, 1 to `project.max_lanes`), `[host] worktree`
  (same form as `project.worktree`), `[harness] order`, and `[models]` with `[models.<harness>]`
  (routing, the class map, the quota floor). Any other key, table or unknown name is an
  error that stops the claim and `hyp adapter check`, naming the key: never ignored, so a
  misplaced `[merge]` cannot look as if it worked.
- **What wins.** For a host key: the operator's flag, then `HYPERION_*` environment, then the
  overlay, then the committed adapter. For every other key, only the adapter on the
  default branch, read through GitHub as before. `hyp adapter check` prints each host key's
  value and where it came from.
- **Why policy stays on the default branch.** Everything that decides what a lane may do or
  what reaches `main` must have passed the project's own review: ADR 0008 reads
  `merge.auto` from the default branch because turning on auto-merge must be a change that
  landed past review, and ADR 0017 does the same for the agent-context set and `[context]
  extra`, because a file the agent can write is the attack. Merge, gates, attribution,
  review, rebase, claim, context, labels, deadlines and commands (`commands.verify` is the
  proof a lane is done) are those keys. A host key chooses who runs a lane and where, not what
  the lane may do or prove, so a host can choose it alone. `[project]` `board`, `base` and
  `max_lanes` stay in the adapter: they name the shared board and its ceiling.

**3. Slots and the ceiling count across hosts; the width counts this host.**

`project.max_lanes` is the ceiling on all hosts together: the number of slot locks that can
exist, and the Lane values that can be set. `[host] lanes` (or `--max-lanes`) caps the lanes
this host holds, counted from the locks that name its host ID and from its local records.
A claim refuses when either is full and says which. Two hosts with `max_lanes = 2` and
widths 2 and 1 cannot together run more than two lanes, and the narrower host never takes
more than one. `hyp status` and `hyp next` show other hosts' lanes from the board and the
locks (`other-host`, with the label).

## Consequences

- Two hosts can no longer claim one item or one slot, with the board a minute behind.
  The cost is two or three API calls on every claim, one more per stale lock, and two deletes
  at `lane done`, also for a project that has one host.
- Claims need GitHub: with it unreachable a host cannot claim. It could not read the board
  either.
- A host that has not upgraded takes no locks and can still race one that has. Hosts on one
  board must all move; `hyp doctor` shows the locks, not the other host's version.
- A lane that dies without `lane done` holds its two locks and its Lane value until someone
  runs `hyp lane done` (as today); the stale rule frees the locks only once the Lane is cleared.
- A host overlay is as readable and writable as the state directory is (ADR 0005 leaves keeping
  an agent out of it to the sandbox). It cannot loosen a gate or a merge rule, only change
  which harness, model, width or path a host uses.
- Left to the follow-up slices: the lock calls in `hyp claim`, `lane done` and `doctor`; the
  overlay in the adapter loader, `schema/adapter.json` and `docs/adapter.md`, in step with
  the code; the width-versus-ceiling counts in `lane.Pick`.
