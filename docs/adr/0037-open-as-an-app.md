# 37. Open Hyperion as an app, with folder trust and one home

- Status: accepted
- Date: 2026-12-25

## Context

Hyperion is to open like an app: type `hyp` in a project and work. A project's `.hyperion.toml`
names commands that hyp and its lanes run, so opening a folder someone else wrote must not run
them unasked. What hyp keeps on a host is spread over the XDG config and state directories.

## Decision

### Trust

- **Asked once per repository, on first open.** The yes is stored in the home directory under
  the main checkout's resolved path and its `origin` remote (without any credential in the URL).
  A different remote at that path asks again. Linked worktrees follow their repository. A no is
  not stored. Nothing in a checkout can grant trust.
- **Before a yes, hyp only reads `.hyperion.toml`** and what it needs from git to name the
  path and remote, running no hook or program the repository configures. No foreman, agent or
  project command runs.
- **With no terminal, an untrusted folder is refused**, naming the way: run `hyp` there on a
  terminal. The commands that only check what they are given (`hyp commits check`,
  `commits check-msg`, `attribution check`, `adapter check`) need no trust, so CI is unchanged.

### Opening

- **Bare `hyp` starts the foreman and the UI**, after the trust question where one is due.
- **A project's first foreman starts paused**, one with no earlier run on record. `hyp foreman
  resume` lets it claim.
- `hyp foreman start` stays the headless way. `hyp ui` starts no foreman.
- **The UI that bare `hyp` opened may restart a foreman that ended without a stop**, at most 3
  times while it is open and without a yes, with the last run's model, effort and width. It
  never restarts one the operator stopped, and lifts no pause or halt. A `hyp ui` restarts none.

### One home

- **Home is `~/.hyperion`, or `HYPERION_HOME`**, mode 0700: settings (host overlays, pools,
  display choices), trust, credentials and state. A `HYPERION_HOME` that is relative or inside
  the project's checkout or a worktree is refused. The token cache stays where ADR 0012 puts it.
- **The old XDG directories are read until moved.** A setting or credential the home lacks is
  read from the old config directory. While the home has no state and the old state directory
  exists, state is read **and written** there as a whole, so there is one set of locks and
  journals. The operator moves them with no foreman or lane running; hyp moves nothing itself.
- **Lanes are denied both**, the home and the old config and state directories, to read and to
  edit. The one exception is a lane's private config directory (ADR 0021), which its harness
  must read: new ones go in the home's `lanes/`, outside its state, and the deny rules name
  everything else in the home. A lane whose directory is still under the old state directory
  is not denied that one. As before, the rules catch mistakes, not attacks, and `agy` has none.

### What this supersedes

The old bodies are not edited.

- **ADR 0019:** the host overlay's location (`$XDG_CONFIG_HOME/hyperion/`) is the home.
- **ADR 0027:** rule 1's host config directory is the home, and the restart above is an
  exception to the yes that rule 3 asks for. Its other rules stand.
- **ADR 0036:** typing `hyp` is the yes to start the foreman only in a trusted repository; a
  first foreman starts paused; and "nothing restarts a foreman that ends" no longer holds.
- The XDG paths that ADRs 0004, 0013, 0021, 0022 and 0026 give follow the home too.

## Consequences

- Trust covers the repository, not the adapter's content: a later commit that changes a command
  runs without a new question.
- A headless host needs one open on a terminal per repository before its scripts work, also
  after upgrading.
- A restarted foreman takes no `--until`, `--for` or `--max-claims`, as with bare `hyp`, so a
  capped run that crashes comes back uncapped while the UI is open.
- A sandbox, per-tool permissions and a service manager unit are not part of this.
