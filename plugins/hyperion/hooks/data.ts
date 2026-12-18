// Pure parts: what hyp and the journal print, turned into rows; the pipeline stage of a lane; the
// frames of each animation. No `$` here, so the tests read it directly.

import type { Column, FeedRow, Lane, Pr, Quota, QuotaPool } from '../types'

type Row = Record<string, unknown>
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : null)

function json(text: string): unknown {
  try {
    return JSON.parse(text)
  } catch {
    return null
  }
}

/** `hyp status --json`: one object per lane. */
export function parseStatus(text: string): Lane[] {
  const rows = json(text)
  if (!Array.isArray(rows)) return []
  return (rows as Row[]).map(r => ({
    item: str(r.item),
    ref: str(r.ref),
    status: str(r.status),
    lane: str(r.lane),
    activity: str(r.activity),
    beatAge: num(r.beat_age_seconds) ?? num(r.last_sign_age_seconds),
    branch: str(r.branch),
    pr: num(r.pr),
    verdict: str(r.verdict),
    title: str(r.title),
    gated: str(r.gated),
    error: str(r.error),
  }))
}

/** The board's columns, in the order Hyperion uses them. */
export const COLUMNS = ['Inbox', 'Ready', 'In progress', 'In review', 'Needs you', 'Done'] as const

/** `hyp board list --json`: how many items each column holds, and the top of Ready. */
export function parseBoard(text: string): { columns: Column[]; ready: string[]; titles: Record<string, string> } {
  const rows = json(text)
  const items = Array.isArray(rows) ? (rows as Row[]) : []
  const count = new Map<string, number>()
  for (const r of items) count.set(str(r.status), (count.get(str(r.status)) ?? 0) + 1)
  const extra = [...count.keys()].filter(s => s && !(COLUMNS as readonly string[]).includes(s))
  return {
    columns: [...COLUMNS, ...extra].map(status => ({ status, count: count.get(status) ?? 0 })),
    ready: items.filter(r => str(r.status) === 'Ready').map(r => str(r.title)),
    titles: Object.fromEntries(items.map(r => [str(r.id), str(r.title)])),
  }
}

/** One letter per check of a pull request's rollup: p passed, f failed, r running, s skipped. */
export function checkLetters(rollup: unknown): string {
  if (!Array.isArray(rollup)) return ''
  return (rollup as Row[])
    .map(c => {
      const state = (str(c.conclusion) || str(c.state) || str(c.status)).toUpperCase()
      if (['SUCCESS', 'NEUTRAL'].includes(state)) return 'p'
      if (['SKIPPED'].includes(state)) return 's'
      if (['FAILURE', 'ERROR', 'TIMED_OUT', 'CANCELLED', 'ACTION_REQUIRED', 'STARTUP_FAILURE'].includes(state)) return 'f'
      return 'r'
    })
    .join('')
}

/** `gh pr list --json number,title,headRefName,isDraft,reviewDecision,mergeable,statusCheckRollup`. */
export function parsePrs(text: string): Pr[] {
  const rows = json(text)
  if (!Array.isArray(rows)) return []
  return (rows as Row[]).map(r => ({
    number: num(r.number) ?? 0,
    title: str(r.title),
    branch: str(r.headRefName),
    isDraft: r.isDraft === true,
    review: str(r.reviewDecision),
    mergeable: str(r.mergeable),
    checks: checkLetters(r.statusCheckRollup),
  }))
}

/** A pull request's CI in one word, from its check letters. */
export function ciOf(checks: string): 'pass' | 'fail' | 'run' | 'none' {
  if (!checks) return 'none'
  if (checks.includes('f')) return 'fail'
  if (checks.includes('r')) return 'run'
  return 'pass'
}

/** What the feed says of a journal line, by its kind. */
export const KIND: Record<string, { glyph: string; word: string; color: string }> = {
  claim: { glyph: '▶', word: 'claim', color: 'claude' },
  verify_passed: { glyph: '✔', word: 'verify', color: 'success' },
  verify_failed: { glyph: '✖', word: 'verify', color: 'error' },
  pre_pr_failed: { glyph: '✖', word: 'pre_pr', color: 'error' },
  push: { glyph: '⇡', word: 'push', color: 'suggestion' },
  ci_seen: { glyph: '◎', word: 'ci', color: 'ide' },
  review_requested: { glyph: '◈', word: 'review', color: 'ide' },
  wake: { glyph: '⏰', word: 'wake', color: 'warning' },
  needs_you: { glyph: '✋', word: 'needs you', color: 'warning' },
  close: { glyph: '■', word: 'close', color: 'inactive' },
  plan: { glyph: '✎', word: 'plan', color: 'suggestion' },
  plan_fallback: { glyph: '✎', word: 'plan', color: 'warning' },
  shaped: { glyph: '✎', word: 'shaped', color: 'suggestion' },
}
export const kindOf = (kind: string) => KIND[kind] ?? { glyph: '·', word: kind.replace(/_/g, ' '), color: 'inactive' }

/** A journal line's few useful words: the pull request, the branch, the try. */
function detailOf(fields: Row): string {
  if (typeof fields.pr === 'number') return `#${fields.pr}`
  const pr = /\/pull\/(\d+)/.exec(str(fields.pr) || str(fields.url))
  if (pr) return `#${pr[1]}`
  if (str(fields.ref)) return str(fields.ref).replace(/^.*#/, '#')
  if (str(fields.branch)) return str(fields.branch)
  if (str(fields.kind)) return str(fields.kind).replace(/_/g, ' ')
  if (str(fields.reason)) return str(fields.reason)
  return ''
}

/** The journal tails, one `item<TAB>json` a line, newest first, at most `max`. */
export function parseFeed(text: string, max: number): FeedRow[] {
  const out: FeedRow[] = []
  for (const line of text.split('\n')) {
    const tab = line.indexOf('\t')
    if (tab < 0) continue
    const row = json(line.slice(tab + 1)) as Row | null
    const at = row ? Date.parse(str(row.time)) : NaN
    if (!row || !str(row.kind) || !Number.isFinite(at)) continue
    out.push({ at, item: line.slice(0, tab), kind: str(row.kind), detail: detailOf((row.fields ?? {}) as Row) })
  }
  return out.sort((a, b) => b.at - a.at).slice(0, max)
}

/** `pid<TAB>start epoch seconds<TAB>cmdline` of each foreman process; the first that names the project. */
export function parseForeman(text: string, dir: string): { pid: number; since: number } | null {
  const rows = text
    .split('\n')
    .map(l => l.split('\t'))
    .filter(p => p.length >= 3 && /\bforeman\.lua\b/.test(p[2] ?? ''))
  const mine = rows.find(p => dir !== '' && (p[2] ?? '').includes(dir)) ?? rows[0]
  return mine ? { pid: Number(mine[0]), since: Number(mine[1]) * 1000 } : null
}

/** `hyp brief --me --peek --json`: the host quota lines, or unpaced when no pool is configured. */
export function parseQuota(text: string): Quota | null {
  const row = json(text) as Row | null
  if (!row || typeof row !== 'object') return null
  const q = row.quota as Row | null
  if (!q || typeof q !== 'object') return null
  const rawPools = Array.isArray(q.pools) ? (q.pools as Row[]) : []
  const pools: QuotaPool[] = rawPools
    .map(p => ({
      pool: str(p.pool),
      harness: str(p.harness),
      allowed: p.allowed === true,
      headroom: num(p.headroom) ?? 0,
      stale: p.stale === true,
      staleAge: str(p.stale_age),
      missing: p.missing === true,
      line: str(p.line),
      closed: str(p.closed),
    }))
    .filter(p => p.pool !== '' || p.line !== '')
  return { unpaced: q.unpaced === true || pools.length === 0, pools }
}

/** The `name` of an adapter's [project] table, if it sets one. */
export function projectName(toml: string): string | null {
  const start = toml.search(/^\s*\[project\]\s*$/m)
  if (start < 0) return null
  const rest = toml.slice(start).replace(/^\s*\[project\]\s*$/m, '')
  const end = rest.search(/^\s*\[/m)
  const table = end < 0 ? rest : rest.slice(0, end)
  return /^\s*name\s*=\s*"([^"]+)"/m.exec(table)?.[1] ?? null
}

// ── the pipeline ────────────────────────────────────────────────────────────

export const STAGES = ['claim', 'work', 'push', 'ci', 'review', 'merge'] as const
export type Stage = (typeof STAGES)[number]

/** Where a lane stands on its way to a merge, and whether it is stuck there. */
export function stageOf(l: Lane): { at: number; trouble: boolean } {
  const i = (s: Stage) => STAGES.indexOf(s)
  if (l.verdict === 'merged') return { at: i('merge'), trouble: false }
  if (l.verdict === 'closed') return { at: i('merge'), trouble: true }
  if (l.status === 'Needs you') return { at: l.pr ? i('ci') : i('work'), trouble: true }
  if (l.pr) {
    if (l.verdict === 'green' || l.status === 'In review') return { at: i('review'), trouble: false }
    return { at: i('ci'), trouble: ['red', 'deadline', 'no-start'].includes(l.verdict) }
  }
  if (l.activity === 'permission-prompt' || l.activity === 'choked' || l.activity === 'stale') return { at: i('work'), trouble: true }
  return { at: i('work'), trouble: false }
}

// ── frames ─────────────────────────────────────────────────────────────────

export const FRAME_MS = 200
export const SPINNER = ['◐', '◓', '◑', '◒']
export const BRAILLE = ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏']

/** The frame number at time `t`. */
export const frameAt = (t: number) => Math.floor(t / FRAME_MS)

/** A heart that beats while the heartbeat is fresh: two quick beats, then a rest. */
export function heart(frame: number, beatAge: number | null): { glyph: string; bold: boolean; dim: boolean } {
  if (beatAge === null || beatAge > 180) return { glyph: '♡', bold: false, dim: true }
  const beat = frame % 6
  return beat === 0 || beat === 2 ? { glyph: '♥', bold: true, dim: false } : { glyph: beat === 1 ? '♡' : '♥', bold: false, dim: false }
}

/** A comet crossing a track of `width` cells: its head's column and its tail behind it, or null off the track. */
export function comet(frame: number, width: number): { head: number; cells: { col: number; ch: string; level: number }[] } {
  const tail = ['●', '•', '∙', '·', '·']
  const span = width + tail.length
  const head = frame % span
  const cells = tail.map((ch, k) => ({ col: head - k, ch, level: k })).filter(c => c.col >= 0 && c.col < width)
  return { head, cells }
}

/** The connector after a done stage, and the flowing one into the current stage. */
export function flow(frame: number, len: number): string {
  const ink = ['━', '╸', '─']
  return Array.from({ length: len }, (_, k) => ink[(k - frame + 300) % ink.length]).join('')
}

/** A bar of eighths `width` cells long at `share` of the whole. */
export function bar(share: number, width: number): string {
  const eighths = Math.round(Math.max(0, Math.min(1, share)) * width * 8)
  const full = Math.floor(eighths / 8)
  const part = eighths % 8
  return '█'.repeat(full) + (part ? ' ▏▎▍▌▋▊▉'[part] : '')
}

/** A value eased one step toward its target, so a bar grows instead of jumping. */
export const ease = (shown: number, target: number) => (Math.abs(target - shown) < 0.05 ? target : shown + (target - shown) * 0.35)
