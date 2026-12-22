# The design of `hyp ui`

Locked on 2026-12-22 (`docs/adr/0031-ui-design-and-conductor-inside.md`). The rules on what the
UI may read and do are in `docs/adr/0027-terminal-ui.md`.

**The idea:** each lane is a conversation. Pick one on the left, read its work in the middle,
see its numbers on the right. What needs the operator is always in sight.

## The window

- **Top line, always:** project, the views (Lanes, Board, Telemetry), 5-hour and weekly quota
  with a mark at even pace, lanes in use, main's CI, and how many items need you.
- **Bottom line, always:** the keys that work here, most useful first.

| Width in columns | Shows |
|---|---|
| 160 and up | Lane list (40), conversation, telemetry (38) |
| 120 to 159 | Lane list and conversation; `t` swaps telemetry in |
| Under 120 | One at a time; `esc` goes back to the list |

A key means the same at every width. At 160 and up, where the telemetry is already on screen,
`t` hides and shows it. The board takes the list's and the conversation's room, with the
telemetry beside it at 160 and up.

The top line names only the views that are built. What is not known is left out; an old quota or
CI reading, or an old snapshot, shows its age. As the terminal narrows the quota bars shorten,
then the snapshot's age goes while it is fresh, then the other views' names and the project.

## Lanes (home)

- **List.** Conductor first, then Needs you, Working, Up next. Two lines a lane: state, title
  and age, then the latest line, lines changed. Opens on the first item that needs you. A lane
  that finished since you last looked says `new`.
- **Conversation.** Above it: the item and the detail level, what the operator must know (it
  cannot be read, it is scrolled up, the lane has given no sign of life), and the path (Claimed,
  Building, Verify, Push, CI, Approval, Merged). Where the path does not fit, only the step the
  lane is on is named. Then blocks, text at most 72 cells wide:

  | Block | Drawn as |
  |---|---|
  | Text | Plain text, no frame, an empty line around it |
  | Reading, searching | One folded line: the folders by name, counts and time |
  | Thinking | A line of its own, with its time |
  | Edit | A raised box: file, lines changed, the diff. A new file is one line that opens |
  | Command or test | One line: result, summary, time. Opens to its output |
  | Commit | One line with its subject |
  | Running now | Live line with elapsed time |
  | The full verify | The same line whether the lane or its Stop hook runs it, and a bar against the time it last took, where that is known |
  | Question for you | A card with lettered answers |

  A command counts as reading only by its parts (`internal/view`, `ParseCommand`). A test whose
  output names a failure has failed, whatever its exit code; one that went to the background has
  not passed. The end of a turn is drawn only when it ended badly, or in Verbose.
  The card is the last thing in the conversation, on the needs-you surface. Its letters answer
  only while it has the focus, which `enter` on the item or a click on the card gives it. After
  an answer it shows what was chosen. An item waiting for approval has a card too, with its
  checks and the pull request's link, and nothing that approves or merges. The question is what
  the lane asked up to its first question mark, and a choice "a) Title: what it means" is split
  at the colon. Under the card, or alone, one line says what an idle lane waits for.
  `v` or a click on the level sets the detail, the same for every lane. Summary folds every call
  but the running, failed and refused ones. Normal is the table above. Verbose folds nothing and
  opens commands. `↑` `↓` go to the next line that opens, and scroll where there is none;
  `enter` or a click opens it. Scrolled up, the view stays put; at the bottom, or on `G`, it
  follows again.
- **Note box.** Only with `[lab] conversation = true`, at the foot of the conversation of an
  item that holds a lane, and not while a question has the focus. `m` or a click gives it the
  keys, `esc` takes them back; it takes several lines, sent as one. `enter` shows the
  `hyp lane say` command, `y` runs it and `n` goes back to the text; leaving the box drops a
  waiting yes. A refusal is shown above the box, and the text is kept. Each note of the lane's
  run stands in the conversation where it was said, marked `sent`, then `seen` once the journal
  says a brief carried it to the lane.

  ```text
   before the note

  > mind the cache                                          sent

   > start with the CSV writer
   hyp lane say -C /work/acme-widgets -- PVTI_w1 'start with the CSV writer'
   run it? y/n
  ```
- **Diffs.** An edit shows the first ten lines of its diff and opens to the rest, up to 2,000.
  The diff is the stream's own patch: an edit without one is its file name alone. `d` shows the
  lane's commits against its base, read-only, until `d` or `esc`; uncommitted changes are not
  in it, since comparing them could run the worktree's filters.
- **Telemetry.** This lane's cost, time, tokens, context, activity, done-when list, files,
  model, effort, refused commands and wakes.

## Conductor: where the plan is discussed

One conversation per goal, listed under the Conductor row; an old one can be reopened.

1. **Discuss.** Say what you want. It reads the board and the code, asks, and argues trade-offs.
   This can take as many turns as it needs, and no card appears until it has a proposal.
2. **Propose.** A card shows each slice: files, done-when, size, order. Edit it, or keep talking
   and get a new card.
3. **Yes.** The UI runs the command on the card. The slices go to the board and lanes take them.
4. **Follow.** The conversation links to its lanes. A lane's question is answered in the lane.

`o` opens the same conversation in the full harness, for long design work, images, or anything
the UI does not draw. In Rex it opens in a pane beside the UI, and the UI sends the
conversation nothing until that pane is closed. In any other terminal it takes the UI's place,
and the UI returns when it closes. What was said there is not drawn in the UI. `o` is hinted
only on a conversation that has started.

- **Head.** What it is, or the title of a conversation that was reopened, and the model that
  answers. Without the side panel it has the cost too.
- **Box.** Takes several lines and pasted text. `enter` sends, `ctrl+j` or `alt+enter` starts a
  line, `esc` leaves the box to scroll. A running turn is the conversation's last line, with its
  time; `ctrl+x` stops it, in the box or out of it.
- **Card.** On the needs-you surface while it waits: what the set adds, splits, changes and
  promotes, counted at the end of its first line, then each item with its priority, size and
  class, a warning of `hyp board apply`'s, the exact command, and the answers. Verbose shows the
  whole diff. Answered, it is on the raised surface: applied, with its slices linked to their
  lanes, failed, with what the command said, or in two lines when dropped or set aside.
- **Answering it.** `y` runs the command, `e` asks for what to change, `n` drops the card.
  - In the empty box the letter only lights its answer, and `enter` gives it. Any other key makes
    the letter the first of a message, and `esc` takes it back. One key cannot be enough here: a
    message may start with y, e or n, and a yes must be to that card and that exact command
    (ADR 0031, point 4). Once the box holds text, the letters are letters. `o` works the same way.
  - With the focus on the card, which `enter` on an empty box or a click gives it, one key or one
    click answers, and a digit opens that slice's lane.
  - A yes counts only while the command is on screen. Sending a message sets the card aside.
- **Side panel.** What it can see, what the conversation has cost and holds, and what it may do,
  only after your yes, and never. Under 160 columns `t` swaps it in, out of the box.

What a model writes is markdown: prose in lines of at most 72 cells, tables in columns with their
cells wrapped (as a list of each row where even the words do not fit), code on the raised surface.
A link shows where it goes unless its words do.

## Board and Telemetry

- **Board.** Columns Inbox, Ready, Working, In review and Done today; items in Needs you sit in
  the column they came from, marked. A card has its number, priority, size, title, live step or
  what it waits on, cost and age. Long columns end in "5 more". A card moves only by an act:
  `ctrl+p`, promote, shows the `hyp board apply` diff and applies it on a yes.
- **Telemetry.** Weekly quota against even pace, lanes over time, today's numbers with a
  seven-day trend, cost by lane, and recent events. A number that was not measured is left out,
  never guessed; an old one shows its age. `T` opens it (`t` is the sidebar). Days are UTC.
  Merges are those lanes made, as the journals tell: one made outside any lane is not counted.
  In a chart a gap is blank and a measured zero is a baseline.

## Colour

A colour has one meaning, and always comes with a mark or a word, so nothing depends on colour
alone.

| Meaning | From the terminal | Mark | Tidefox Blue |
|---|---|---|---|
| Hyperion: selection, conductor, charts, working | blue | `◈` `●` | `#73a2ff` |
| Needs you, and nothing else | orange: half red, half yellow in OKLab | `◆` | `#f2a56d` |
| Passed, added | green | `✓` | `#a5e366` |
| Failed, removed | red | `✕` | `#ed6b6b` |

- **Default:** ask the terminal for its background, foreground and ANSI colours, and mix panels
  and tints from them. Text is adjusted until it reaches 4.5:1 on the surface it sits on.
- **No answer from the terminal:** the 16 ANSI colours, with yellow for
  needs you, and no filled panels.
- **`NO_COLOR`:** marks and bold only.
- **Tidefox Blue surfaces:** background `#141414`, panel `#1b1b1b`, raised `#232323`, selected
  `#252d3c`, needs you `#3a2d25`, added `#2d3725`, removed `#3a2524`, border `#3b3b3b`; text
  `#f2f2f2`, secondary `#d9d9d9`, dim `#979797`.

## Keys

Everything a click does has a key.

| Key | Does | Key | Does |
|---|---|---|---|
| `↑` `↓` | Move | `n` | Next item that needs you |
| `enter` | Open | `c` | Conductor |
| `space` | Peek without leaving | `b` | Board, and back |
| `esc` | Back | `t` | Telemetry |
| `v` | Detail | `ctrl+p` | All commands |
| `d` | Diff | `o` | Open in the full harness (conductor) |
| `?` | All keys here | `q` | Quit |
| `p` | Pacing | `T` | The Telemetry view, and back |
| `m` | Write the lane a note (conversation) | | |

A letter answers a question only while its card has the focus. Every act shows its `hyp`
command first and runs on a yes. Approving and merging stay on GitHub; the UI links there.

## Build order

Each step is its own pull request with a picture of the screen, and leaves the UI usable.

1. Colours: read the terminal's palette, derive the shades, Tidefox Blue, the fallbacks. Check
   first that the palette answer arrives inside Rex and over ssh.
2. The window: top line, bottom line, three widths.
3. The lane list.
4. The conversation blocks and the path line.
5. The telemetry sidebar.
6. The board.
7. The Telemetry view.
8. The conductor, behind `[lab] conversation`, with `o`.
