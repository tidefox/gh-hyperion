# hyperion

A Claude Code mod that answers one question: what is Hyperion doing right now? A live sidebar watches a project run by Hyperion (`hyp`, the gh-hyperion CLI): the foreman, every lane on its way from claim to merge, the open pull requests and their CI, the board's columns, and the lane journal as it is written.

- **Header:** the project and when GitHub was last asked, with a chip: a spinning `◐ FOREMAN` while the foreman runs on this host, `● 2 LANES` while lanes run without it, `○ IDLE` otherwise. Under it a track a comet crosses while the foreman runs.
- **Lanes:** one card per lane: its slot, a heart that beats while the lane's heartbeat is fresh, the branch, the pull request and its verdict (a spinner while CI runs), the item's title, and the road `claim ━ work ━ push ━ ci ┄ review ┄ merge` with the stages done lit, the current one spinning and the way ahead flowing. A red verdict, a permission prompt or Needs you turns the stage into `✖` and the block's bar red.
- **Quota:** one line per configured host quota pool (use, pace against elapsed time, reset, stale age if stale, and lanes of headroom), or `unpaced` when no pool is configured.
- **Pull requests:** each open one with its CI (`✔`, `✖`, or a spinner), one dot per check, and its review state (`✓ approved`, `◇ review`, `✗ changes`, `⚠ conflict`).
- **Board:** Inbox, Ready, In progress, In review, Needs you and Done as bars that grow to their counts.
- **Journal:** the newest lines of the lane journals (claim, verify, push, review, wake, needs you, close, plan), a line under 15 seconds old sparkling.
- **Footer label:** `hyp 2 lanes`, or `hyp needs you` when a lane is stuck, joins the footer's mode labels.

Everything comes from `hyp` itself (`hyp status`, `hyp board list`, `hyp brief --me --peek`, `hyp foreman show`, `hyp gh -- pr list`) and from the journal under `~/.hyperion/state/<project>/` (`HYPERION_HOME` moves `~/.hyperion`; the old `$XDG_STATE_HOME/hyperion/<project>/` while the host has not moved). It reads GitHub every 30 seconds and this host every 3, and only while the pane is open. It writes nothing.

## Commands

| Command | Does |
| --- | --- |
| `/hyp-pane` | open the pane, or close it if open |
| `/hyp-pane <dir>` | watch the project checked out at `<dir>` for this session, and open the pane |

## Options

| Option | Default | |
| --- | --- | --- |
| Project directory | the session's folder | a checkout holding `.hyperion.toml` |
| hyp binary | `hyp` | a name on `PATH` or a full path |
| GitHub App ID | empty | `HYPERION_APP_ID`, for the pull requests and CI read as the App; empty uses hyp's `app-id` file, else skips them |
| Board token file | empty | a file read by a shell into `hyp`'s environment only; this mod never sees the token. Empty: `hyp` reads its own `board-token`, in `~/.hyperion`, else `~/.config/hyperion` |
| Poll interval | 30 seconds | |
| Block background | `auto` | `none`, or any color |

## Install

In a Claude Code terminal session:

```
/plugin marketplace add tidefox/gh-hyperion
/plugin install hyperion@gh-hyperion
```

Answer `y` to add the marketplace, then pick a scope.
