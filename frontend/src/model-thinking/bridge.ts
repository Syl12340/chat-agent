// The seam between the React panel and chat-agent's own composer state.
// chat-agent keeps model selection authoritative in chat-input.js (its select
// elements still drive submission, preferences and the vision check), so the
// panel reads and writes through this adapter instead of owning a copy. One
// source of truth, two readers.

export interface ModelOption {
  id: string
  label: string
  thinking: string[]
}

export interface ModelState {
  models: ModelOption[]
  model: string
  thinking: string
}

export interface ModelThinkingBridge {
  /** Current selection, straight from the composer. */
  read(): ModelState
  /** Apply a selection. The composer validates the level against the model. */
  select(model: string, thinking: string): void
  /** Notified after the composer re-renders its options. */
  subscribe(listener: () => void): () => void
}

/** Short labels for the segmented control; the composer keeps the long ones. */
export const THINKING_LABELS: Readonly<Record<string, string>> = Object.freeze({
  off: '关闭',
  medium: '中',
  high: '高',
  ultra: '超高',
})

/** Ordered levels, so the control does not depend on the provider's array order. */
export const THINKING_ORDER: readonly string[] = Object.freeze(['off', 'medium', 'high', 'ultra'])

/** Either half of the entry reads the same way: "ECNU Max · 思考 高". */
export function describeSelection(state: ModelState): { model: string; thinking: string } {
  const model = state.models.find(item => item.id === state.model)
  return {
    model: model?.label || state.model || '模型',
    thinking: state.thinking === 'off' ? '不思考' : `思考 ${THINKING_LABELS[state.thinking] || state.thinking}`,
  }
}
