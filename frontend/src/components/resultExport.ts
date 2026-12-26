// Export helpers for the live result editor: raw Markdown, a standalone HTML
// reading copy with basic typography, and the same HTML for browser printing.

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, char => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[char] as string))
}

export function markdownAsHtml(title: string, markdown: string): string {
  const safeTitle = escapeHtml(title.trim() || '导出文档')
  return [
    '<!doctype html>',
    '<html lang="zh-CN"><head><meta charset="utf-8">',
    `<title>${safeTitle}</title>`,
    '<style>',
    'body{margin:0;background:#f7f7f5;color:#1e1e1c;font:16px/1.75 system-ui,-apple-system,"Segoe UI",sans-serif;}',
    'article{max-width:760px;margin:40px auto;padding:36px 44px;background:#fff;border-radius:12px;box-shadow:0 2px 18px rgba(0,0,0,.06);}',
    'h1{font-size:26px;margin:0 0 18px;}',
    'pre{white-space:pre-wrap;word-break:break-word;font:inherit;margin:0;}',
    '@media print{body{background:#fff;}article{box-shadow:none;margin:0;padding:0;max-width:none;}}',
    '</style></head><body>',
    `<article><h1>${safeTitle}</h1><pre>${escapeHtml(markdown)}</pre></article>`,
    '</body></html>',
  ].join('')
}

/** A safe base filename with the requested extension. */
export function exportFilename(name: string, extension: string): string {
  const base = (name.trim() || '导出文档').replace(/\.(md|markdown|html?)$/i, '').replace(/[\\/:*?"<>|]+/g, '_').slice(0, 120) || '导出文档'
  return `${base}.${extension}`
}

export function downloadText(filename: string, text: string, mime: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: mime }))
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function printHtml(html: string): void {
  const frame = document.createElement('iframe')
  frame.setAttribute('aria-hidden', 'true')
  frame.style.cssText = 'position:fixed;right:0;bottom:0;width:0;height:0;border:0;'
  document.body.appendChild(frame)
  const doc = frame.contentDocument
  if (!doc) { frame.remove(); return }
  doc.open()
  doc.write(html)
  doc.close()
  frame.onload = () => {
    frame.contentWindow?.focus()
    frame.contentWindow?.print()
    setTimeout(() => frame.remove(), 1000)
  }
}
