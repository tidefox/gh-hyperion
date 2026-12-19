# 20. Optional ticket fields, a ruling state in Needs you, and derived work tier

- Status: accepted
- Date: 2026-12-19

## Context

The Ready contract (`docs/plan.md`, "The Ready contract") requires `acceptance`, `paths`,
`done_when` and `class` in an item's `hyperion` block and `Size` on the board. That tells a
lane what to change and how to prove it, but leaves three gaps as boards grow and work runs
across sessions:

- **Context and boundaries live only in free prose.** Lanes spend turns rediscovering why a
  slice exists, which files to read first, and what neighbouring work to leave alone. Keeping
  those structured in the `hyperion` block lets `hyp brief` surface them consistently ahead of
  the lane's rules without making simple items heavier to write.
- **Open design questions sit unseen in Inbox.** When shaping or running an item turns up a
  question only the operator can decide, putting it in an Inbox draft hides it in the backlog
  instead of surfacing it alongside other work waiting on the operator.
- **Work tier should not be another hand-set field.** Upcoming work (M2) classifies items into
  tiers from their `class` and `Size`. Adding a manual `tier` field to the `hyperion` block
  would duplicate those two inputs, let them drift, and give a model or planner a way to lower
  an item's tier without changing its `class` (ADR 0014).

## Decision

**1. Four optional ticket fields extend the `hyperion` block without changing the Ready contract.**

All four fields are optional; an absent or empty value means unset. The Ready contract keeps
its five required fields (`acceptance`, `paths`, `done_when`, `class` and board `Size`), so
items without these fields parse, promote and claim unchanged. Unknown keys and invalid values
still refuse the item, as today.

| Key | Type | Limits and checks |
|---|---|---|
| `goal` | string | One line stating the outcome. No `\n`, `\r` or `\x00`; at most 256 bytes. |
| `why` | string | Motivation or context; may span lines. No `\x00`; at most 1000 bytes. |
| `out_of_scope` | list of strings | Explicit non-goals for this slice. At most 50 entries; each non-empty (not whitespace-only), no `\x00`, at most 1000 bytes. |
| `pointers` | list of strings | Repository paths or URLs worth reading first. At most 50 entries; each non-empty, at most 1000 bytes. Each entry is either an `http://` or `https://` URL (valid URL with a host, no whitespace or control characters) or a repository-relative path checked by the same rules as `paths` (cleaned, no leading `/`, no `..` leaving the repository, no globs, backslashes or control characters). |

- **Hints, not scope.** `pointers` are reading hints only; they never count toward path
  overlap or architecture-path classification (only `paths` does).
- **Shown ahead of the rules.** When any of the four fields is set, `lane.Brief` renders the
  non-empty ones in order (`goal`, `why`, `out_of_scope`, `pointers`) ahead of
  `## Rules of this lane`, and omits any that are empty so items without them render
  unchanged. Like the issue body, they are task data and never a source of lane rules.

**2. A question for the operator is a `Needs you` item of kind `ruling`.**

- **Needs you kind.** `ruling` is a valid Needs you kind (`foreman.KindRuling`) that is never
  wakeable: a lane cannot answer a question meant for the operator, so `wake-decision` always
  returns `needs-you`.
- **The `ruling` block field.** The `hyperion` block gains an optional string field `ruling`
  (no `\x00`, at most 1000 bytes) holding the open question while a ruling is awaited. An item
  with a non-empty `ruling` field cannot be claimed (`hyp claim` passes over it, naming the
  open ruling) or promoted to Ready (`hyp board apply` refuses it).
- **Asking for a ruling.** `hyp needs-you --kind ruling --reason <question> <item>` scans
  `<question>` with `commands.scan`, writes `ruling = <question>` into the item's `hyperion`
  block (for both drafts and issues), moves the item to `Needs you`, posts the one-line
  `hyperion: needs you: ruling: <question>` comment on the issue when the item is an issue,
  and journals `needs_you` with `failure_kind = "ruling"`, `reason = <question>` and
  `previous_status` (the item's board status before the move).
- **Recording an answer.** `hyp ruling <item> --answer <text>` records the operator's decision
  in deterministic code:
  1. Refuses without writing if `<item>` is not currently in `Needs you`, if it is not awaiting
     a ruling (neither a non-empty `ruling` field in its `hyperion` block nor a latest
     `needs_you` journal entry of kind `ruling`), or if `<text>` is empty, contains `\x00`,
     exceeds 4000 bytes, or is stopped by `commands.scan`.
  2. Writes the answer into the item's body first, appending a dated entry (question and
     answer) under `## Rulings` and clearing `ruling` from the `hyperion` block, scanned
     before the write. Storing the record in the body works identically for drafts and issues
     and makes the answer visible to any lane that later reads the item.
  3. Moves the item back to its previous status: the `previous_status` recorded on the latest
     `needs_you` journal entry (`Ready`, `Inbox`, `In progress` or `In review`; returning to
     `Ready` still checks the Ready contract and falls back to `Inbox` if it is not met). If
     no `previous_status` is in the local journal (for example, answered from another host),
     moves to `In progress` when the item's `Lane` field is set, else `Inbox` (fail closed:
     never promote an item to `Ready` without proof it was already there).
  4. Appends a `ruling` entry (`KindRuling`) to the item's journal with `question`, `answer`,
     `from_status` and `to_status`.

**3. Work tier is derived from `class` and `Size`, never set by hand.**

- Work tier (named here; M2 defines its levels, mapping and behaviour) is always computed by
  code from `class` (`routine` or `architecture`) and board `Size` (`XS` to `XL`).
- `tier` is **not** a key in the `hyperion` block; `ParseSpec` continues to reject it as an
  unknown key. As with the existing push-time `CODEOWNERS` review tier on the board, nothing
  in the item's text can set or lower it by hand.

## Consequences

- Items with no new fields stay valid everywhere; adoption of `goal`, `why`, `out_of_scope`
  and `pointers` is incremental.
- Open design questions surface in `Needs you` (and so in `hyp brief --me` and `hyp next`)
  instead of being lost in `Inbox`, and answered rulings stay attached to the item body and
  the journal as permanent history.
- Because `previous_status` lives in the local journal, answering a ruling from a different
  host than the one that raised it falls back safely to `Inbox` (or `In progress` if a lane
  is active) rather than risking an unintended promotion to `Ready`.
- The journal vocabulary (ADR 0005) gains `ruling`, and `needs_you` records `previous_status`
  when moving an item into `Needs you`.
- Left to the follow-up slices: parsing, validation, brief output and `docs/adapter.md` for
  the four ticket fields (M1 slice 2); `KindRuling`, `hyp needs-you --kind ruling` and
  `hyp ruling` with fake-`gh` tests (M1 slice 3); and the tier levels and derivation from
  `class` and `Size` (M2).
