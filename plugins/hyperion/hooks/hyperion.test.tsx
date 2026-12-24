import { expect, test } from 'claude-code/testing'

import type { Snapshot } from '../types'
import { bar, checkLetters, ciOf, comet, flow, heart, parseBoard, parseFeed, parseForeman, parsePrs, parseQuota, parseStatus, projectName, stageOf } from './data'
import { ago, cellWidth, clip, oneLine } from './text'

test('hyp status --json becomes lanes', async () => {
  const lanes = parseStatus(
    JSON.stringify([
      { item: 'PVTI_1', ref: 'acme/widgets#7', status: 'In progress', lane: '1', host: 'local', activity: 'working', beat_age_seconds: 12, branch: 'feat/x', pr: 9, verdict: 'pending', title: 'feat: x' },
    ]),
  )
  expect(lanes.length).toBe(1)
  expect(lanes[0]?.beatAge).toBe(12)
  expect(lanes[0]?.pr).toBe(9)
  expect(parseStatus('not json').length).toBe(0)
})

test('the board counts each column, in order, and keeps the titles', async () => {
  const b = parseBoard(
    JSON.stringify([
      { id: 'a', status: 'Inbox', title: 'one' },
      { id: 'b', status: 'Ready', title: 'two' },
      { id: 'c', status: 'Inbox', title: 'three' },
      { id: 'd', status: 'Parked', title: 'four' },
    ]),
  )
  expect(b.columns.map(c => `${c.status}=${c.count}`).join(',')).toBe('Inbox=2,Ready=1,In progress=0,In review=0,Needs you=0,Done=0,Parked=1')
  expect(b.ready[0]).toBe('two')
  expect(b.titles.c).toBe('three')
})

test('checks fold to letters, and the letters to one word', async () => {
  const letters = checkLetters([{ conclusion: 'SUCCESS' }, { status: 'IN_PROGRESS' }, { conclusion: 'FAILURE' }, { conclusion: 'SKIPPED' }, { state: 'SUCCESS' }])
  expect(letters).toBe('prfsp')
  expect(ciOf(letters)).toBe('fail')
  expect(ciOf('prp')).toBe('run')
  expect(ciOf('pps')).toBe('pass')
  expect(ciOf('')).toBe('none')
  const prs = parsePrs(JSON.stringify([{ number: 49, title: 't', headRefName: 'b', isDraft: false, reviewDecision: 'APPROVED', mergeable: 'MERGEABLE', statusCheckRollup: [{ conclusion: 'SUCCESS' }] }]))
  expect(prs[0]?.checks).toBe('p')
  expect(prs[0]?.review).toBe('APPROVED')
})

test('the feed reads journal tails newest first and names the pull request', async () => {
  const text = [
    'A\t{"time":"2026-12-12T19:08:32Z","kind":"claim","fields":{"ref":"acme/widgets#42","branch":"feat/x"}}',
    'A\t{"time":"2026-12-12T19:11:04Z","kind":"push","fields":{"pr":43,"branch":"feat/x"}}',
    'B\t{"time":"2026-12-12T19:12:04Z","kind":"review_requested","fields":{"pr":"https://github.com/acme/widgets/pull/44"}}',
    'B\t{"time":"2026-12-12T19:12:05Z","event":"Stop"}',
    'garbage',
  ].join('\n')
  const feed = parseFeed(text, 10)
  expect(feed.map(f => `${f.item}:${f.kind}:${f.detail}`).join(' ')).toBe('B:review_requested:#44 A:push:#43 A:claim:#42')
  expect(parseFeed(text, 1).length).toBe(1)
})

test('hyp foreman show --json says whether the foreman runs', async () => {
  expect(parseForeman('{"state":"running","since":"2026-12-12T19:00:00Z","pid":42}')).toEqual({ pid: 42, since: Date.parse('2026-12-12T19:00:00Z') })
  expect(parseForeman('{"state":"stopped","since":"2026-12-12T19:00:00Z"}')).toBe(null)
  expect(parseForeman('{"state":"ended_without_stop"}')).toBe(null)
  expect(parseForeman('not json')).toBe(null)
})

test("the adapter's project name is read from its [project] table only", async () => {
  expect(projectName('[project]\nname = "acme-widgets"\nbase = "origin/main"\n[gates]\n')).toBe('acme-widgets')
  expect(projectName('[gates]\nname = "nope"\n')).toBe(null)
  expect(projectName('[project]\nbase = "origin/main"\n[other]\nname = "nope"\n')).toBe(null)
})

test('a lane is placed on the road from claim to merge', async () => {
  const lane = { item: 'i', ref: '', status: 'In progress', lane: '1', activity: 'working', beatAge: 1, branch: 'b', pr: null as number | null, verdict: '', title: '', gated: '', error: '' }
  expect(stageOf(lane)).toEqual({ at: 1, trouble: false })
  expect(stageOf({ ...lane, pr: 3, verdict: 'pending' })).toEqual({ at: 3, trouble: false })
  expect(stageOf({ ...lane, pr: 3, verdict: 'red' })).toEqual({ at: 3, trouble: true })
  expect(stageOf({ ...lane, pr: 3, verdict: 'green' })).toEqual({ at: 4, trouble: false })
  expect(stageOf({ ...lane, pr: 3, verdict: 'merged' })).toEqual({ at: 5, trouble: false })
  expect(stageOf({ ...lane, activity: 'permission-prompt' })).toEqual({ at: 1, trouble: true })
  expect(stageOf({ ...lane, activity: 'choked' })).toEqual({ at: 1, trouble: true })
  expect(stageOf({ ...lane, activity: 'stale' })).toEqual({ at: 1, trouble: true })
  expect(stageOf({ ...lane, activity: 'operator' })).toEqual({ at: 1, trouble: false })
  expect(stageOf({ ...lane, activity: 'parked' })).toEqual({ at: 1, trouble: false })
})

test('the frames stay inside their cells', async () => {
  for (let f = 0; f < 80; f++) {
    for (const c of comet(f, 20).cells) expect(c.col >= 0 && c.col < 20).toBe(true)
    expect(flow(f, 7).length).toBe(7)
  }
  expect(bar(1, 10)).toBe('██████████')
  expect(bar(0, 10)).toBe('')
  expect(bar(0.5, 3)).toBe('█▌')
  expect(heart(0, null).dim).toBe(true)
  expect(heart(0, 5).glyph).toBe('♥')
  expect(clip('abcdef', 4)).toBe('abc…')
})

const SNAP: Snapshot = {
  project: { name: 'acme-widgets', dir: '/src/acme-widgets' },
  lanes: [{ item: 'PVTI_1', ref: 'acme/widgets#7', status: 'In progress', lane: '1', activity: 'working', beatAge: 10, branch: 'feat/spin-the-widgets', pr: 9, verdict: 'pending', title: 'feat: spin the widgets', gated: '', error: '' }],
  columns: [
    { status: 'Inbox', count: 4 },
    { status: 'Ready', count: 2 },
    { status: 'In progress', count: 1 },
    { status: 'In review', count: 0 },
    { status: 'Needs you', count: 0 },
    { status: 'Done', count: 12 },
  ],
  ready: ['docs: write the guide'],
  titles: { PVTI_1: 'feat: spin the widgets' },
  prs: [{ number: 9, title: 'feat: spin the widgets', branch: 'feat/spin-the-widgets', isDraft: false, review: 'REVIEW_REQUIRED', mergeable: 'MERGEABLE', checks: 'ppr' }],
  feed: [{ at: Date.parse('2026-12-12T19:11:04Z'), item: 'PVTI_1', kind: 'push', detail: '#9' }],
  quota: {
    unpaced: false,
    pools: [
      {
        pool: 'claude',
        harness: 'claude',
        allowed: true,
        headroom: 3,
        stale: false,
        staleAge: '',
        missing: false,
        line: 'claude: week 14% (21% behind pace, resets 2026-12-20T22:00:00Z), 5h 10% (resets 2026-12-17T12:00:00Z), 3 lanes of headroom',
        closed: '',
      },
    ],
  },
  foreman: { pid: 42, since: 0 },
  polledAt: 1,
  errors: [],
}

const PANE = {
  plugin: 'hyperion',
  component: 'Pane',
  requestId: 'hyperion',
  props: { title: 'hyperion', isFocused: false, bodyColumns: 60, placement: 'dock', scroll: { offset: 0, bodyRows: 40 }, view: {} },
} as const

test('the pane draws the foreman, a lane, its pull request, the board and the journal, on every surface', async ($, on) => {
  on('clock.now', () => ({ value: Date.parse('2026-12-12T19:11:10Z') }))
  on('config.list', () => ({ value: [] }))
  on('state.get', (_, e) => (e.key === 'snapshot' ? { value: { value: SNAP, version: 1 } } : { value: { value: undefined, version: 0 } }))
  for (const surface of ['terminal', 'desktop'] as const) {
    const ui = await $.ui.mount({ ...PANE, surface })
    expect((await ui.find({ type: 'Text', text: /FOREMAN/ }))?.text).toMatch(/FOREMAN/)
    expect((await ui.find({ type: 'Text', text: /feat\/spin-the-widgets/ }))?.text).toMatch(/L1/)
    expect((await ui.find({ type: 'Text', text: /3 lanes of headroom/ }))?.text).toMatch(/21% behind pace/)
    expect((await ui.find({ type: 'Text', text: /claim/ }))?.text).toMatch(/merge/)
    expect((await ui.find({ type: 'Text', text: /#9 feat: spin/ }))?.text).toMatch(/#9/)
    expect((await ui.find({ type: 'Text', text: /Done/ }))?.text).toMatch(/Done/)
    expect((await ui.find({ type: 'Text', text: /push/ }))?.text).toMatch(/push/)
    await ui.unmount()
  }
})

test('with no project it says how to point it at one', async ($, on) => {
  on('clock.now', () => ({ value: 0 }))
  on('config.list', () => ({ value: [] }))
  const ui = await $.ui.mount({ ...PANE, surface: 'terminal' })
  expect((await ui.find({ type: 'Text', text: /hyp-pane <dir>/ }))?.text).toMatch(/\.hyperion\.toml/)
  expect((await ui.find({ type: 'Text', text: /IDLE/ }))?.text).toMatch(/IDLE/)
  await ui.unmount()
})

test('text: one line, short ages, cut to cells', () => {
  expect(oneLine('  fix\n\tthe   lane ')).toBe('fix the lane')
  expect([ago(5000), ago(125000), ago(7300000), ago(200000000)]).toEqual(['5s', '2m', '2h', '2d'])
  expect(cellWidth('ab漢✅')).toBe(6)
  expect(clip('漢字漢字', 5)).toBe('漢字…')
  expect(clip('short', 9)).toBe('short')
})

test('hyp brief --me --peek --json becomes quota lines or unpaced', () => {
  const parsed = parseQuota(
    JSON.stringify({
      quota: {
        unpaced: false,
        pools: [
          {
            pool: 'claude',
            harness: 'claude',
            allowed: false,
            headroom: 0,
            stale: true,
            stale_age: '15m',
            line: 'claude: week 14% (21% behind pace, stale 15m old, resets 2026-12-20T22:00:00Z), 5h 10% (stale 15m old, resets 2026-12-17T12:00:00Z), 0 lanes of headroom (closed)',
            closed: 'claims wait, nothing is broken; week stale (15m old), resets 2026-12-20T22:00:00Z',
          },
        ],
      },
    }),
  )
  expect(parsed?.unpaced).toBe(false)
  expect(parsed?.pools[0]?.stale).toBe(true)
  expect(parsed?.pools[0]?.staleAge).toBe('15m')
  expect(parsed?.pools[0]?.line).toMatch(/stale 15m old/)
  expect(parseQuota(JSON.stringify({ quota: { unpaced: true, pools: [] } }))).toEqual({ unpaced: true, pools: [] })
  expect(parseQuota('not json')).toBe(null)
})

test('the pane shows unpaced, stale snapshots with age, and closed gates', async ($, on) => {
  on('clock.now', () => ({ value: Date.parse('2026-12-12T19:11:10Z') }))
  on('config.list', () => ({ value: [] }))

  let current: Snapshot = { ...SNAP, quota: { unpaced: true, pools: [] } }
  on('state.get', (_, e) => (e.key === 'snapshot' ? { value: { value: current, version: 1 } } : { value: { value: undefined, version: 0 } }))

  let ui = await $.ui.mount({ ...PANE, surface: 'terminal' })
  expect((await ui.find({ type: 'Text', text: /unpaced/ }))?.text).toMatch(/unpaced/)
  await ui.unmount()

  current = {
    ...SNAP,
    quota: {
      unpaced: false,
      pools: [
        {
          pool: 'claude',
          harness: 'claude',
          allowed: false,
          headroom: 0,
          stale: true,
          staleAge: '15m',
          missing: false,
          line: 'claude: week 14% (21% behind pace, stale 15m old, resets 2026-12-20T22:00:00Z), 5h 10% (stale 15m old, resets 2026-12-17T12:00:00Z), 0 lanes of headroom (closed)',
          closed: 'claims wait, nothing is broken; week stale (15m old), resets 2026-12-20T22:00:00Z',
        },
      ],
    },
  }
  ui = await $.ui.mount({ ...PANE, surface: 'terminal' })
  expect((await ui.find({ type: 'Text', text: /stale 15m old/ }))?.text).toMatch(/0 lanes of headroom/)
  expect((await ui.find({ type: 'Text', text: /stale 15m$/ }))?.text).toBe('stale 15m')
  await ui.unmount()
})

test('the pane labels operator, choked, parked and stale lanes instead of working', async ($, on) => {
  on('clock.now', () => ({ value: Date.parse('2026-12-12T19:11:10Z') }))
  on('config.list', () => ({ value: [] }))

  const parsed = parseStatus(
    JSON.stringify([
      { item: 'PVTI_s', ref: 'acme/widgets#9', status: 'In progress', lane: '1', host: 'local', activity: 'stale', last_sign_age_seconds: 7200, branch: 'fix/s', title: 'fix: s' },
    ]),
  )
  expect(parsed[0]?.beatAge).toBe(7200)

  const base = { ref: 'acme/widgets#1', status: 'In progress', pr: null as number | null, verdict: '', title: 't', gated: '', error: '' }
  const current: Snapshot = {
    ...SNAP,
    lanes: [
      { ...base, item: 'PVTI_op', lane: '1', activity: 'operator', beatAge: null, branch: 'feat/op' },
      { ...base, item: 'PVTI_ch', lane: '2', activity: 'choked', beatAge: 900, branch: 'feat/ch' },
      { ...base, item: 'PVTI_pk', lane: '3', activity: 'parked', beatAge: null, branch: 'feat/pk' },
      { ...base, item: 'PVTI_st', lane: '4', activity: 'stale', beatAge: 7200, branch: 'feat/st' },
      { ...base, item: 'PVTI_st2', lane: '5', activity: 'stale', beatAge: null, branch: 'feat/st2' },
    ],
  }
  on('state.get', (_, e) => (e.key === 'snapshot' ? { value: { value: current, version: 1 } } : { value: { value: undefined, version: 0 } }))

  const ui = await $.ui.mount({ ...PANE, props: { ...PANE.props, scroll: { offset: 0, bodyRows: 60 } }, surface: 'terminal' })
  expect((await ui.find({ type: 'Text', text: /operator/ }))?.text).toMatch(/operator/)
  expect((await ui.find({ type: 'Text', text: /choked/ }))?.text).toMatch(/choked/)
  expect((await ui.find({ type: 'Text', text: /parked/ }))?.text).toMatch(/parked/)
  expect((await ui.find({ type: 'Text', text: /stale 2h/ }))?.text).toMatch(/stale 2h/)
  expect((await ui.find({ type: 'Text', text: /⚠ stale$/ }))?.text).toMatch(/⚠ stale$/)
  expect(await ui.find({ type: 'Text', text: /\bworking\b/ })).toBeFalsy()
  await ui.unmount()
})
