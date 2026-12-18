import { atom, read } from 'claude-code'
import type { EngineInterface, RenderInput } from 'claude-code'

import type { Lane, Snapshot } from '../types'
import { BRAILLE, SPINNER, STAGES, bar, ciOf, comet, ease, flow, frameAt, heart, kindOf, stageOf } from './data'
import { ago, clip, oneLine } from './text'

export const PANE = 'hyperion'

// The engine reads a file's state by scanning it, so each file that reads or writes it declares it itself.
export const EMPTY: Snapshot = { project: null, lanes: [], columns: [], ready: [], titles: {}, prs: [], feed: [], quota: null, foreman: null, polledAt: 0, errors: [] }
const snapshot = atom({ plugin: 'hyperion', key: 'snapshot' } as const, EMPTY)

/** The header's chip slot, as wide as its widest content, so the header never shifts. */
const CHIP = 12
/** A journal line this young sparkles. */
const FRESH_MS = 15_000

const COLUMN_COLOR: Record<string, string> = {
  Inbox: 'inactive',
  Ready: 'suggestion',
  'In progress': 'claude',
  'In review': 'ide',
  'Needs you': 'warning',
  Done: 'success',
}

type PaneRender = Extract<RenderInput, { component: 'Pane' }>
type Piece = { text: string; color?: string; bold?: boolean; dim?: boolean }

/** The bars as drawn, eased toward the counts a frame at a time. */
const shown = new Map<string, number>()

let theme: string | null = null

/** The blocks' fill: the option, else a shade dimmer than the terminal's, by theme. */
async function fill($: EngineInterface, option: string): Promise<string | undefined> {
  if (option === 'none') return undefined
  if (option && option !== 'auto') return option
  theme ??= String((await $.config.list().catch(() => [])).find(row => row.key === 'theme')?.value ?? '')
  return /light/.test(theme) ? '#eeeeee' : /ansi/.test(theme) ? undefined : '#1c1c1c'
}

/** A lane's CI as a glyph and a word: spinning while it runs. */
function verdictOf(l: Lane, frame: number): Piece {
  const spin = SPINNER[frame % SPINNER.length] ?? '●'
  switch (l.verdict) {
    case 'green':
      return { text: '✔ green', color: 'success', bold: true }
    case 'red':
      return { text: '✖ red', color: 'error', bold: true }
    case 'deadline':
      return { text: '⌛ deadline', color: 'error', bold: true }
    case 'no-start':
      return { text: '⌛ no start', color: 'warning', bold: true }
    case 'merged':
      return { text: '◆ merged', color: 'success', bold: true }
    case 'closed':
      return { text: '■ closed', color: 'inactive' }
    case 'pending':
      return { text: `${spin} ci`, color: 'claude', bold: true }
  }
  switch (l.activity) {
    case 'permission-prompt':
      return { text: '✋ prompt', color: 'warning', bold: true }
    case 'turn-ended':
      return { text: '◌ turn ended', color: 'inactive' }
    case 'other-host':
      return { text: '⇄ other host', color: 'inactive' }
    case 'operator':
      return { text: '◈ operator', color: 'ide' }
    case 'choked':
      return { text: '⚠ choked', color: 'error', bold: true }
    case 'parked':
      return { text: '⏸ parked', color: 'warning' }
    case 'stale':
      return { text: l.beatAge !== null ? `⚠ stale ${ago(l.beatAge * 1000)}` : '⚠ stale', color: 'warning', bold: true }
    default:
      return { text: `${BRAILLE[frame % BRAILLE.length]} working`, color: 'claude' }
  }
}

/** The road from claim to merge: done stages lit, the current one spinning, the flow ahead moving. */
function rail(l: Lane, frame: number, room: number): Piece[] {
  const { at, trouble } = stageOf(l)
  const labels = STAGES.join('').length + STAGES.length * 2
  const gap = Math.max(1, Math.floor((room - labels) / (STAGES.length - 1)))
  const out: Piece[] = []
  STAGES.forEach((s, k) => {
    if (k < at) out.push({ text: `● ${s}`, color: 'claude' })
    else if (k === at) {
      const done = s === 'merge' && !trouble
      const mark = trouble ? '✖' : done ? '◆' : (SPINNER[frame % SPINNER.length] ?? '●')
      out.push({ text: `${mark} ${s}`, color: trouble ? 'error' : done ? 'success' : 'claude', bold: true })
    } else out.push({ text: `○ ${s}`, dim: true })
    if (k === STAGES.length - 1) return
    if (k < at) out.push({ text: '━'.repeat(gap), color: 'claude' })
    else if (k === at && !trouble) out.push({ text: flow(frame, gap), color: 'claude', dim: true })
    else out.push({ text: '┄'.repeat(gap), dim: true })
  })
  return out
}

export async function renderPane($: EngineInterface, e: PaneRender, blockBackground: string) {
  const { Box, Text } = $.ui.resolve(e)
  const pieces = (ps: Piece[]) => ps.map((p, k) => <Text key={`k${k}`} color={p.color} bold={p.bold} dimColor={p.dim}>{p.text}</Text>)
  const snap = await read($, snapshot)
  const t = await $.clock.now()
  const frame = frameAt(t)
  const width = Math.max(28, e.props.bodyColumns)
  const height = Math.max(10, e.props.scroll.bodyRows)
  // A block's text runs between the pane's padding, its accent bar and its own padding.
  const inner = width - 5
  const panel = await fill($, blockBackground)

  const lanes = snap.lanes
  const foreman = snap.foreman
  const chip = foreman
    ? { text: `${SPINNER[frame % SPINNER.length]} FOREMAN`, color: 'claude' }
    : lanes.length > 0
      ? { text: `● ${lanes.length} LANE${lanes.length === 1 ? '' : 'S'}`, color: 'success' }
      : { text: '○ IDLE', color: 'inactive' }
  const polled = snap.polledAt ? `asked ${ago(t - snap.polledAt)} ago` : 'asking…'
  const sub = snap.project ? `${snap.project.name} · ${polled}` : 'no .hyperion.toml here: /hyp-pane <dir>'

  // The track under the header: a comet crosses it while the foreman runs.
  const track = width - 2
  const lit = foreman ? comet(frame, track).cells : []
  const trackRow = Array.from({ length: track }, (_, col) => {
    const c = lit.find(x => x.col === col)
    return c ? { text: c.ch, color: 'claude', bold: c.level === 0, dim: c.level >= 3 } : { text: '─', dim: true }
  })

  // A block as OpenCode draws one: an accent bar down its left, a raised fill.
  const block = (key: string, rows: number, accent: string, title: string, right: string, body: unknown[]) => (
    <Box key={key} flexDirection="row" marginTop={1} height={rows}>
      <Box flexDirection="column" flexShrink={0}>
        {Array.from({ length: rows }, (_, k) => (
          <Text key={`k${k}`} color={accent}>┃</Text>
        ))}
      </Box>
      <Box flexDirection="column" flexGrow={1} flexShrink={1} backgroundColor={panel} paddingX={1} overflow="hidden">
        <Box flexDirection="row" height={1}>
          <Box flexGrow={1} flexShrink={1}>
            <Text bold dimColor wrap="truncate-end">{title}</Text>
          </Box>
          <Box flexShrink={0}>
            <Text dimColor>{right}</Text>
          </Box>
        </Box>
        {body as never}
      </Box>
    </Box>
  )
  const line = (key: string, left: Piece[], right?: Piece) => (
    <Box key={key} flexDirection="row" height={1}>
      <Box flexGrow={1} flexShrink={1}>
        <Text wrap="truncate-end">{pieces(left)}</Text>
      </Box>
      {right ? (
        <Box flexShrink={0}>
          <Text color={right.color} bold={right.bold} dimColor={right.dim}>{` ${right.text}`}</Text>
        </Box>
      ) : null}
    </Box>
  )

  // ── the lanes ──
  const laneRows: unknown[] = []
  for (const l of lanes) {
    const v = verdictOf(l, frame)
    const beatAlive = !['stale', 'choked', 'parked', 'operator', 'other-host'].includes(l.activity)
    const h = heart(frame, !beatAlive || l.beatAge === null ? null : l.beatAge + Math.round((t - snap.polledAt) / 1000))
    const pr = l.pr ? `#${l.pr} ` : ''
    const name = clip(l.branch || l.ref || l.item, inner - 9 - v.text.length - pr.length)
    laneRows.push(
      line(`a:${l.item}`, [{ text: ` L${l.lane || '?'} `, color: 'claude', bold: true }, { text: h.glyph, color: 'error', bold: h.bold, dim: h.dim }, { text: ` ${name}`, bold: true }], { ...v, text: `${pr}${v.text}` }),
      line(`b:${l.item}`, [{ text: `   ${clip(oneLine(l.error || l.title || l.ref), inner - 3)}`, color: l.error ? 'error' : undefined, dim: !l.error }]),
      line(`c:${l.item}`, [{ text: '   ' }, ...rail(l, frame, inner - 4)]),
    )
  }
  const laneTrouble = lanes.some(l => stageOf(l).trouble)
  const laneBody = lanes.length
    ? laneRows
    : [
        line('none', [{ text: ' ◉ No lane is running.', color: 'claude', bold: true }]),
        line('next', [{ text: snap.ready[0] ? ` next up: ${clip(snap.ready[0], inner - 11)}` : ' Ready is empty: promote an Inbox item.', dim: true }]),
      ]

  // ── the quota ──
  const quota = snap.quota
  const quotaPools = quota && !quota.unpaced ? quota.pools : []
  const stalePool = quotaPools.find(p => p.stale)
  const closedQuota = quotaPools.some(p => !p.allowed)
  const quotaAccent = !quota || quota.unpaced || quotaPools.length === 0 ? 'inactive' : closedQuota ? 'warning' : 'success'
  const quotaRight =
    !quota || quota.unpaced || quotaPools.length === 0
      ? 'unpaced'
      : stalePool
        ? `stale ${stalePool.staleAge}`
        : closedQuota
          ? 'gate closed'
          : (() => {
              const n = Math.min(...quotaPools.map(p => p.headroom))
              return `${n} ${n === 1 ? 'lane' : 'lanes'}`
            })()
  const quotaRows =
    !quota
      ? []
      : quota.unpaced || quotaPools.length === 0
        ? [line('q:unpaced', [{ text: ' unpaced', dim: true }])]
        : quotaPools.map(p => {
            const glyph =
              p.stale || p.missing
                ? { text: ' ⚠ ', color: 'warning', bold: true }
                : !p.allowed
                  ? { text: ' ✋ ', color: 'warning', bold: true }
                  : { text: ' ● ', color: 'success' }
            return line(`q:${p.pool}`, [glyph, { text: p.line, color: !p.allowed ? 'warning' : undefined }])
          })

  // ── the pull requests ──
  const prRows = snap.prs.map(p => {
    const ci = ciOf(p.checks)
    const glyph =
      ci === 'pass' ? { text: '✔', color: 'success' } : ci === 'fail' ? { text: '✖', color: 'error' } : ci === 'run' ? { text: SPINNER[frame % SPINNER.length] ?? '●', color: 'claude' } : { text: '·', dim: true }
    const dots = p.checks.slice(0, 8).split('').map(c => (c === 'p' ? '●' : c === 'f' ? '●' : c === 's' ? '○' : (frame >> 1) % 2 ? '●' : '○'))
    const dotColor = (c: string) => (c === 'p' ? 'success' : c === 'f' ? 'error' : c === 's' ? 'inactive' : 'claude')
    const review =
      p.mergeable === 'CONFLICTING'
        ? { text: '⚠ conflict', color: 'error' }
        : p.review === 'APPROVED'
          ? { text: '✓ approved', color: 'success' }
          : p.review === 'CHANGES_REQUESTED'
            ? { text: '✗ changes', color: 'error' }
            : p.isDraft
              ? { text: '◌ draft', color: 'inactive' }
              : { text: '◇ review', color: 'ide' }
    const right = dots.length + 1 + review.text.length
    return (
      <Box key={`p:${p.number}`} flexDirection="row" height={1}>
        <Box flexGrow={1} flexShrink={1}>
          <Text wrap="truncate-end">
            <Text color={glyph.color} dimColor={'dim' in glyph}>{` ${glyph.text}`}</Text>
            <Text bold>{` #${p.number}`}</Text>
            <Text>{` ${clip(oneLine(p.title), Math.max(4, inner - 8 - String(p.number).length - right))}`}</Text>
          </Text>
        </Box>
        <Box flexShrink={0}>
          <Text>
            {' '}
            {dots.map((d, k) => (
              <Text key={`k${k}`} color={dotColor(p.checks[k] ?? '')}>{d}</Text>
            ))}
            <Text color={review.color}>{` ${review.text}`}</Text>
          </Text>
        </Box>
      </Box>
    )
  })

  // ── the board ──
  const total = snap.columns.reduce((n, c) => n + c.count, 0)
  const most = Math.max(1, ...snap.columns.map(c => c.count))
  const barRoom = Math.max(4, inner - 1 - 12 - 4)
  const boardRows = snap.columns.map(c => {
    const was = shown.get(c.status) ?? 0
    const now = ease(was, c.count)
    shown.set(c.status, now)
    return (
      <Box key={`col:${c.status}`} flexDirection="row" height={1}>
        <Box flexGrow={1} flexShrink={1}>
          <Text wrap="truncate-end">
            <Text color={COLUMN_COLOR[c.status] ?? 'inactive'} bold={c.count > 0}>{` ${c.status.padEnd(12)}`}</Text>
            <Text color={COLUMN_COLOR[c.status] ?? 'inactive'}>{bar(now / most, barRoom)}</Text>
          </Text>
        </Box>
        <Box flexShrink={0}>
          <Text bold={c.count > 0} dimColor={c.count === 0}>{String(c.count).padStart(4)}</Text>
        </Box>
      </Box>
    )
  })

  // ── the journal ──
  const laneOf = new Map(lanes.map(l => [l.item, l.lane]))
  const feedRow = (f: Snapshot['feed'][number]) => {
    const k = kindOf(f.kind)
    const fresh = t - f.at < FRESH_MS
    const sparkle = fresh ? (frame % 2 ? '✦' : '✧') : k.glyph
    const who = laneOf.get(f.item) ? `L${laneOf.get(f.item)} ` : ''
    const what = [f.detail, snap.titles[f.item]].filter(Boolean).join(' ')
    return line(
      `f:${f.item}:${f.at}:${f.kind}`,
      [
        { text: ` ${sparkle} `, color: fresh ? 'claude' : k.color, bold: fresh },
        { text: k.word.padEnd(9), color: k.color, bold: fresh },
        { text: who, color: 'claude' },
        { text: clip(oneLine(what), Math.max(4, inner - 17 - who.length)), dim: !fresh },
      ],
      { text: ago(t - f.at).padStart(4), dim: true },
    )
  }

  // A fixed layout as tall as the body: the header and its track, then the blocks; the journal takes what is left.
  const errors = snap.errors.slice(0, 2)
  let left = height - 2 - errors.length
  const laneH = 1 + laneBody.length
  const quotaH = quotaRows.length ? 1 + quotaRows.length : 0
  const prShown = Math.min(snap.prs.length, 6)
  const prH = 1 + Math.max(1, prShown)
  const boardH = snap.columns.length ? 1 + snap.columns.length : 0
  const blocks: unknown[] = []
  const take = (h: number) => (left >= h + 1 ? ((left -= h + 1), true) : false)
  if (take(laneH)) blocks.push(block('lanes', laneH, laneTrouble ? 'error' : 'claude', 'Lanes', String(lanes.length), laneBody))
  if (quotaH && take(quotaH)) blocks.push(block('quota', quotaH, quotaAccent, 'Quota', quotaRight, quotaRows))
  if (take(prH))
    blocks.push(
      block('prs', prH, snap.prs.some(p => ciOf(p.checks) === 'fail') ? 'error' : 'ide', 'Pull requests', snap.prs.length > prShown ? `${prShown} of ${snap.prs.length}` : String(snap.prs.length), prShown ? prRows.slice(0, prShown) : [line('none', [{ text: ' none open', dim: true }])]),
    )
  if (boardH && take(boardH)) blocks.push(block('board', boardH, 'suggestion', 'Board', `${total} items`, boardRows))
  const feedFits = left - 2
  if (feedFits >= 1)
    blocks.push(
      block('feed', feedFits + 1, 'claude', 'Journal', snap.feed.length ? 'newest first' : '', snap.feed.length ? snap.feed.slice(0, feedFits).map(feedRow) : [line('quiet', [{ text: ' nothing journaled yet', dim: true }])]),
    )

  return (
    <Box flexDirection="column" paddingX={1} height={height} overflow="hidden">
      <Box flexDirection="row" height={1}>
        <Box flexGrow={1} flexShrink={1}>
          <Text wrap="truncate-end">
            <Text bold color="claude">hyperion</Text>
            <Text dimColor>{`  ${sub}`}</Text>
          </Text>
        </Box>
        <Box width={CHIP} flexShrink={0} justifyContent="flex-end">
          <Text bold color={chip.color}>{chip.text}</Text>
        </Box>
      </Box>
      <Box height={1}>
        <Text>{pieces(trackRow)}</Text>
      </Box>
      {errors.map((x, k) => (
        <Box key={`e:${k}`} height={1}>
          <Text wrap="truncate-end" color="warning">{`⚠ ${oneLine(x)}`}</Text>
        </Box>
      ))}
      {blocks as never}
    </Box>
  )
}
