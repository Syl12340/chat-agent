// Bundle entry: chat-agent loads this with a dynamic import and mounts it into
// the composer. A failed import leaves the plain <select> elements in place, so
// the composer keeps working even if the bundle never arrives.
import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
// Publishes html[data-input-modality]; the DSH focus sheet uses it to paint the
// ring only after keyboard navigation instead of on every click.
import '../dsh/input-modality.ts'
import { ModelThinking } from '../model-thinking/ModelThinking.tsx'
import type { ModelState, ModelThinkingBridge } from '../model-thinking/bridge.ts'

function Shell({ bridge }: { bridge: ModelThinkingBridge }) {
  // The composer is the owner of this data and pushes whole snapshots, so the
  // panel stores the snapshot it was handed instead of comparing references:
  // read() builds a fresh object each call and would loop under useSyncExternalStore.
  const [state, setState] = useState<ModelState>(() => bridge.read())
  useEffect(() => {
    setState(bridge.read())
    return bridge.subscribe(() => setState(bridge.read()))
  }, [bridge])
  return <ModelThinking state={state} onSelect={(model, thinking) => bridge.select(model, thinking)} />
}

/**
 * Render the model/thinking entry into a host element.
 * @param host - element the panel owns exclusively; nothing else may write into it.
 * @param bridge - read/select/subscribe against the composer's authoritative state.
 * @returns teardown that unmounts React and releases the host.
 */
export function mount(host: HTMLElement, bridge: ModelThinkingBridge): () => void {
  const root = createRoot(host)
  root.render(<Shell bridge={bridge} />)
  return () => { root.unmount() }
}

export { mountTurn, mountTool, mountReasoning } from '../chat/views.tsx'
