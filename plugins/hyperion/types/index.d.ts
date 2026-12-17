/** One lane, as `hyp status --json` reports it. */
export type Lane = {
  item: string
  ref: string
  status: string
  lane: string
  /** working, turn-ended, permission-prompt, other-host */
  activity: string
  /** Seconds since the lane's last heartbeat, when it was asked. */
  beatAge: number | null
  branch: string
  pr: number | null
  /** pending, green, red, no-start, deadline, merged, closed; empty when unknown. */
  verdict: string
  title: string
  gated: string
  error: string
}

/** One open pull request and its checks. */
export type Pr = {
  number: number
  title: string
  branch: string
  isDraft: boolean
  /** APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED, or empty. */
  review: string
  /** MERGEABLE, CONFLICTING, UNKNOWN. */
  mergeable: string
  /** One letter per check: p passed, f failed, r running, s skipped. */
  checks: string
}

/** A line of a lane's journal. */
export type FeedRow = { at: number; item: string; kind: string; detail: string }

/** The board's items by column, in the board's column order. */
export type Column = { status: string; count: number }

/** One configured quota pool, as `hyp brief --me --peek --json` reports it. */
export type QuotaPool = {
  pool: string
  harness: string
  allowed: boolean
  headroom: number
  stale: boolean
  staleAge: string
  missing: boolean
  line: string
  closed: string
}

/** Host quota summary from `hyp brief --me --peek --json`; null before the first read. */
export type Quota = {
  unpaced: boolean
  pools: QuotaPool[]
}

export type Snapshot = {
  /** The project's name (the journal's folder) and checkout; null until one is found. */
  project: { name: string; dir: string } | null
  lanes: Lane[]
  columns: Column[]
  /** The top of Ready, in order. */
  ready: string[]
  /** Each board item's title, by item id, for the journal's lines. */
  titles: Record<string, string>
  prs: Pr[]
  feed: FeedRow[]
  /** Host quota pace and lane headroom; null until read. */
  quota: Quota | null
  /** The foreman's process, if one runs on this host. */
  foreman: { pid: number; since: number } | null
  /** When the GitHub reads last finished; 0 never. */
  polledAt: number
  /** What went wrong on the last read, one line each. */
  errors: string[]
}

declare module 'claude-code' {
  interface PluginState {
    hyperion: {
      snapshot: Snapshot
      paneShown: boolean
      /** A project directory /hyperion <dir> set for this session; empty: the option or the session's folder. */
      projectDir: string
    }
  }
}
