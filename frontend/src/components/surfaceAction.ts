// A one-shot gate for card actions. While a request is in flight every further
// click is dropped, including clicks that land before React re-renders the
// button's disabled state. The gate re-arms once the request settles.
export function createActionGate(run: () => Promise<unknown>): () => Promise<boolean> {
  let busy = false
  return async () => {
    if (busy) return false
    busy = true
    try {
      await run()
      return true
    } finally {
      busy = false
    }
  }
}
