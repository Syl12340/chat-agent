// Keep a visible paragraph/row in place when earlier content changes height.
// The message key is the fallback when a renderer replaces the paragraph node.
export function createReadingPosition({container, messages, scope, following, suspended, followBottom}) {
  let saved = null, savedScope = null;
  const blocks = '.rich-text-segment :is(p,li,pre,h1,h2,h3,h4,table,img), .tool-log > summary, .reasoning-log > summary, .reasoning-body, .tool-output';
  function capture() {
    const edge = container.getBoundingClientRect().top;
    const message = [...messages.children].find(node => node.dataset.messageId && node.getBoundingClientRect().bottom > edge);
    const candidates = message ? [...message.querySelectorAll(blocks)] : [];
    const visible = candidates.find(node => node.getClientRects().length && node.getBoundingClientRect().bottom > edge);
    const node = visible || message;
    return {top: container.scrollTop, key: message?.dataset.messageId, node,
      index: visible ? candidates.indexOf(visible) : -1,
      offset: node ? node.getBoundingClientRect().top - edge : 0};
  }
  function remember() { saved = capture(); savedScope = scope(); }
  function restore(anchor) {
    if (!anchor) return;
    const message = anchor.key && [...messages.children].find(node => node.dataset.messageId === anchor.key);
    const node = message && (anchor.node?.isConnected && message.contains(anchor.node) ? anchor.node
      : anchor.index >= 0 ? message.querySelectorAll(blocks)[anchor.index] || message : message);
    container.scrollTop = node
      ? container.scrollTop + node.getBoundingClientRect().top - container.getBoundingClientRect().top - anchor.offset
      : anchor.top;
    remember();
  }
  container.addEventListener('scroll', remember, {passive:true});
  // Browser anchoring and our explicit anchor must not both compensate a resize.
  container.style.overflowAnchor = 'none';
  const observer = new ResizeObserver(() => {
    if (suspended() || savedScope !== scope()) { remember(); return; }
    if (following()) { followBottom(); remember(); }
    else restore(saved);
  });
  observer.observe(messages);
  observer.observe(container);
  remember();
  return {capture, restore, remember};
}
