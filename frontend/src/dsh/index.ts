// The slice of DSH's component library chat-agent reuses, copied from
// deepseek-harness fcc0ad46 (dsh 0.2.2-rc.1), packages/client/ui-primitives.
// Only components whose dependency chain stops at react/clsx are here; anything
// reaching Cordis, the slot renderer, or the session data layer stays upstream.
// See THIRD_PARTY_NOTICES.md for provenance and modifications.

export { Button } from './Button.tsx'
export type { ButtonVariant } from './Button.tsx'
export { INPUT_MODALITY, INPUT_MODALITY_ATTRIBUTE, pointerModality } from './input-modality.ts'
export { MenuGroup } from './MenuGroup.tsx'
export { MenuSurface } from './MenuSurface.tsx'
export { Pill } from './Pill.tsx'
export { useAnchoredMaxHeight } from './useAnchoredMaxHeight.ts'
export { useDismissOnOutsidePointer } from './useDismissOnOutsidePointer.ts'
