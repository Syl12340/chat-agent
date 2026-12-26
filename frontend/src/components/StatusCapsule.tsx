import clsx from 'clsx'
import type { StatusCapsule as Capsule } from './statusCapsule.ts'
import css from './StatusCapsule.module.css'

// The capsule is one clickable line above the composer. The dot carries the
// semantic colour; all motion is disabled under prefers-reduced-motion.
export function StatusCapsuleView({ capsule, onClick }: { capsule: Capsule; onClick?: () => void }) {
  const content = (
    <>
      <span className={css.dot} aria-hidden="true" />
      <span className={css.label}>{capsule.label}</span>
      {capsule.detail && <span className={css.detail}>{capsule.detail}</span>}
    </>
  )
  return (
    <div className={clsx(css.wrap, css[capsule.kind])} data-state={capsule.kind}>
      {onClick
        ? <button type="button" className={css.capsule} onClick={onClick}>{content}</button>
        : <span className={css.capsule}>{content}</span>}
    </div>
  )
}
