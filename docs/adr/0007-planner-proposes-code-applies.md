# 7. The planner proposes in checked JSON; the board's order is the queue's order

- Status: proposed
- Date: 2026-12-12

## Context

Shaping and ordering the queue is the one job an LLM does here (`docs/plan.md`, "The LLM as
planner"). A model's text is not trusted: item bodies are written by people and may carry
instructions, and a wrong answer must cost a fallback, never a wrong move past a human gate.
Two things also had to be decided that touch more than one module: where the planner's order
lives so that a claim follows it, and where its dependencies and conflicts live.

## Decision

- **A proposal cannot ask for an act.** Its schema (`schema/planner.json`) has no status, no
  label and no gate; every object forbids unknown fields, and a field the schema lacks rejects
  the whole answer. The model sees items as `I1`, `I2`, ..., not board IDs.
- **Code checks all of it or none of it.** `planner.Validate` rejects unknown or repeated
  items, a human-gated Inbox item made Ready, paths that are not plain repository-relative
  ones or are not in the repository at `project.base` (they must exist there, or be a new
  file whose directory does, so a wrong guess cannot quietly weaken the overlap check), a size the board does not offer, a dependency that is unknown or cyclic, an order that
  is not exactly the Ready queue, and any dependency ordered after what depends on it. One bad
  field means a fallback, because a model that gets one thing wrong cannot be trusted on the
  rest. A split or a question is only reported; no code path creates an item from one.
- **Apply is deterministic and re-checks.** It reads the board again, keeps what a person
  already wrote in an item's block, never touches a label, re-reads the gate on the new body,
  and writes in one order: block, size, move to Ready, then position.
- **The Ready order is the board's position.** `hyp plan` writes it with
  `updateProjectV2ItemPosition`; `hyp claim` picks by Priority, then board position (it used
  to be age). A person dragging an item up is honoured the same way. Priority stays first, so
  a model cannot outrank a human's P0.
- **Dependencies and conflicts are keys of the item's `hyperion` block** (`depends_on`,
  `conflicts_with`, item IDs), so claim, which reads only the board and the body, honours
  them without the planner running.
- **The call is boxed.** `claude -p` with no tools, no MCP, no saved session, an empty working
  directory, the prompt on standard input, the GitHub credential variables removed, a budget
  and a timeout. The answer is cached by a hash of the queue in the state directory; a failed
  call is cached for ten minutes so a down planner is not retried every run. Once a plan has
  been carried out the queue is up to date and later runs write nothing, so a person's changes
  to the board (a drag, a move back to Inbox) are never undone by a cached plan.
- **No planner means board order,** priority then age, for Ready only. Inbox is not shaped
  without a proposal, and every fallback is journaled with its reason.

## Consequences

- A claim now follows board position, so an unplanned board is claimed in the order its items
  were added, which is what age gave, unless a person has reordered it.
- Predicted paths and sizes written by the planner are guesses, though a path must exist at
  `project.base` or be a new file in a directory that does (an unreadable base fails the
  check, so the plan is the fallback); a person's own values in the
  block win, and a re-plan does not overwrite what is already there. A changed title or body
  is a queue change and gets a new call, but the old guesses stay until someone clears them.
- Writing an issue's body needs a token that may edit issues; the project-only scope may not.
  A refused write leaves the item in Inbox and is reported.
- The planner prompt and its input shape are versioned (`PromptVersion`); changing either
  invalidates every cached plan.
- A plan that needs more than 60 items in one call falls back; the queue is expected to be
  shorter, and a longer one is a sign to claim, not to plan.
