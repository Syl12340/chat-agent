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
  return surfaces.filter(surface => {
    const turnID = surface.view.turn_id
    return !turnID || !attached.has(turnID)
  })
}
