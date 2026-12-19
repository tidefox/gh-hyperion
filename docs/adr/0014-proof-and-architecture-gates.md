# 14. Routine work advances on proof; architecture waits for the operator and an agent together

- Status: accepted
- Date: 2026-12-16

## Context

The operator wants to hand off routine work without supervising each step, and to stay in the
loop where a change sets the project's direction. Today every item is the same kind of item:
an item with a human-gate label goes to Needs you, and any other item goes to In review once CI is green. A green
CI run is weak evidence on its own: it does not show the item's own done-when check ran, that the
diff holds only what the item asked for, or that a bug fix came with a test that failed before
it. Nothing tells a change that moves a package boundary from one that fixes a typo, so the
operator has to read every item as if it might be the first kind.

## Decision

- **Two classes, set by code.** An item is `routine` or `architecture`. The adapter names the
  architecture paths (for example ADRs, schemas, the adapter contract, dependency manifests,
  package boundaries). An item whose predicted paths touch one is `architecture` whatever its
  body says. A model, the planner or the front door, may raise an item to `architecture`; nothing
  but the operator lowers one.
- **Architecture has a spec gate before Ready.** The lane's first output for such an item is
  a design or a proposed ADR, not code. The item goes to Needs you; the operator and an agent
  settle the design; only then may it be claimed for implementation. This is a human gate
  (`gates.human`) that the foreman never advances.
- **A diff that strays stops.** If a lane's diff touches an architecture path the item did not
  predict, the push is refused and the item goes to Needs you.
- **Proof is the journal's, keyed to the head commit.** The stages are verify, the item's
  done-when check, `hygiene` (a deterministic script the project names), and the second opinion
  (ADR 0010). Each journals its result with the head SHA. A bug fix's proof includes a test
  that fails at the base and passes at the head, run by Hyperion, not reported by the agent.
  `hyp push` writes the proof into the pull request body as fixed lines.
- **A routine item with full proof needs no question.** It goes from claim to In review with no
  stop. The operator still reviews and merges. A project that wants proof to be enough to merge
  uses auto-merge (ADR 0008) under its own branch rules; this decision does not opt any project
  in.

## Consequences

- Items need a class and predicted paths before Ready (the Ready contract in `docs/plan.md`),
  so the class can be checked before work starts and again against the diff.
- The adapter gains an architecture-paths key and a `hygiene` command, changed with
  `docs/adapter.md` in the same pull request when built.
- The journal vocabulary (ADR 0005) gains a result kind per stage. The foreman's wake budget
  covers failed stages as it covers a failed verify.
- A routine item can still do harm in a path the adapter did not name; the list is the project's
  to keep right, and a retro that finds such a case adds the path.
- More of the operator's time goes to design, less to reading routine diffs. The test for this
  decision is whether rework on routine items stays low as the operator reads them less.
