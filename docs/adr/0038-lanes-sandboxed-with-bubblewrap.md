# 38. A host can sandbox its lanes with bubblewrap

- Status: accepted
- Date: 2026-12-25

## Context

A lane runs as the operator's user. Its deny rules catch mistakes, not attacks, so it can read
the App key and board token, and can write the journal and the main checkout's git hooks.
ADR 0003 asks for a sandbox or another user before the key is on a lane host; neither was chosen.

| Option | For | Against |
|---|---|---|
| **bubblewrap** | No root or image; builds the lane's own view of the filesystem and processes | Linux only; needs unprivileged user namespaces, which some distributions restrict |
| Landlock | In the kernel, no tool | Only limits access: cannot replace a path or keep one file read-only inside a writable directory; no PID namespace; varies by kernel |
| Second OS user | Plain file permissions | Root to set up; shared ownership of git and worktree files; lanes see each other unless each slot has a user |
| Containers | Strong, well known | Images with every project's toolchain to build and update; a daemon or a second runtime |

## Decision

**bubblewrap (`bwrap`) around each turn, opt-in per host** through a new host overlay key,
`[host] sandbox = "bubblewrap"`, never the project's adapter. New PID namespace and session;
every process dies with the turn; the environment is built from an allow list.

**What the lane sees** starts from an empty filesystem:

- **Read and write:** its lane directory, its `CLAUDE_CONFIG_DIR`, a private `/tmp` and home,
  and its own build caches.
- **Read only:** system directories and toolchains (the host overlay can name more), `claude`,
  `hyp`, its settings file, the main checkout's `.git/objects`, and the main checkout itself
  only for a command that names `{root}`.
- **Not there:** the real home and `/run`. So no App key, board token, Claude token file, SSH
  keys or agent socket, `gh` config, git credentials, keyring, Docker socket, journal, other
  state file or other lane. (`{root}` and overlay paths must not hold any of these.)

**Commits.** A sandboxed lane's directory is not a linked worktree but its own repository,
borrowing the main checkout's objects (`git clone --shared`). The lane commits and rebases
there; nothing in the main checkout is writable. `hyp claim` writes its `config` (identity,
real remote) and `hooks/`, which are read-only inside, as are the files that could redirect git
elsewhere (`commondir`, `objects/info/alternates`); `.git` is a mount of its own, so it cannot
be renamed away and replaced. `hyp lane done` fetches the branch into the
main checkout before it removes the directory.

**Outside the sandbox, lane files are data.** Git run there disables hooks, fsmonitor and
submodule recursion; reads and writes refuse symlinks. Commands that run the lane's code
(`verify`, `pre_pr`, `cleanup`, a rebase's verify) each run in a sandbox of their own.

**Journal and verdict.** The lane's runner stays outside and alone writes for the lane. Hooks
and `hyp lane report` ask it over a socket that accepts a heartbeat, a report, or "run verify";
project and item are the runner's, never the message's. No message carries a verdict: the runner
runs `commands.verify` in a fresh sandbox, with build caches the lane cannot write, and records
the exit status.

**Missing tool.** On an opted-in host, if `bwrap` is absent or a trial sandbox fails (including
on a system that is not Linux), `hyp claim` refuses before it changes anything, and a reopen or
a command above refuses too; a claimed item goes to Needs you. Nothing runs unsandboxed instead.
`hyp doctor` prints `ok` with the version after that trial, or `FAIL` with the reason and a fix.
On a host that has not opted in it prints an `info` line: lanes are not sandboxed and can read
the App key and board token.

**Limits, accepted.** The lane can read its Claude token (ADR 0021): it is in its environment.
Network filtering is out: the lane reaches the internet, services on localhost and abstract
sockets. A verdict says the command exited 0 on the lane's directory, not that the code is
right: the lane writes its tests and can change files while they run. CI and review still hold.
`--self` and `agy` sessions are the operator's and are not sandboxed.

## Consequences

- An opted-in host meets ADR 0003's condition for the App key. Other hosts still do not.
- Claim, `lane done`, sweep and the attribution hook must handle a second kind of lane
  directory. Pruning in the main checkout could remove objects a lane borrows.
- A toolchain or cache that was not named is missing inside, and the lane fails until it is.
- Before this is relied on, tests with a real `bwrap` must show that nothing the lane writes runs
  outside it, and that the listed secrets cannot be read.
- Each slice that builds this changes the contract docs with the code.

## Open question for the owner

**Per-lane memory and CPU limits.** bubblewrap sets none, and Hyperion uses no service manager.
Choose: no limits (what this ADR assumes); per-process `rlimit`s, which do not cap a lane's
total; or cgroups that `hyp` writes itself, which needs a delegated cgroup set up on the host.
