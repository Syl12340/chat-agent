import { useEffect, useRef } from 'react'
import { chatStore } from './chatStore.ts'

// Register one editor's uncommitted work for as long as `active` is true.
// Saving, a failed save and the choice itself all keep `active` true; only a
// confirmed save or an explicit discard clears it. The draft text never leaves
// the component; the store only remembers that a reload would lose something.
export function useEditTransaction(active: boolean): void {
  const id = useRef<number | null>(null)
  useEffect(() => {
    if (active && id.current === null) id.current = chatStore.beginEdit()
    else if (!active && id.current !== null) {
      chatStore.endEdit(id.current)
      id.current = null
    }
  }, [active])
  useEffect(() => () => {
    if (id.current !== null) {
      chatStore.endEdit(id.current)
      id.current = null
    }
  }, [])
}
