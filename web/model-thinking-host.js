// Loads the React bundle that renders the model and thinking entry.
// chat-input.js stays the owner of the selection: the panel reads a snapshot and
// writes through applyModelSelection, so the native selects and the panel are two
// views of one value rather than two copies.

/**
 * Mount the React entry into its host element.
 * @param {object} options
 * @param {HTMLElement|null} options.host - element the panel owns exclusively.
 * @param {object} options.chatInput - the composer, exposing modelState/applyModelSelection/observeOptions.
 * @returns {Promise<boolean>} whether the panel took over the entry.
 */
export async function mountModelThinking({ host, chatInput }) {
  if (!host || !chatInput?.modelState) return false;
  try {
    const module = await import('/dist/model-thinking.js');
    module.mount(host, {
      read: () => chatInput.modelState(),
      select: (model, thinking) => chatInput.applyModelSelection(model, thinking),
      subscribe: listener => chatInput.observeOptions(listener),
    });
  } catch (error) {
    // The selects remain in the document and still work, so a bundle that never
    // arrives costs the new panel, not the ability to change model.
    console.warn('模型与思考强度面板未加载，继续使用原生选择器。', error);
    return false;
  }
  host.hidden = false;
  document.body.classList.add('model-panel-ready');
  return true;
}
