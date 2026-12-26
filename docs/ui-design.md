# The design of `hyp ui`

Locked on 2026-12-22 (`docs/adr/0031-ui-design-and-conductor-inside.md`). The rules on what the
UI may read and do are in `docs/adr/0027-terminal-ui.md`.

**The idea:** the lanes are tracks on a map, and each lane is a conversation. See on the map where
all the work is, open a lane to read it, and see its numbers on the right. What needs the operator
is always in sight.

## The window

- **Top line, always:** project, the views (Map, Lanes, Board, Telemetry, Settings), whether the foreman runs
  ([Foreman](#foreman)), 5-hour and weekly quota with a mark at even pace, lanes in use, main's CI,
  and how many items are blocked and how many are to review ([Colour](#colour)).
- **Bottom line, always:** the keys that work here, most useful first, and at its end, from 120
  columns, the build's version: a tag, or the last tag and the commit built (`v0.4.0+dc26f40`), with
  `modified` where files were not committed. `?` says it at every width.
- **Lines between things.** A ruled line stands between two panes side by side, between the sections
  of the side panel, and between the board's columns.

The UI opens on the map. The board, the Telemetry view and the Settings view go back to it, or to
the lanes when the operator went there last (`M`). A lane opened on the map has the screen, with its telemetry beside
it where there is room, and `esc` goes back to the map.

The widths of the Lanes view:

| Width in columns | Shows |
|---|---|
| 160 and up | Lane list (40), conversation, telemetry (38) |
| 120 to 159 | Lane list and conversation; `t` swaps telemetry in |
| Under 120 | One at a time; `esc` goes back to the list |

A key means the same at every width. At 160 and up, where the telemetry is already on screen, `t`
hides and shows it. Swapped in over a conversation, `t`, `esc` and `enter` go back to that
conversation, and the arrows choose nothing under it. The board, the Telemetry view and the
Settings view take the whole width; on the board `t` puts the selected card's telemetry beside it at 160 and up.

The top line names only the views that are built. What is not known is left out; an old quota or
CI reading, or an old snapshot, shows its age. As the terminal narrows the quota bars shorten,
then the facts go, then the project, then the names of the views that are not on screen. An old
snapshot's age stays.

A click on a view's name opens that view. On the view already on screen it does not toggle it away,
and from a conversation entered on the board, Board goes back to the board. A click on the count of
what is blocked or to review does what `n` does, or opens the conductor when only its cards wait.
The rest of the top line takes no click, and none of it does while an overlay is open. A text box
that had the keys keeps its text.

## Map (home)

Where a card stands says how far its work has come.

- **Tracks.** Every item in a lane, in review or in Needs you has a track of its own, from the queue
  to the base branch: solid where the lane has been, thin where it has yet to go. The tracks are in
  the order of their lanes and an item keeps its track as it moves along it.
- **Columns.** Queue holds the Ready items. A lane's card is in Building; in Checks from its full
  verify until its CI has passed; and in Needs you once the item waits for the operator, by its
  status or because the next step is the review. The column's name counts blocked and to review.
  What was merged today is behind the base branch's line, the latest first.
- **Cards.** State and title; what the lane does now, by the same rules as the list's second line,
  or the step that failed; number, lane, time and cost. `new` as in the list. A title takes a second
  line where the terminal is at least 33 lines high, and stands without its type and scope
  (`fix(ui):`). A lane's card also says who works on it: the harness and effort, and the model flush
  right as the cost is. Where they do not fit the effort goes first, then the harness is `Claude`
  for `Claude Code`, then only the model is left. Where all the lanes still fit on the
  screen their cards have a line more for it; else it takes a line that is left over, or is left out.
- **CI on a card.** Once a lane has pushed and is idle, its CI is what its card is about, in place of
  its last words, until it works on its next commit:

  | State | The card says |
  | --- | --- |
  | Checks run | `☁ CI running  3 of 6  4m` in the cloud's violet: the checks passed of those that count, and the time since the push, as the foreman's deadlines count it |
  | The push was not read yet | `CI running  4m`, without a count; `CI not read yet` after 5 minutes |
  | No check has begun | `CI not started yet`, with no light, bar or violet |
  | Passed | `CI passed  6 of 6` in green |
  | Failed | `CI failed  lint, test` in red; names that do not fit are counted |
  | It did not run, did not start or did not end in time | `CI did not run`, `CI never started`, `CI not done in time  5 of 6` in red |
  | The pull request is in conflict | what the foreman's reading says, in red |

  - The cloud's mark goes where the words alone fill the line.
  - An item that needs you, and a lane that works on beside its CI, keep their words and have CI on a
    line below them, before the crew. On cards without a spare line it stands at the end of theirs,
    as its mark where there is no room for words. Needs you says nothing of a push nobody has read.
  - The bar at the card's foot is the share of the checks that passed, also without motion.
  - Its mark is a half disc, `%` with the plain marks, which tells it from a lane at work.
  - The count is the snapshot's: each tick of the foreman reads the pull requests and the next one's
    snapshot has them, so it is one to two ticks old, by default up to about two minutes. Past 5
    minutes the card says `seen 12m ago` in place of the running time, and nothing on it moves. A
    reading of another commit than the one pushed last does not count.
- **Zoom.** Five levels: one line an item, small cards without empty lines, the cards above, large
  cards with the whole title and the lane's latest three steps, and closer. The wheel over the map
  zooms on what is under the pointer, which stays there; the turns that come within 0.12 seconds are
  one level. `+` or `=` goes a level nearer and `-` one further out, around the selected card. Under
  33 lines the cards are small already, and that level is left out. The bottom line names the keys
  that do something, as far as it has room. The level is kept while the UI runs, and the selected
  card stays selected and on screen.
- **One line an item.** Furthest out, so that a full board fits on a screen: each item is its mark,
  its number and its title without type and scope, cut to its column, with no empty line between.
  The five columns share the width, at least 13 cells each, so all of them fit 80 columns. The
  marks say the state without colour: queued, working, in CI, passed, failed, blocked, to review; a
  merged item's check is in the merged column. `new`, what the lane does now, time and cost are
  left out. Needs you and the selected item keep their surfaces. Tracks, waiting lines, dots,
  arrows and clicks are as at the other levels.
- **Closer.** Each lane's track opens into the steps it took, as cards joined by the track's line:
  - A step is what the lane did in a few words, what came of it and how long that ran, from one
    second up: read, edited, tested, committed, the local verify, a command. Reads in a row are one
    step, and so are edits, passing tests and commands. Words, thoughts and `git add` are none.
  - What failed or was refused is a step of its own, with a red mark and what it said.
  - The last step is what goes on now: the running call, CI with its count, the question
    that blocks the lane, on the needs-you surface, or the review. Before these two stands
    how CI is.
  - At most eight are drawn. The first of them then says how many came before; `enter` shows all.
  - The latest steps of all lanes are in one column, so that what each does now is seen together.
    The lane's name stands over its track, with number, time, cost and who works on it where they
    fit, and stays on screen as the steps scroll.
  - Queued and merged cards have their whole title. Waiting lines, dots, arrows and clicks are as
    further out.
- **Ground.** Dots, every fourth cell of every second line. They belong to the map, so they move with
  the cards and scrolling is seen. None with `NO_COLOR`.
- **What waits on what.** A dotted line joins a queued item to the track of each running one it waits
  on.
- **Moving.** The arrows go to the nearest card in their direction. The map scrolls to the selected
  card where it is wider or higher than the screen; the columns' names stay. `enter` or a second
  click opens the item: its card, its conversation, or else its telemetry.
- **Moving the map.** It is a canvas: dragging it, `shift` with the arrows or `H` `J` `K` `L`, or a
  wheel that goes sideways moves it any way, also past its own edges and where all of it fits; a part
  of it always stays on screen. It stays where it was put until an item is chosen with the keys; a
  click chooses without moving it. `0` goes back to the nearest level at which all of it is on screen.
- **Overview.** Where a part of the map is off a screen of at least 80 by 20 cells, the whole of it is
  drawn small in the lower right corner with the part on screen marked. A press on it, or a drag over
  it, takes the screen there. It moves to the left corner rather than cover the selected card.
- **Movement.** The ground is space, and Hyperion is a ship. What moves is at work, and what waits for
  the operator stands still:
  - A lane in a turn has a turning mark, a bar at the foot of its card (how far a local verify is
    by the last one's time, else a light that goes to and fro), and an engine: a flame behind the
    card, with puffs that drift back along its track, and a nose ahead. A lane just claimed burns
    longer for 1.2 seconds. While an item's CI runs its half disc turns, the bar has its share of
    the checks or that light, and a light runs on the part of the track still ahead. From a map of
    about 145 columns the track before Building is up to 10 cells long, so that this shows.
  - What was just merged rams the pile of today's: it draws back, flies into its place and a little
    past it, and only then is the pile pushed down. In flight it has a green outline on the ground's
    own colour, not the surface of the cards it hits. The map shakes by one cell for 0.2 seconds, sparks
    fly, and Hyperion flies by. It is over in 3.2 seconds. Several at once go one after the other.
    Zoomed in, with the pile off the screen, it hits the screen's edge and goes on to its place.
  - A merge is shown, also where the item was on no View between its track and the pile. With
    another view in front it waits for the map, for 10 minutes at most. One that came or played
    while the terminal had not the focus is shown when that comes back, or when the map next shows
    after that, however long it was, if its card is still in today's pile. A terminal reports only
    the focus, not whether its window can be seen, so a merge watched in an unfocused window plays
    twice. At most the five newest play; the others are in the pile at once. What was merged before
    the UI was opened, and a lane closed without a merge, ram nothing.
  - A merge that landed while nothing was read, as while the machine slept, is shown when reading
    goes on. A lane that left the map is forgotten after 10 minutes of reading; a time of more than
    a minute between two reads does not count.
  - News sends one ring through the ground's dots: green from a merge, blue from a claim, red from a
    step that failed, orange from an item that starts to need the operator.
  - Other cards glide to their new place when their lane goes on, and the map glides from one level or
    place to the next while the dots stretch into streaks.
  - While the foreman runs, some of the dots brighten and fade, and a comet passes every 23 seconds.
    While no lane works, Hyperion cruises behind the cards for 16 seconds of each minute.
  - None of it changes where a card is for a click or a key, and only a card that is flying
    passes over another.
  - It is drawn 12 times a second while something is at work, 4 times while only the foreman runs,
    6 times on a cruise, 25 to 60 times for the seconds a ring, a merge or a glide takes, and not at
    all otherwise, or with another view or a panel in front. `HYP_UI_MOTION=off` stops it.
- **What Hyperion does.** The line at the map's foot says it: how many lanes are at work, in CI,
  blocked and to review; or that it is halted, paused or not running, and why; or why it claims
  nothing. At its end is the last thing that happened. A click opens the foreman's panel.
- **Beside it.** The selected item's telemetry from 160 columns; `t` swaps it in below that. Above
  its numbers, so that the operator can often decide without opening the lane:
  - What the item is for: the goal its contract names, if it names one.
  - What an item in Needs you asks or waits for, whole and wrapped: the question with its lettered
    choices on lines of their own and the recommended one marked, or the reason. Nothing is answered
    from here; `enter` opens the card.
  - The lane's own summary, `.hyperion/pr-summary.md` in its worktree. At the top of the panel it
    takes the lines that the question and the numbers leave, and at least 12; where it is longer,
    the last of them says how many are left out. It is read for the selected item only, aside from
    the drawing, and again as the clock ticks. A link or a file that is not a regular one is not
    read, and no more than 12000 bytes are.
  - The lane's latest five steps, as on its track close up.
  - The question and the summary are drawn without control and direction characters or HTML
    markup. What stands between tags or in a comment is shown.
- **Scrolling the panel.** The wheel over it moves a line, `pgup` and `pgdown` on the map a page.
  Scrolled, the summary is whole and the numbers follow it. While there is more under the panel,
  its last line says so. Choosing another item starts it at the top. The same holds where `t`
  swaps it in.
- An empty part says so: nothing is ready (and how many are in Inbox), no lane is running.

## Lanes

- **List.** Conductor first, then Needs you, Working, Up next, each with its count, Needs you with
  one for blocked and one for review; a folded group has a mark. A lane whose pull request is to
  review is in Needs you, also while its board status is In review. Two lines an item and an empty
  one: state, title and age, then what it does now and the lines changed (`+35 −10`). Opens on the
  first item that needs you.
  - The second line, by the first that holds: `Blocked: ` with the question or the reason;
    `Review: approve PR #52`; `⌂ Running the local verify`; its CI; `Reading …`, `Editing …` or
    `Running …` for the call still running; the last thing said. A Ready item says
    why a claim would pass it over (below), `Waits on #41` or `Ready for a free lane`.
  - The age counts from the question or wait, else from the claim. A lane that finished or
    asked since you last looked says `new` in its place.
  - `v` and `d` work from the list on the conversation beside it.
  - An item whose conversation was entered stays the selected one until it is left: the highlight,
    the telemetry and the acts are its. The wheel over the list then moves nothing; a click on a
    row leaves the conversation.
- **Conversation.** Above it: the item and the detail level, what the operator must know (it
  cannot be read, it is scrolled up, the lane has given no sign of life), and the path (Claimed,
  Building, Verify, Push, CI, Review, Merged). Where the path does not fit, only the step the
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
  | The full verify | `⌂ Local verify`, the same line whether the lane or its Stop hook runs it, and a bar against the time it last took, where that is known |
  | Question for you | A card with lettered answers |

  A command counts as reading only by its parts (`internal/view`, `ParseCommand`). A test, a build
  or the full verify has passed or failed only as its answer shows (`internal/view`, `Tested`):
  output that names a failure is one, whatever the exit code, and so is a file `gofmt -l` lists.
  Where a pipe or a later command hides the exit code and the output says neither, or the command
  went to the background, the line has the plain mark of any command. A commit is drawn as one only
  when it was made. Of the harness's Stop hooks only `hyp hook verify` is the full verify, known by
  the line it signs its answer with. The path shows a failed Verify until the lane goes on to fix
  it; a turn that broke off for another reason is a failed Building. The end of a turn is drawn
  only when it ended badly, or in Verbose. The card is the last thing in the conversation: `◆
  Blocked` on the needs-you surface, or `◇ Review` on the raised one. Its letters answer only while
  it has the focus, which `enter` on the item or a click on the card gives it. After an answer it
  shows what was chosen. An item to review has a card too, with its checks and the pull request's
  link, and nothing that approves or merges. The question is what the lane asked up to its first
  question mark, and a choice "a) Title: what it means" is split at the colon. Under the card, or
  alone, one line says what an idle lane waits for; an item that needs you is "Paused" only once
  its lane's turn has ended. `v` or a click on the level sets the detail, the same for every lane.
  Summary folds every call but the running, failed and refused ones. Normal is the table above.
  Verbose folds nothing and opens commands. `↑` `↓` go to the next line that opens, and scroll
  where there is none; `enter` or a click opens it. Scrolled up, the view stays put; at the bottom,
  or on `G`, it follows again.
- **Note box.** Only with `[lab] conversation = true`, at the foot of the conversation of an item
  that holds a lane, and not while a question has the focus. `m` or a click gives it the keys,
  `esc` takes them back; it takes several lines, sent as one. `enter` shows the `hyp lane say`
  command, `y` runs it and `n` goes back to the text; leaving the box drops a waiting yes. Text
  pasted while it asks goes back to the box with it. When the lane ends the box keeps the keys,
  says so and sends nothing, until `esc`. A refusal is shown above the box, and the text is kept.
  Each note of the lane's run stands in the conversation where it was said, marked `sent`, then
  `seen` once the journal says a brief carried it to the lane.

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
- **Telemetry.** For the selected item, in sections; one with nothing known is left out.
  - This lane: harness, model, effort, cost, time, tokens out, context. The context has a meter
    while it can still fill, so not while the lane waits or is closed. An old figure shows its age.
  - Activity: tool calls from the first to now, each cell in the colour of the work most of its
    calls did, over a legend of the kinds: reading, editing, testing, running.
  - Done when, Files (`none yet` for a headless lane that changed none), Setup (refused
    commands, wakes).
  - Below these, when there is something to say: the pull request with its checks and the
    issue's link, proof, paths, and More (tier, parked, a quiet heartbeat, the last
    journal entry, time in turns, tokens in and cached). The heading This lane links to the
    issue too.
  - Where neither the list nor the conversation is beside it, the item's title heads it.

## Conductor: where the plan is discussed

One conversation per goal. The Conductor row says when a proposal waits for your yes. The
conversations are listed under it, to reopen an old one, only while the cursor or the keys are
the conductor's, and not while the one on screen is the only one.

1. **Discuss.** Say what you want. It reads the board and the code, asks, and argues trade-offs.
   This can take as many turns as it needs, and no card appears until it has a proposal.
2. **Propose.** A card shows each slice: files, done-when, size, order. Edit it, or keep talking
   and get a new card.
3. **Yes.** The UI runs the command on the card. The slices go to the board and lanes take them.
4. **Follow.** The conversation links to its lanes. A lane's question is answered in the lane.

`o` opens the same conversation in the full harness, for long design work, images, or anything
the UI does not draw. It takes the UI's place in every terminal, and the UI returns when it
closes; nothing is sent to the conversation meanwhile. What was said there is not drawn in the
UI. `o` is hinted only on a conversation that has started.

- **Head.** What it is, or the title of a conversation that was reopened, and the model that
  answers. Without the side panel it has the cost too.
- **Box.** Takes several lines and pasted text. `enter` sends, `ctrl+j` or `alt+enter` starts a
  line, `esc` leaves the box to scroll. A running turn is the conversation's last line, with its
  time; `ctrl+x` stops it, in the box or out of it.
- **Card.** On the raised surface, as `◇ Review` while it waits: what the set adds, splits, changes
  and promotes, counted at the end of its first line, then each item with its priority, size and
  class, the words a promotion records as yours, what the diff says beyond that, a warning of `hyp
  board apply`'s, the exact command, and the answers. Verbose shows the whole diff. Answered, it
  says so: applied, with its slices linked to their lanes, failed, with what the command said, or
  in two lines when dropped or set aside.
- **Answering it.** `y` runs the command, `e` asks for what to change, `n` drops the card.
  - In the empty box the letter only lights its answer, and `enter` gives it. Any other key makes
    the letter the first of a message, and `esc` takes it back. One key cannot be enough here: a
    message may start with y, e or n, and a yes must be to that card and that exact command
    (ADR 0031, point 4). Once the box holds text, the letters are letters. `o` works the same way.
  - With the focus on the card, which `enter` on an empty box or a click gives it, one key or one
    click answers, and a digit opens that slice's lane.
  - The focus is one card's. A turn may end with several: only one shows its answers, `enter`
    goes to the latest that waits and a click to any. A card that arrives does not take the focus.
  - Sending a message sets the card aside. Pasted text goes to the box, whatever has the focus.
- **Side panel.** What it can see, what the conversation has cost and holds, and what it may do,
  only after your yes, and never. Under 160 columns `t` swaps it in, out of the box.

What a model writes is markdown: prose in lines of at most 72 cells, tables in columns with their
cells wrapped (as a list of each row where even the words do not fit), code on the raised surface.
A link shows the host it goes to, and the whole address where its words read as another one, unless
its words are where it goes. Characters that show nothing or turn the direction of the text are
left out of all that is drawn, typed and pasted.

## Board and Telemetry

- **Board.** Columns Inbox, Ready, Working, In review and Done today, with a line between each two
  and one under their names; an item in Needs you sits in the column it came from. A card is filled
  by its state: Inbox and Done on a panel, the others raised, blocked and the selected one on their
  own surfaces. A column's name has at its other end how many of it are blocked and to review. Its
  lines are the number (or `draft`) with priority and size, the title, the state, and the facts
  that are known and fit: lane or pull request with its checks, lines changed, cost, time.

  | Column | State |
  |---|---|
  | Inbox | `idea` without a contract, else what the contract lacks, or `ready to promote` |
  | Ready | Why a claim would pass it over, else `waits on #41`, `next free lane`, or `waits for the foreman` while that is held |
  | Working | Reading, Editing, Testing and so on, from the lane's running call; a full verify has a bar of its time against the last one's |
  | In review | `☁ CI running` or `☁ CI failed`, and once it passed `◇ Review: approve PR #52` |
  | Any | `◆ Blocked: ` with the question or the reason |
  | Done | Cost and time |

  Why a claim would pass a Ready item over is said in the claim's short words, such as
  `waits on a ruling`, `waits on a split (Size L)` or `waits on lane 2 (paths overlap)`. The
  foreman judges it at each tick with the claim's own code and puts it in the board snapshot, so it
  is as old as the snapshot. A quota floor or another host's claim lock, which only a claim under
  way finds, is not said.

  A long column ends in "5 more". Inbox and Done show two and four cards until the cursor or the
  wheel goes there. The board opens on the lane list's selection. A card changes only by an act:
  `p` promotes it and `e` changes its priority or size, each a `hyp board apply` whose diff is
  shown first and applied on a yes. The diff is read again at the yes: if the board has moved, the
  new one is shown and nothing is written without another yes. `/` narrows the cards to those whose
  number, priority or title has every word typed: `enter` keeps the filter, `esc` clears it. `p` is
  not the pacing panel here; `ctrl+p` has it.
- **Telemetry.** Panels, side by side as the width allows (150: two over three; 110: two; else
  one), which scroll where they do not fit:
  - *Weekly quota*, one chart per pool: the share used, under the dots of an even pace to the
    pool's target. A reading stands until it is stale, then the chart has a gap; a stale last
    reading shows its age and is not compared with the pace.
  - *Lanes, last hour*: a cell a minute, by state, with the item's number under its bar and a
    legend of the states.
  - *Today* (UTC, as `hyp stats`): each number beside its trend. A gap was not measured, a zero is
    a baseline in the border's colour. Merged and green are green, woken and refused red, money and
    time blue, there and in *Cost by lane*. Merges are those lanes made: one made outside any lane
    is not counted.
  - *Cost by lane*, the dearest first, and *What just happened*, newest first.

  `T` opens it (`t` is the sidebar). `1` to `7` set how many days the trends and the costs cover;
  a lane that ran in them keeps its whole cost. `↑` `↓` choose an event and scroll to it, `enter`
  or a click opens its lane, or its card on the board. `p` opens the pacing panel, a panel for
  each pool with the controls on the selected one's.

## Settings

What this host chooses, and what the project has decided, on one screen (`,`, and back; also
"settings" among the commands of `ctrl+p`). It reads what `hyp settings` lists, beside the drawing,
and again every 5 seconds and after each command.

- **Sections**, with a ruled line between each two: Foreman, Harness, Pools, then Project policy.
  A row is the name, the value, what it does in a few words and where the value came from: a file's
  name, `last run`, `default`, `env HYPERION_MODEL`, `pace override`. Under 150 columns the
  description has a line of its own. The chosen row adds the file's whole path, and whatever the
  row had to cut.
- **What stands in the way** is a `note:` under the row: a variable set in the UI's environment, a
  pace override, or a running foreman, which took its model and effort when it started and keeps a
  `--max-lanes` it was given. A lane width without such a flag, the harness order and the pools are
  read as the foreman goes.
- **Search.** `/` or a click gives the box the keys, and the rows whose name or description holds
  what is typed are left; a section with none is gone. In the box every letter is text. `enter` and
  the arrows go back to the rows. `esc` clears the search, then leaves the box, then goes back.
- **A change.** `enter`, or a second click, on a setting of the host's opens its box: a list where
  the values are a fixed set, else a line of text that starts with the value. An emptied line, or
  `remove the setting`, removes it. Then the confirm step shows the whole `hyp settings set`
  command, which runs on `y` like every act. The command checks the value; its refusal is shown.
- **Project policy** is what `.hyperion.toml` in this checkout says, dim, with no edit hint.
  `enter` says that it is set there through a pull request.
- No secret and no token is read or shown.

## Foreman

The foreman is headless: the UI is where it is seen and managed. It is a process of its own, never
a loop inside the UI.

- **Top line, on every view.** It is never given up; a narrow terminal writes it as `fm`.

  | Says | When |
  |---|---|
  | `foreman running 2h` | The run lock is held; the age is since it started |
  | `foreman stopped 3h` | It was stopped; the age is since then |
  | `foreman ended without a stop, started 5h ago` | The lock is free and no stop is recorded. Nothing says when it ended. Red, with the failed mark; narrow: `fm ended 5h` |
  | `foreman not running` | None ever ran |

  It is read from the run lock, as `hyp foreman show` reads it, so a foreman that already runs
  shows when the UI opens. One that dies is seen at the next look, though no file changes.
- **Panel, `f`.** The state and pid; the model, effort and lane width it was started with; a halt
  or pause and its reason; the last line of this run's log that says why nothing was claimed, and
  how long ago; why the last start from here failed; then `foreman.log`, following its end. `↑`
  `↓`, the wheel and page keys scroll, and scrolled up it stays put; `G` follows again.
- **Start and stop.** `s` in the panel, or `foreman start` and `foreman stop` in the palette. Each
  shows `hyp foreman start` or `hyp foreman stop` and runs it on `y`, like every act. A start that
  fails shows what the command said, and the panel keeps it until a foreman runs.
- **Restart.** In the UI that bare `hyp` opened, a foreman that ends without a stop is started
  again with no yes, at most 3 times ([ADR 0037](adr/0037-open-as-an-app.md)). For the model,
  effort and width the environment comes first, then `hyp settings`, then the last run, then the
  defaults ([foreman](foreman.md), "Settings"). It keeps the run's end time and the claims left
  of its limit ([ADR 0039](adr/0039-restart-keeps-run-limits.md)). One that was stopped, whose end
  time has passed or that had ended before the UI opened is left. After the third, the panel says why it ended.
  `hyp ui` restarts none.
- **Resume.** While a pause or a halt stands, `r` in the panel shows `hyp foreman resume` and runs
  it on `y`; it ends both.
- **Quitting** leaves a running foreman running, and says so on the terminal, with the command that
  stops it.

## Colour

A colour has one meaning, and always comes with a mark or a word, so nothing depends on colour
alone.

| Meaning | From the terminal | Mark | Tidefox Blue |
|---|---|---|---|
| Hyperion: headings, selection, conductor, working, amounts in charts and meters | blue | `◈` `●` | `#73a2ff` |
| Needs you, and nothing else: blocked, or to review | orange: half red, half yellow in OKLab | `◆` `◇` | `#f2a56d` |
| A check on this machine | cyan | `⌂` | `#5fd3d3` |
| A check in the cloud: CI | violet: magenta, a third of the way to blue in OKLab | `☁` | `#cf9bf5` |
| Passed, done, added | green | `✓` | `#a5e366` |
| Failed, removed, nearly used up | red | `✕` | `#f18787` |

- **Blocked and Review.** Needs you is one of two things, in the same words and marks on every view:

  | Word | Means | Look |
  |---|---|---|
  | `◆ Blocked` | The lane cannot go on without you: a question, a failure, a stop | Bold orange; its card on the needs-you surface, its count on a filled chip |
  | `◇ Review` | The work is done and its checks passed: approve it | Orange on the plain surface |

  Blocked comes first in every count. An item in Needs you at a human gate is Review, any other there
  is Blocked, and an item in review whose CI is green is Review too. The board's Status names stay as
  they are, and so does what raises an alarm (ADR 0027, rule 4).
- **Local and cloud checks.** The project's full verify, which a lane runs on this machine, is `⌂
  Local verify`; the pull request's checks are `☁ CI`. While one runs, its mark, words and bar are
  in the colour of its place. Passed is green and failed red for both, and `⌂` or `☁` beside the
  words still says which it was. The map's Checks column counts each.
- **Kinds of work.** An edit is Hyperion's blue and a test a local check's cyan. Reading is dim and
  other commands are in the secondary text's colour, since neither has a meaning of its own.
- **Meters.** Context and quota are blue while there is room, the text's own colour from 75% and red
  from 90%, and their figure is bold from 75%. The bar of a check has the colour of its place.
- **Text.** Headings of views, columns, groups and sections are bold blue, only Needs you, while it holds something, is
  orange, and a heading under one is blue. Titles and issue numbers are bold. What is read is in
  the text's colour, what stands beside it is secondary, and ages, counts, directories and lanes
  are dim. In Done when, a line that is met is green, the one checked now has the colour of what
  checks it. Added lines are green and removed ones red in every count, and a zero is dim. Other
  body text has no colour.

- **Default:** ask the terminal for its background, foreground and ANSI colours, and mix panels
  and tints from them. Text is adjusted until it reaches 4.5:1 on the surface it sits on.
- **Surfaces are told apart.** The conversation, the board and the map are on the background. What
  frames them is on the panel surface: the top and bottom lines, the lists at the sides, the
  palette, the keys and the foreman's panel. What stands on either is raised. A mix goes on until
  the surface has its contrast with the background, so that a light terminal shows the steps as
  well as a dark one; `surfaces_test.go` holds the least of each. The chosen line of a list is on
  the selected surface over its whole width.
- **No answer from the terminal:** the 16 ANSI colours, with yellow for needs you, the bright blue,
  since the other is hard to read on black, and no filled panels.
- **`NO_COLOR`:** marks and bold only; a bar's empty cells are `·`.
- **Plain marks:** blocked `!`, review `?`, local `=`, CI `%`.
- **Tidefox Blue surfaces:** background `#141414`, panel `#242424`, raised `#333333`, selected
  `#2d3951`, needs you `#493729`, added `#313d24`, removed `#3b2424`, border `#5b5b5b`; text
  `#f2f2f2`, secondary `#d9d9d9`, dim `#a6a6a6`.

## Keys

Everything a click does has a key.

A click on a hint in the bottom line presses its key, also while a text box or the palette has the
keys, and types nothing into the text. A hint of several keys, such as move or a choice of letters,
takes no click, and nor does the rest of the line. After a click that said yes, another within 0.4
seconds does nothing, so the second of a double click does not press what has just come up there.

In the command palette a click on an act chooses it, as `enter` does, and runs nothing; the wheel
moves the selection, and the list scrolls to keep it on screen. The confirm step shows `yes` and
`no` under the whole command, and a click on one presses `y` or `n`. That yes obeys the same rule
as the key's, so a double click on an act runs nothing. While an act runs, clicks in the palette
do nothing.

| Key | Does | Key | Does |
|---|---|---|---|
| `↑` `↓` | Move | `n` | Next item that needs you |
| `enter` | Open | `c` | Conductor |
| `space` | Peek without leaving | `b` | Board, and back |
| `esc` | Back | `t` | Telemetry |
| `v` | Detail | `ctrl+p` | All commands |
| `d` | Diff | `o` | Open in the full harness (conductor) |
| `?` | All keys here | `q` | Quit |
| `p` | Pacing; on the board, promote | `T` | The Telemetry view, and back |
| `e` | Edit a card (board) | `/` | Filter the cards (board), search (Settings) |
| `1` to `7` | Days (Telemetry view) | `,` | The Settings view, and back |
| `m` | Write the lane a note (conversation) | `f` | Foreman |
| `pgup` `pgdown` | Page; on the map, scroll the panel | | |
| `s` | Start or stop the foreman (its panel) | `M` | The map, and to the lanes |
| `+` `=` | Zoom in on the map (also the wheel) | `-` | Zoom out |

A letter answers a question only while its card has the focus. Every act shows its `hyp` command
first and runs on a yes. A yes is taken in one place (`internal/tui/yes.go`), by one rule: the
command it is to has the keys and is on screen in full, and has been so for 0.4 seconds, so that a
double press or a word being typed answers nothing. Else the bottom line says that nothing ran, and
why. Approving and merging stay on GitHub; the UI links there.

## Build order

Each step is its own pull request with a picture of the screen, and leaves the UI usable.

1. Colours: read the terminal's palette, derive the shades, Tidefox Blue, the fallbacks. Check
   first that the palette answer arrives inside a multiplexer and over ssh.
2. The window: top line, bottom line, three widths.
3. The lane list.
4. The conversation blocks and the path line.
5. The telemetry sidebar.
6. The board.
7. The Telemetry view.
8. The conductor, behind `[lab] conversation`, with `o`.
