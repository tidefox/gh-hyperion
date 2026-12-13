// Text for terminal cells: titles fold to one line and are cut to fit a column.

/** One line: every run of whitespace becomes a single space. */
export function oneLine(text: string): string {
  return text.split(/\s+/).filter(Boolean).join(' ')
}

/** A short age: 42s, 7m, 3h, 2d. */
export function ago(ms: number): string {
  const secs = Math.max(0, Math.floor(ms / 1000))
  const steps: [number, string][] = [[86400, 'd'], [3600, 'h'], [60, 'm']]
  for (const [size, unit] of steps) if (secs >= size) return `${Math.floor(secs / size)}${unit}`
  return `${secs}s`
}

/** Code point ranges a terminal draws two cells wide (Hangul, CJK, fullwidth forms, emoji). */
const WIDE_RANGES: [number, number][] = [
  [0x1100, 0x115f], [0x231a, 0x231b], [0x23e9, 0x23ec], [0x23f0, 0x23f0], [0x23f3, 0x23f3],
  [0x2614, 0x2615], [0x2648, 0x2653], [0x267f, 0x267f], [0x2693, 0x2693], [0x26a1, 0x26a1],
  [0x26aa, 0x26ab], [0x26bd, 0x26be], [0x26c4, 0x26c5], [0x26ce, 0x26ce], [0x26d4, 0x26d4],
  [0x26ea, 0x26ea], [0x26f2, 0x26f3], [0x26f5, 0x26f5], [0x26fa, 0x26fa], [0x26fd, 0x26fd],
  [0x2705, 0x2705], [0x270a, 0x270b], [0x2728, 0x2728], [0x274c, 0x274c], [0x274e, 0x274e],
  [0x2753, 0x2755], [0x2757, 0x2757], [0x2795, 0x2797], [0x27b0, 0x27b0], [0x27bf, 0x27bf],
  [0x2b1b, 0x2b1c], [0x2b50, 0x2b50], [0x2b55, 0x2b55], [0x2e80, 0x303e], [0x3041, 0x33ff],
  [0x3400, 0x4dbf], [0x4e00, 0x9fff], [0xa000, 0xa4cf], [0xac00, 0xd7a3], [0xf900, 0xfaff],
  [0xfe10, 0xfe19], [0xfe30, 0xfe6f], [0xff00, 0xff60], [0xffe0, 0xffe6], [0x1f004, 0x1f004],
  [0x1f0cf, 0x1f0cf], [0x1f18e, 0x1f18e], [0x1f191, 0x1f19a], [0x1f1e6, 0x1f2ff],
  [0x1f300, 0x1f64f], [0x1f680, 0x1f6ff], [0x1f7e0, 0x1f7eb], [0x1f90c, 0x1f9ff],
  [0x1fa70, 0x1faff], [0x20000, 0x3fffd],
]

/** Code point ranges that take no cell: combining marks, zero-width spaces and joiners, selectors. */
const ZERO_RANGES: [number, number][] = [
  [0x0300, 0x036f], [0x200b, 0x200f], [0x20d0, 0x20ff], [0xfe00, 0xfe0f],
]

const within = (cp: number, ranges: [number, number][]) => ranges.some(([lo, hi]) => cp >= lo && cp <= hi)

/** Cells one character takes in a terminal: 0, 1 or 2. */
function cells(ch: string): number {
  const cp = ch.codePointAt(0) ?? 0
  if (cp < 0x300) return 1
  if (within(cp, ZERO_RANGES)) return 0
  return within(cp, WIDE_RANGES) ? 2 : 1
}

/** Cells a string takes in a terminal. */
export function cellWidth(text: string): number {
  let total = 0
  for (const ch of text) total += cells(ch)
  return total
}

/** The text in at most `room` cells, ending in … when it had to be cut. */
export function clip(text: string, room: number): string {
  if (cellWidth(text) <= room) return text
  if (room < 1) return ''
  let kept = ''
  let used = 0
  for (const ch of text) {
    const w = cells(ch)
    if (used + w > room - 1) break
    kept += ch
    used += w
  }
  return kept + '…'
}
