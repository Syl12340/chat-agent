import { test } from 'node:test'
import assert from 'node:assert/strict'
import { applyHunks, diffSelection, selectionContext } from '../src/components/resultDiff.ts'

const document = '# 标题\n\n第一段保持不变。\n\n旧句子甲。\n旧句子乙。\n\n结尾段落也不动。\n'
const start = document.indexOf('旧句子甲。')
const end = document.indexOf('\n\n结尾段落')
const source = document.slice(start, end)

test('a rewrite only touches the selected passage; unchanged text stays byte-identical', () => {
  const replacement = '新句子甲。\n新句子乙。'
  const review = { start, end, source, replacement, hunks: diffSelection(source, replacement) }
  const accepted = new Set(review.hunks.map(hunk => hunk.id))
  const next = applyHunks(document, review, accepted)
  assert.equal(next, document.slice(0, start) + replacement + document.slice(end))
  assert.equal(next.slice(0, start), document.slice(0, start))
  assert.equal(next.slice(next.length - (document.length - end)), document.slice(end))
})

test('rejecting every hunk restores the original document losslessly', () => {
  const replacement = '完全不同的第一行。\n不同的第二行。\n还多了一行。'
  const review = { start, end, source, replacement, hunks: diffSelection(source, replacement) }
  const rejected = applyHunks(document, review, new Set())
  assert.equal(rejected, document)
})

test('each hunk can be accepted independently', () => {
  const replacement = '新句子甲。\n旧句子乙。'
  const hunks = diffSelection(source, replacement)
  assert.equal(hunks.length, 1)
  const accepted = new Set(hunks.map(hunk => hunk.id))
  const next = applyHunks(document, { start, end, source, replacement, hunks }, accepted)
  assert.ok(next.includes('新句子甲。\n旧句子乙。'))
  assert.ok(!next.includes('旧句子甲。'))

  const twoHunks = diffSelection('甲。\n中间不变。\n乙。', '甲改。\n中间不变。\n乙改。')
  assert.equal(twoHunks.length, 2)
  const doc2 = '开头\n甲。\n中间不变。\n乙。\n结尾'
  const review2 = { start: 3, end: doc2.length - 3, source: '甲。\n中间不变。\n乙。', replacement: '甲改。\n中间不变。\n乙改。', hunks: twoHunks }
  const one = applyHunks(doc2, review2, new Set([twoHunks[0].id]))
  assert.equal(one, '开头\n甲改。\n中间不变。\n乙。\n结尾')
  const both = applyHunks(doc2, review2, new Set([twoHunks[0].id, twoHunks[1].id]))
  assert.equal(both, '开头\n甲改。\n中间不变。\n乙改。\n结尾')
})

test('selection context gives up to three lines on each side', () => {
  const body = 'l1\nl2\nl3\nl4\nSELECT\nr1\nr2\nr3\nr4'
  const start = body.indexOf('SELECT')
  const end = start + 'SELECT'.length
  const context = selectionContext(body, start, end, 3)
  assert.equal(context.before, 'l2\nl3\nl4')
  assert.equal(context.after, 'r1\nr2\nr3')
})
