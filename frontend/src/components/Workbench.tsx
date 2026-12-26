import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { clampWorkbenchWidth, unpinWorkbench, useWorkbench, wideWorkbench, WORKBENCH_WIDTH, type WorkbenchItem } from '../store/workbench.ts'
import { JobBoard } from './WorkspaceJobs.tsx'
import { PresentationView } from './PresentationView.tsx'
import { chatStore } from '../store/chatStore.ts'
import { uploadDocument } from './ResultEditor.tsx'
import { downloadText, exportFilename, markdownAsHtml, printHtml } from './resultExport.ts'
import css from './Workbench.module.css'

// The pinned, wide-screen right panel: a result draft can stay editable while
// the conversation continues on the left (左聊右改), and the job board or a
// large declarative card can be watched at the same time.
export function WorkbenchPanel() {
  const item = useWorkbench()
  const [collapsed, setCollapsed] = useState(false)
  const [width, setWidth] = useState<number>(WORKBENCH_WIDTH.initial)
  const [wide, setWide] = useState(() => wideWorkbench())
  useEffect(() => {
    const query = window.matchMedia('(min-width: 1200px)')
    const update = () => setWide(query.matches)
    update()
    query.addEventListener('change', update)
    return () => query.removeEventListener('change', update)
  }, [])
  useEffect(() => {
    if (!wide) unpinWorkbench()
  }, [wide])
  if (!item || !wide) return null
  return <aside className={css.panel} style={{ width: collapsed ? 46 : width }} aria-label="右侧工作台" data-workbench={item.kind}>
    <header className={css.head}>
      {!collapsed && <strong className={css.title} title={item.title}>{item.title}</strong>}
      <button type="button" className={css.iconBtn} aria-label={collapsed ? '展开右侧工作台' : '折叠右侧工作台'}
        aria-expanded={!collapsed} onClick={() => setCollapsed(value => !value)}>{collapsed ? '«' : '»'}</button>
      {!collapsed && <button type="button" className={css.iconBtn} aria-label="取消固定右侧工作台"
        onClick={() => { unpinWorkbench(); setCollapsed(false) }}>×</button>}
    </header>
    {!collapsed && <div className={css.body}>
      {item.kind === 'result' && <WorkbenchResult item={item} />}
      {item.kind === 'jobs' && <JobBoard />}
      {item.kind === 'surface' && <WorkbenchSurface item={item} />}
    </div>}
    {!collapsed && <div className={css.resize} role="separator" aria-label="调整右侧工作台宽度" aria-orientation="vertical"
      tabIndex={0} aria-valuemin={460} aria-valuemax={540} aria-valuenow={width}
      onKeyDown={event => {
        if (event.key === 'ArrowLeft') { event.preventDefault(); setWidth(value => clampWorkbenchWidth(value - 20)) }
        else if (event.key === 'ArrowRight') { event.preventDefault(); setWidth(value => clampWorkbenchWidth(value + 20)) }
      }}
      onPointerDown={event => event.currentTarget.setPointerCapture(event.pointerId)}
      onPointerMove={event => {
        if (event.currentTarget.hasPointerCapture(event.pointerId)) {
          setWidth(clampWorkbenchWidth(innerWidth - event.clientX))
        }
      }} />}
  </aside>
}

function WorkbenchResult({ item }: { item: Extract<WorkbenchItem, { kind: 'result' }> }) {
  const [text, setText] = useState(item.text)
  const [note, setNote] = useState('')
  const [saving, setSaving] = useState(false)
  useEffect(() => { setText(item.text); setNote(''); setSaving(false) }, [item.key, item.text])
  async function save() {
    if (saving || !text.trim()) return
    setSaving(true)
    setNote('')
    try {
      const name = (item.title.trim() || '编辑副本').replace(/\.md$/i, '') + '.md'
      await uploadDocument(item.roleId, new File([text], name, { type: 'text/markdown' }))
      setNote(`已另存为课件 · ${name}`)
    } catch (error) {
      setNote((error as Error).message || '保存未确认，请先核对课件列表。')
    } finally {
      setSaving(false)
    }
  }
  return <div className={css.result}>
    <textarea className={css.editor} aria-label="活文档正文" value={text}
      onChange={event => setText(event.target.value)} />
    <div className={css.actions}>
      <button type="button" disabled={saving || !text.trim()} onClick={() => void save()}>{saving ? '保存中…' : '另存为课件'}</button>
      <button type="button" onClick={() => downloadText(exportFilename(item.title, 'md'), text, 'text/markdown;charset=utf-8')}>导出 .md</button>
      <button type="button" onClick={() => downloadText(exportFilename(item.title, 'html'), markdownAsHtml(item.title, text), 'text/html;charset=utf-8')}>导出 .html</button>
      <button type="button" onClick={() => printHtml(markdownAsHtml(item.title, text))}>打印 / PDF</button>
    </div>
    {note && <p role="status" className={clsx(css.note)}>{note}</p>}
  </div>
}

function WorkbenchSurface({ item }: { item: Extract<WorkbenchItem, { kind: 'surface' }> }) {
  return <div className={css.surface}>
    <PresentationView view={item.view} onEffect={effect => {
      if (effect.type === 'insert_draft' && effect.text) {
        chatStore.setDraftText([chatStore.getSnapshot().draftText, effect.text].filter(Boolean).join('\n\n'))
        chatStore.setNotice('已填入草稿')
      } else if (effect.type === 'toast' && effect.text) {
        chatStore.setNotice(effect.text)
      } else if (effect.type === 'copy' && effect.text) {
        void navigator.clipboard?.writeText(effect.text).then(() => chatStore.setNotice('已复制到剪贴板。'))
      } else {
        chatStore.setNotice('这项卡片操作请在原会话中继续。')
      }
    }} />
  </div>
}
