import type { PersistentSurfaceItem } from '../types/events.ts'

// Cards are drawn under the turn they belong to, and the transcript only holds a
// window of turns. A card whose turn has scrolled out of that window still exists and
// still has content, so it is collected here and drawn apart from the list rather than
// disappearing with its turn.
export function detachedSurfaces(
  turns: ReadonlyArray<{ turnId?: string }>,
  surfaces: ReadonlyArray<PersistentSurfaceItem>,
): PersistentSurfaceItem[] {
  const attached = new Set(turns.flatMap(turn => (turn.turnId ? [turn.turnId] : [])))
  // The same card can arrive more than once (a newer revision streamed in beside the
  // older fetch). Keep one entry per id: the highest revision wins.
  const latest = new Map<string, PersistentSurfaceItem>()
  for (const surface of surfaces) {
    const previous = latest.get(surface.id)
    if (!previous || surface.revision >= previous.revision) latest.set(surface.id, surface)
  }
  return [...latest.values()]
    .filter(surface => {
      const turnID = surface.view.turn_id
      return !turnID || !attached.has(turnID)
    })
    // Newest first, matching the order of the surface page; the id breaks ties so the
    // stack never reshuffles between renders.
    .sort((a, b) => {
      if (a.created_at !== b.created_at) return a.created_at < b.created_at ? 1 : -1
      if (a.id !== b.id) return a.id < b.id ? -1 : 1
      return 0
    })
}
