import clsx from 'clsx'
import type { ResultReview } from './resultDiff.ts'
import css from './Modals.module.css'
import styles from './WorkspaceJobs.module.css'

// Line-level review of one rewrite suggestion: every hunk can be accepted or
// rejected on its own, and unaccepted hunks always keep the original text.
export function ResultDiffView({
  review,
  accepted,
  rejected,
  onAccept,
  onReject,
  onAcceptAll,
  onRejectAll,
  onUndo,
  canUndo,
  onClose,
}: {
  review: ResultReview
  accepted: ReadonlySet<string>
  rejected: ReadonlySet<string>
  onAccept: (id: string) => void
  onReject: (id: string) => void
  onAcceptAll: () => void
  onRejectAll: () => void
  onUndo: () => void
  canUndo: boolean
  onClose: () => void
}) {
  return (
    <section className={styles.diffPanel} aria-label="改写建议审阅">
      <header className={styles.diffHead}>
        <strong>改写建议 · {review.hunks.length} 处</strong>
        <span>逐块接受或拒绝；未接受的块保持原文。</span>
      </header>
      {review.hunks.map((hunk, index) => {
        const state = accepted.has(hunk.id) ? 'accepted' : rejected.has(hunk.id) ? 'rejected' : 'pending'
        return (
          <div key={hunk.id} className={styles.diffHunk} data-state={state}>
            <div className={styles.diffHunkHead}>
              <span>{`第 ${index + 1} 块 · ${state === 'accepted' ? '已接受' : state === 'rejected' ? '已拒绝' : '待审阅'}`}</span>
              <span className={styles.diffHunkActions}>
                <button type="button" className={css.btn} disabled={state === 'accepted'} onClick={() => onAccept(hunk.id)}>接受</button>
                <button type="button" className={css.btn} disabled={state === 'rejected'} onClick={() => onReject(hunk.id)}>拒绝</button>
              </span>
            </div>
            {hunk.removed && <pre className={clsx(styles.diffLine, styles.diffDel)} aria-label="原文">{hunk.removed.replace(/\n$/, '')}</pre>}
            {hunk.added && <pre className={clsx(styles.diffLine, styles.diffAdd)} aria-label="建议">{hunk.added.replace(/\n$/, '')}</pre>}
          </div>
        )
      })}
      <footer className={styles.diffFoot}>
        <button type="button" className={css.btn} onClick={onAcceptAll}>全部接受</button>
        <button type="button" className={css.btn} onClick={onRejectAll}>全部放弃</button>
        <button type="button" className={css.btn} disabled={!canUndo} onClick={onUndo}>撤销到上一版本</button>
        <button type="button" className={css.btn} onClick={onClose}>完成审阅</button>
      </footer>
    </section>
  )
}
