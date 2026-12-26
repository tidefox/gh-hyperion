# 42. Each run of a lane has a limit on processes and memory

- Status: accepted
- Date: 2026-12-26

## Context

A lane's test run started copies of itself without end. The host ran out of memory, and the
kernel ended the foreman, the lane and the operator's sessions. ADR 0038's sandbox limits what a
lane sees, not what it uses, and left this open. Hyperion uses no service manager.

| Option | For | Against |
|---|---|---|
| `RLIMIT_NPROC` in a sandbox's user namespace | In the kernel, no setup; counted per namespace since Linux 5.14 | Processes only; needs the sandbox; not held against root |
| `hyp` watches each run and kills it | No setup; counts processes and memory per run, sandbox or not; can say which limit | Polls, so a fast enough run can overshoot |
| `RLIMIT_NPROC` without a user namespace | Simple | Counts all the user's processes: one lane uses up what the others and the foreman need |
| `RLIMIT_AS` or `RLIMIT_DATA` | In the kernel | Per process, so no cap on a run; runtimes that reserve large address ranges fail under it |
| cgroups that `hyp` writes | Exact, both limits, cannot be outrun | Needs a delegated cgroup, set up as root or by a service manager |
| `systemd-run --user` | The same, already delegated | Needs a systemd user session |

## Decision

**Two layers.** `hyp` watches every turn, verify, `pre_pr` and `cleanup`, and kills one that
reaches `[host] lane_processes` (default 4096, threads included) or passes
`[host] lane_memory_mb` (default 8192 MiB, or half the host's memory if less), with a reason
that names the key. In a sandbox the kernel also refuses processes a quarter above the process
limit: `bwrap` is given `--unshare-user`, and `ulimit` sets the limit inside.

**Several lanes of one user.** Each run is counted alone: the watch follows that run's own
processes, and the kernel counts a sandbox's by its user namespace. So one lane cannot use up
another's. The limits are per run, not per host: `n` lanes, each with a turn and a verify, may
use up to `2n` times as much. A host that needs a smaller total lowers the limits or its lanes.

Both keys are in the host overlay only, and there is no value that means no limit.

## Limits, accepted

- What a run uses between two looks (100 ms) is not seen. Memory taken faster than that can
  still exhaust a small host; the run's processes are marked to be killed first.
- Outside a sandbox there is no kernel limit, and a process that leaves the process group and
  loses its parent between two looks is not counted or killed with the run.
- Files in a sandbox's `/tmp` and home are memory that no process holds, so they are not counted.
- Before Linux 5.14 no kernel limit is set. On a system that is not Linux there are no limits.

## Consequences

- A project whose tests need more than the defaults fails with the key to raise in the reason.
- cgroups can later replace the watch behind the same two keys, on a host that delegates one.
