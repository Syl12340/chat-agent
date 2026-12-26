// Pinned right-hand workbench: a small external store so any card or editor can
// pin itself without threading props through every layer.
import { useSyncExternalStore } from 'react'
import type { PresentationView } from '../types/events.ts'

export type WorkbenchItem =
  | { kind: 'result'; key: string; title: string; roleId: string; text: string }
  | { kind: 'jobs'; key: string; title: string }
  | { kind: 'surface'; key: string; title: string; view: PresentationView }

let current: WorkbenchItem | null = null
const listeners = new Set<() => void>()
function emit() { for (const listener of listeners) listener() }

export function pinWorkbench(item: WorkbenchItem): void {
  current = item
  emit()
}

export function unpinWorkbench(): void {
  if (current === null) return
  current = null
  emit()
}

export function getWorkbench(): WorkbenchItem | null { return current }

export function subscribeWorkbench(listener: () => void): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useWorkbench(): WorkbenchItem | null {
  return useSyncExternalStore(subscribeWorkbench, getWorkbench, () => null)
}

/** The pinned panel only exists on desktop wide screens (>= 1200px). */
export function wideWorkbench(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' &&
    window.matchMedia('(min-width: 1200px)').matches
}

export const WORKBENCH_WIDTH = { min: 460, initial: 480, max: 540 } as const

/** Drag/resize is clamped to the 460–540px range from the design brief. */
export function clampWorkbenchWidth(value: number): number {
  if (!Number.isFinite(value)) return WORKBENCH_WIDTH.initial
  return Math.round(Math.max(WORKBENCH_WIDTH.min, Math.min(WORKBENCH_WIDTH.max, value)))
}
