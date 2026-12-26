// Line-level review of a selected-passage rewrite. The model only returns the
// replacement for the selection; these helpers split it into hunks so each one
// can be accepted or rejected without touching any other paragraph.

export interface ResultHunk {
  id: string
  /** Offsets inside the selected source text. */
  start: number
  end: number
  removed: string
  added: string
}

export interface ResultReview {
  /** Offsets of the selection inside the whole document. */
  start: number
  end: number
  source: string
  replacement: string
  hunks: ResultHunk[]
}

function splitLines(text: string): string[] {
  if (text === '') return []
  return text.match(/[^\n]*\n|[^\n]+$/g) || []
}

type Op = { kind: 'same' | 'del' | 'ins'; text: string }

function diffOps(a: string[], b: string[]): Op[] {
  const n = a.length
  const m = b.length
  // Common prefix/suffix keeps the table small for a local edit in a long file.
  let prefix = 0
  while (prefix < n && prefix < m && a[prefix] === b[prefix]) prefix += 1
  let suffix = 0
  while (suffix < n - prefix && suffix < m - prefix && a[n - 1 - suffix] === b[m - 1 - suffix]) suffix += 1
  const rows = n - prefix - suffix
  const cols = m - prefix - suffix
  const table: number[][] = Array.from({ length: rows + 1 }, () => new Array<number>(cols + 1).fill(0))
  for (let i = rows - 1; i >= 0; i--) {
    for (let j = cols - 1; j >= 0; j--) {
      table[i]![j] = a[prefix + i] === b[prefix + j]
        ? table[i + 1]![j + 1]! + 1
        : Math.max(table[i + 1]![j]!, table[i]![j + 1]!)
    }
  }
  const ops: Op[] = []
  for (let k = 0; k < prefix; k++) ops.push({ kind: 'same', text: a[k]! })
  let i = 0
  let j = 0
  while (i < rows && j < cols) {
    if (a[prefix + i] === b[prefix + j]) {
      ops.push({ kind: 'same', text: a[prefix + i]! })
      i += 1
      j += 1
    } else if (table[i + 1]![j]! >= table[i]![j + 1]!) {
      ops.push({ kind: 'del', text: a[prefix + i]! })
      i += 1
    } else {
      ops.push({ kind: 'ins', text: b[prefix + j]! })
      j += 1
    }
  }
  while (i < rows) ops.push({ kind: 'del', text: a[prefix + i++]! })
  while (j < cols) ops.push({ kind: 'ins', text: b[prefix + j++]! })
  for (let k = n - suffix; k < n; k++) ops.push({ kind: 'same', text: a[k]! })
  return ops
}

/** Split the source→replacement change into independent, ordered hunks. */
export function diffSelection(source: string, replacement: string): ResultHunk[] {
  const a = splitLines(source)
  const b = splitLines(replacement)
  const ops = diffOps(a, b)
  const hunks: ResultHunk[] = []
  let sourceOffset = 0
  let index = 0
  while (index < ops.length) {
    if (ops[index]!.kind === 'same') {
      sourceOffset += ops[index]!.text.length
      index += 1
      continue
    }
    let removed = ''
    let added = ''
    while (index < ops.length && ops[index]!.kind !== 'same') {
      const op = ops[index]!
      if (op.kind === 'del') removed += op.text
      else added += op.text
      index += 1
    }
    hunks.push({ id: `hunk-${hunks.length}`, start: sourceOffset, end: sourceOffset + removed.length, removed, added })
    sourceOffset += removed.length
  }
  return hunks
}

/** Rebuild the whole document from the selection and the accepted hunk ids. */
export function applyHunks(document: string, review: ResultReview, accepted: ReadonlySet<string>): string {
  let selection = ''
  let cursor = 0
  for (const hunk of review.hunks) {
    selection += review.source.slice(cursor, hunk.start)
    selection += accepted.has(hunk.id) ? hunk.added : hunk.removed
    cursor = hunk.end
  }
  selection += review.source.slice(cursor)
  return document.slice(0, review.start) + selection + document.slice(review.end)
}

/** Up to `lines` complete lines of read-only context before and after a selection. */
export function selectionContext(document: string, start: number, end: number, lines = 3): { before: string; after: string } {
  const beforeLines = document.slice(0, start).split('\n')
  if (beforeLines[beforeLines.length - 1] === '') beforeLines.pop()
  let afterLines = document.slice(end).split('\n')
  if (afterLines[0] === '') afterLines = afterLines.slice(1)
  return {
    before: beforeLines.slice(-lines).join('\n'),
    after: afterLines.slice(0, lines).join('\n'),
  }
}
