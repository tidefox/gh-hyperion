import { atom, read, update } from 'claude-code'
import type { EngineInterface, Register } from 'claude-code'

import type { Snapshot } from '../types'
import { FRAME_MS, parseBoard, parseFeed, parseForeman, parsePrs, parseQuota, parseStatus, projectName, stageOf } from './data'
import { EMPTY, PANE, renderPane } from './pane'

// The engine reads a file's state by scanning it, so each file that reads or writes it declares it itself.
const snapshot = atom({ plugin: 'hyperion', key: 'snapshot' } as const, EMPTY)
const paneShown = atom({ plugin: 'hyperion', key: 'paneShown' } as const, false)
const projectDir = atom({ plugin: 'hyperion', key: 'projectDir' } as const, '')

/** The dock width asked for beside a fullscreen transcript, as the other panes ask; the person's own drag wins. */
const SIDEBAR_COLUMNS = 64
/** The journal and the foreman are local and cheap: read this often while the pane is open. */
const LOCAL_MS = 3000
/** Lines of the journal kept. */
const FEED_MAX = 24

/**
 * Runs hyp with the board token read by a shell from its file into hyp's own environment: the
 * token never passes through this module. `~/` in the file's path is the home folder. With no
 * file named, hyp reads its own `board-token`: in `~/.hyperion`, else the old config directory.
 */
const HYP_SCRIPT = 'f=$1; h=$2; shift 2; case $f in "~/"*) f="$HOME/${f#\\~/}";; esac; if [ -n "$f" ] && [ -r "$f" ]; then HYPERION_BOARD_TOKEN=$(cat "$f"); export HYPERION_BOARD_TOKEN; fi; exec "$h" "$@"'
/** A directory's repository root, `~/` expanded. */
const ROOT_SCRIPT = 'd=$1; case $d in "~"|"~/"*) d="$HOME${d#\\~}";; esac; cd "$d" 2>/dev/null && git rev-parse --show-toplevel'
/**
 * The newest lines of the ten newest journals, `item<TAB>json` each. The state directory is found
 * as hyp finds it: the home's state/ when there is one; else the old XDG directory when there is
 * one, or when there is no home; else the home's state/.
 */
const FEED_SCRIPT =
  'h="${HYPERION_HOME:-$HOME/.hyperion}"; s="$h/state"; o="${XDG_STATE_HOME:-$HOME/.local/state}/hyperion"; if [ ! -e "$s" ] && { [ -e "$o" ] || [ ! -e "$h" ]; }; then s=$o; fi; d="$s/$1"; ls -t "$d"/*.jsonl 2>/dev/null | head -n 10 | while IFS= read -r f; do i=$(basename "$f" .jsonl); tail -n 6 "$f" | awk -v i="$i" \'{print i "\\t" $0}\'; done'
type Options = { project: string; hyp: string; appId: string; boardTokenFile: string; pollSeconds: number; blockBackground: string }

function optionsOf(raw: Record<string, unknown> | undefined): Options {
  const s = (k: string, d: string) => (typeof raw?.[k] === 'string' ? (raw[k] as string) : d)
  const n = Number(raw?.pollSeconds)
  return {
    project: s('project', ''),
    hyp: s('hyp', 'hyp') || 'hyp',
    appId: s('appId', ''),
    boardTokenFile: s('boardTokenFile', ''),
    pollSeconds: Number.isFinite(n) && n >= 10 ? n : 30,
    blockBackground: s('blockBackground', 'auto'),
  }
}

let remoteAt = 0
let localAt = 0
let remoteBusy = false
let localBusy = false

/** The options, as the manifest's userConfig gives them; set when the module registers. */
let opts: Options = optionsOf(undefined)

function sh($: EngineInterface, script: string, args: string[], timeoutMs = 15_000) {
  return $.process.run(['sh', '-c', script, 'hyperion', ...args], { timeoutMs }).then(
    r => r,
    (err: Error) => ({ exitCode: -1, stdout: '', stderr: err.message }),
  )
}

function hyp($: EngineInterface, dir: string, args: string[]) {
  return $.process
    .run(['sh', '-c', HYP_SCRIPT, 'hyp', opts.boardTokenFile, opts.hyp, ...args], {
      cwd: dir,
      timeoutMs: 60_000,
      ...(opts.appId ? { env: { HYPERION_APP_ID: opts.appId } } : {}),
    })
    .then(
      r => r,
      (err: Error) => ({ exitCode: -1, stdout: '', stderr: err.message }),
    )
}

/** The project: the dir /hyp-pane set, else the option, else the session's folder; its root and the adapter's name. */
async function project($: EngineInterface): Promise<Snapshot['project']> {
  const dir = (await read($, projectDir)) || opts.project || (await $.session.cwd())
  const root = (await sh($, ROOT_SCRIPT, [dir])).stdout.trim()
  if (!root) return null
  const toml = await $.fs.read(`${root}/.hyperion.toml`).catch(() => null)
  if (typeof toml !== 'string') return null
  return { dir: root, name: projectName(toml) ?? root.split('/').pop() ?? root }
}

/** The board, the lanes and the pull requests, from GitHub through hyp. */
async function pollRemote($: EngineInterface) {
  if (remoteBusy) return
  remoteBusy = true
  try {
    const p = await project($)
    if (!p) {
      await update($, snapshot, s => ({ ...s, project: null, lanes: [], columns: [], prs: [], quota: null, errors: [] }))
      return
    }
    const [status, board, prs, brief] = await Promise.all([
      hyp($, p.dir, ['status', '-C', p.dir, '--json']),
      hyp($, p.dir, ['board', 'list', '-C', p.dir, '--json']),
      opts.appId
        ? hyp($, p.dir, ['gh', '-C', p.dir, '--', 'pr', 'list', '--state', 'open', '--limit', '20', '--json', 'number,title,headRefName,isDraft,reviewDecision,mergeable,statusCheckRollup'])
        : Promise.resolve({ exitCode: 0, stdout: '[]', stderr: '' }),
      hyp($, p.dir, ['brief', '--me', '--peek', '--json', '-C', p.dir]),
    ])
    const errors: string[] = []
    const why = (what: string, r: { exitCode: number; stderr: string }) =>
      r.exitCode === 0 ? null : `${what}: ${(r.stderr.trim().split('\n').pop() || `exit ${r.exitCode}`).replace(/^[a-z ]+: /, '')}`
    for (const [what, r] of [['status', status], ['board', board], ['pull requests', prs], ['quota', brief]] as const) {
      const w = why(what, r)
      if (w) errors.push(w)
    }
    const b = board.exitCode === 0 ? parseBoard(board.stdout) : null
    const quota = brief.exitCode === 0 ? parseQuota(brief.stdout) : null
    const t = await $.clock.now()
    await update($, snapshot, s => ({
      ...s,
      project: p,
      lanes: status.exitCode === 0 ? parseStatus(status.stdout) : s.lanes,
      columns: b ? b.columns : s.columns,
      ready: b ? b.ready : s.ready,
      titles: b ? b.titles : s.titles,
      prs: prs.exitCode === 0 ? parsePrs(prs.stdout) : s.prs,
      quota: quota ?? s.quota,
      polledAt: t,
      errors,
    }))
  } finally {
    remoteBusy = false
  }
}

/** The journal and the foreman, from this host. */
async function pollLocal($: EngineInterface) {
  if (localBusy) return
  localBusy = true
  try {
    const s = await read($, snapshot)
    const p = s.project ?? (await project($))
    const [feed, foreman] = await Promise.all([
      p ? sh($, FEED_SCRIPT, [p.name]) : Promise.resolve(null),
      p ? hyp($, p.dir, ['foreman', 'show', '-C', p.dir, '--json']) : Promise.resolve(null),
    ])
    await update($, snapshot, x => ({
      ...x,
      project: x.project ?? p,
      feed: feed ? parseFeed(feed.stdout, FEED_MAX) : x.feed,
      foreman: foreman ? parseForeman(foreman.stdout) : null,
    }))
  } finally {
    localBusy = false
  }
}

async function tick($: EngineInterface) {
  if (!(await read($, paneShown))) return
  const t = await $.clock.now()
  if (t - remoteAt >= opts.pollSeconds * 1000) {
    remoteAt = t
    void pollRemote($)
  }
  if (t - localAt >= LOCAL_MS) {
    localAt = t
    void pollLocal($)
  }
  // Every frame: the spinners, the heartbeats, the comet and the bars move.
  $.ui.invalidate('ui.render')
}

async function openPane($: EngineInterface) {
  const opened = await $.ui.open({ id: PANE, title: 'hyperion', columns: SIDEBAR_COLUMNS, rows: 40 })
  await update($, paneShown, () => opened.isPlaced)
  remoteAt = localAt = 0
  await tick($)
}


export const register: Register = (on, raw) => {
  opts = optionsOf(raw as Record<string, unknown> | undefined)

  on('session.start', async ($, e, next) => {
    await $.command.register({
      name: 'hyp-pane',
      description: 'hyperion: toggle the pane of the foreman, lanes, pull requests, board and journal; /hyp-pane <dir> watches that project',
      immediate: true,
    })
    $.clock.every(FRAME_MS, () => void tick($))
    return next(e)
  })

  on('command.run', { command: 'hyp-pane' }, async ($, e) => {
    const dir = e.args.trim()
    if (dir) {
      await update($, projectDir, () => dir)
      await update($, snapshot, () => EMPTY)
      await openPane($)
      return { text: `hyperion is watching ${dir}.` }
    }
    if (await read($, paneShown)) {
      await $.ui.close({ id: PANE })
      await update($, paneShown, () => false)
      return { text: 'hyperion is closed.' }
    }
    await openPane($)
    return { text: 'hyperion is open.' }
  })

  on('ui.close', { id: PANE }, async ($, e, next) => {
    await update($, paneShown, () => false)
    return next(e)
  }).catch(($, e, next) => next(e))

  // The footer's mode labels gain `hyp 2 lanes`, or `hyp needs you`, while the pane has news; whoever draws the footer draws them.
  on('ui.render', { component: 'SessionMode' }, async ($, e, next) => {
    const s = await read($, snapshot)
    if (!s.project || s.lanes.length === 0) return next(e)
    const stuck = s.lanes.some(l => stageOf(l).trouble)
    const label = stuck ? 'hyp needs you' : `hyp ${s.lanes.length} ${s.lanes.length === 1 ? 'lane' : 'lanes'}`
    return next({ ...e, props: { ...e.props, modes: [...e.props.modes, label] } })
  }).catch(($, e, next) => next(e))

  on('ui.render', { component: 'Pane', requestId: PANE }, ($, e) => renderPane($, e, opts.blockBackground))
}
