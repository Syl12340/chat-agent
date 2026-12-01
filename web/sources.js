// Sources are a projection of recorded tool output, never a new fetch. Keep each
// observation separate: two revisions of one URL are not interchangeable proof.
export function sourceURL(value) {
  try { const url = new URL(value); return ['https:', 'http:'].includes(url.protocol) && !url.username && !url.password ? url.href : ''; }
  catch { return ''; }
}
export function collectSources(tools) {
  const sources = new Map();
  const add = (raw, kind, citation = '') => {
    const url = sourceURL(raw?.url || raw?.link);
    if (!url) return;
    const revision = raw.revision || raw.page_revision;
    const reference = citation || raw.citation || (raw.page_id && revision ? `${raw.page_id}@${revision}` : '');
    const text = kind === 'search' ? raw.snippet : raw.content ?? raw.excerpt;
    const offset = Number.isSafeInteger(raw.offset) ? raw.offset : 0;
    const key = `${url}|${reference || kind}|${offset}`;
    const entry = {url, title: String(raw.title || raw.name || new URL(url).hostname),
      text: typeof text === 'string' ? text : '', kind, citation: reference,
      observed: raw.observed_at || '', offset, truncated: !!raw.truncated};
    const old = sources.get(key);
    if (!old || entry.text.length > old.text.length) sources.set(key, entry);
  };
  for (const tool of tools || []) {
    if (!['web_search','web_fetch','web_open','web_read'].includes(tool.name) || !tool.output || tool.error) continue;
    let value; try { value = JSON.parse(tool.output); } catch { continue; }
    if (tool.name === 'web_search') {
      const rows = Array.isArray(value) ? value : value?.results;
      for (const row of Array.isArray(rows) ? rows : []) add(row, 'search');
    } else if (value?.page) add(value.page, 'page', value.citation);
    else if (value) add(value, 'page');
  }
  return [...sources.values()];
}
export function sourceLocation(source) {
  return [source.kind === 'search' ? '搜索摘要 · 尚不代表已阅读全文' : '本次工具记录的网页片段',
    source.citation, source.offset ? `偏移 ${source.offset}` : '',
    source.observed, source.truncated ? '内容已截断' : '', source.url].filter(Boolean).join(' · ');
}
