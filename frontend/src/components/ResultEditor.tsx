import { useEffect, useRef, useState } from 'react'
import { chatStore } from '../store/chatStore.ts'
import { useEditTransaction } from '../store/editing.ts'
import { pinWorkbench, wideWorkbench } from '../store/workbench.ts'
import { applyHunks, diffSelection, selectionContext, type ResultReview } from './resultDiff.ts'
import { pushResultHistory, undoResultHistory } from './resultHistory.ts'
import { ResultDiffView } from './ResultDiffView.tsx'
import { downloadText, exportFilename, markdownAsHtml, printHtml } from './resultExport.ts'
import css from './Modals.module.css'
import styles from './WorkspaceJobs.module.css'

export async function uploadDocument(roleId: string, file: File) {
  if (file.size > 16 * 1024 * 1024) throw new Error('课件不能超过 16 MiB')
  const data = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1] || '')
    reader.onerror = () => reject(new Error('无法读取课件'))
    reader.readAsDataURL(file)
  })
  await chatStore.client.json(`/api/courseware?role_id=${encodeURIComponent(roleId)}`, {
    method: 'POST',
    body: JSON.stringify({ name: file.name, media_type: file.type || 'application/octet-stream', data_base64: data }),
  })
}

type Props = { title: string; roleId: string; label: string; autoOpen?: boolean } & (
  { text: string } | { documentId: string; onSaved: () => void }
)

// Presets are only instructions for a selected passage; the server sends the
// selection and its neighbouring lines, never the whole document.
const REWRITE_PRESETS = [
  { label: '精简', instruction: '精简这段文字，保留关键信息，不改变原意。' },
  { label: '扩写', instruction: '扩写这段文字，补充必要的细节与例子，保持原意。' },
  { label: '改语气', instruction: '调整这段文字的语气，使其更自然、适合直接发给读者，同时保持原意。' },
  { label: '解释', instruction: '保留原文，并在原文之后紧接着补充一句面向学习者的简短解释。' },
]

type PendingReview = ResultReview & { base: string }

// Keep unsaved command output in memory. A copy only enters role search on explicit save.
export function ResultEditor(props: Props) {
  const [open, setOpen] = useState(Boolean(props.autoOpen))
  return <>
    <button type="button" className={css.btn} onClick={() => setOpen(true)}>{props.label}</button>
    {open && <Editor {...props} close={() => setOpen(false)} />}
  </>
}

function Editor(props: Props & { close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const { title, roleId } = props
  const roleName = chatStore.getSnapshot().roles.find(role => role.id === roleId)?.name || roleId
  const documentId = 'documentId' in props ? props.documentId : ''
  const [name, setName] = useState(title)
  const [body, setBody] = useState<string | null>('text' in props ? props.text : null)
  const [dirty, setDirty] = useState(false)
  const [discard, setDiscard] = useState(false)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  const [saved, setSaved] = useState(false)
  const [selection, setSelection] = useState<{ start: number; end: number; text: string } | null>(null)
  const [rewriteBusy, setRewriteBusy] = useState(false)
  const [review, setReview] = useState<PendingReview | null>(null)
  const [accepted, setAccepted] = useState<Set<string>>(new Set())
  const [rejected, setRejected] = useState<Set<string>>(new Set())
  const [history, setHistory] = useState<string[]>([])
  const [customOpen, setCustomOpen] = useState(false)
  const [customText, setCustomText] = useState('')
  // Dirty, saving and a failed save all keep reloads (including a new service
  // worker taking over another tab) from throwing this copy away.
  useEditTransaction(dirty || busy || rewriteBusy)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    const controller = new AbortController()
    const { signal } = controller
    if (documentId) {
      const query = new URLSearchParams({ role_id: roleId })
      void chatStore.client.request(`/api/courseware/${encodeURIComponent(documentId)}/file?${query}`, { signal })
        .then(async response => {
          const raw = await response.arrayBuffer()
          if (signal.aborted) return
          if (raw.byteLength > 1024 * 1024) throw new Error('编辑仅支持 1 MiB 以内的文本')
          setBody(new TextDecoder('utf-8', { fatal: true }).decode(raw))
        }).catch(err => {
          if (!signal.aborted) setNote(err instanceof TypeError ? '请使用 UTF-8 编码的文本原件' : err.message || '原件读取失败')
        })
    }
    return () => { controller.abort(); dialog.close() }
  }, [roleId, documentId])

  function change() {
    setDirty(true)
    setSaved(false)
    setNote('')
    setDiscard(false)
  }
  function close() {
    if (busy) return
    if (dirty) setDiscard(true)
    else props.close()
  }
  function applyBody(next: string) {
    if (body === null || body === next) return
    setHistory(current => pushResultHistory(current, body))
    setBody(next)
    change()
  }
  function resetReview() {
    setReview(null)
    setAccepted(new Set())
    setRejected(new Set())
  }
  function trackSelection(event: React.SyntheticEvent<HTMLTextAreaElement>) {
    const el = event.currentTarget
    const start = el.selectionStart ?? 0
    const end = el.selectionEnd ?? 0
    if (end > start) setSelection({ start, end, text: el.value.slice(start, end) })
    else setSelection(null)
  }
  async function requestRewrite(instruction: string) {
    if (!body || !selection || rewriteBusy) return
    const sid = chatStore.getSnapshot().currentSessionId
    if (!sid) { setNote('当前没有可用会话，改写没有提交。'); return }
    const command = instruction.trim()
    if (!command) return
    setRewriteBusy(true)
    setNote('')
    setCustomOpen(false)
    try {
      const context = selectionContext(body, selection.start, selection.end, 3)
      const source = body.slice(selection.start, selection.end)
      const result = await chatStore.client.json<{ replacement?: string }>(
        `/api/sessions/${encodeURIComponent(sid)}/documents/rewrite`,
        { method: 'POST', body: JSON.stringify({
          before: context.before, selection: source, after: context.after,
          instruction: command, start: selection.start, end: selection.end,
        }) },
      )
      const replacement = typeof result.replacement === 'string' ? result.replacement : ''
      if (!replacement.trim()) { setNote('模型没有返回可用的修改。'); return }
      if (replacement === source) { setNote('模型认为这段无需修改。'); return }
      const hunks = diffSelection(source, replacement)
      if (hunks.length === 0) { setNote('没有可审阅的修改。'); return }
      setReview({ base: body, start: selection.start, end: selection.end, source, replacement, hunks })
      setAccepted(new Set())
      setRejected(new Set())
    } catch (error) {
      setNote((error as Error).message || '改写未完成，请稍后重试。')
    } finally {
      setRewriteBusy(false)
    }
  }
  function decideHunk(id: string, accept: boolean) {
    if (!review) return
    const nextAccepted = new Set(accepted)
    const nextRejected = new Set(rejected)
    if (accept) { nextAccepted.add(id); nextRejected.delete(id) }
    else { nextRejected.add(id); nextAccepted.delete(id) }
    setAccepted(nextAccepted)
    setRejected(nextRejected)
    applyBody(applyHunks(review.base, review, nextAccepted))
  }
  function acceptAllHunks() {
    if (!review) return
    const all = new Set(review.hunks.map(hunk => hunk.id))
    setAccepted(all)
    setRejected(new Set())
    applyBody(applyHunks(review.base, review, all))
  }
  function rejectAllHunks() {
    if (!review) return
    setAccepted(new Set())
    setRejected(new Set(review.hunks.map(hunk => hunk.id)))
    applyBody(review.base)
  }
  function undoVersion() {
    if (body === null || history.length === 0) return
    const step = undoResultHistory(history)
    if (step.body === null) return
    setHistory(step.history)
    setBody(step.body)
    setDirty(true)
    setSaved(false)
    setNote('已撤销到上一版本。')
    resetReview()
  }
  async function save() {
    if (!body?.trim() || !name.trim() || busy || saved) return
    const filename = name.trim().replace(/\.md$/i, '') + '.md'
    if (/[\\/]/.test(filename) || new TextEncoder().encode(filename).length > 180) {
      setNote('请缩短文件名并去掉路径分隔符')
      return
    }
    const file = new File([body], filename, { type: 'text/markdown' })
    if (file.size > 1024 * 1024) { setNote('副本不能超过 1 MiB'); return }
    setBusy(true)
    setNote('')
    try {
      await uploadDocument(roleId, file)
      setDirty(false)
      setSaved(true)
      setNote(`已存入课件 · ${filename}`)
      if ('onSaved' in props) props.onSaved()
    } catch (err) {
      setNote((err as Error).message || '保存未确认，请先核对课件列表')
    } finally {
      setBusy(false)
    }
  }
  const exportBody = body || ''
  return <dialog ref={ref} aria-label="编辑成果副本" className={styles.editor}
    onCancel={event => { event.preventDefault(); close() }}>
    <header className={styles.editorHead}>
      <h3>{name.trim() || '编辑副本'}</h3>
      <span className={styles.editorState} role="status">{busy ? '保存中…' : dirty ? '未保存' : saved ? '已保存' : ''}</span>
      <button type="button" className={styles.editorClose} aria-label="关闭编辑器" disabled={busy} onClick={close}>×</button>
    </header>
    <div className={styles.editorBody}>
      <label className={css.field}>文件名
        <input value={name} disabled={busy} onChange={event => { setName(event.target.value); change() }} />
      </label>
      {body === null ? !note && <p role="status">读取原件中…</p> :
        <label className={css.field}>Markdown 正文
          <textarea ref={textareaRef} value={body} disabled={busy} onSelect={trackSelection}
            onChange={event => {
              setBody(event.target.value)
              change()
              if (review) resetReview()
            }} />
        </label>}
      {body !== null && !review && selection && (
        <div className={styles.rewriteBar} role="toolbar" aria-label="选中文本改写">
          <span className={styles.rewriteHint}>已选 {selection.text.length} 字</span>
          {REWRITE_PRESETS.map(preset => (
            <button key={preset.label} type="button" className={css.btn} disabled={rewriteBusy}
              onClick={() => void requestRewrite(preset.instruction)}>{preset.label}</button>
          ))}
          <button type="button" className={css.btn} disabled={rewriteBusy} onClick={() => setCustomOpen(value => !value)}>自定义…</button>
          {rewriteBusy && <span role="status">正在改写选段…</span>}
        </div>
      )}
      {body !== null && !review && customOpen && (
        <div className={styles.rewriteBar}>
          <input aria-label="自定义改写指令" value={customText} placeholder="例如：改写成给初中生的解释"
            onChange={event => setCustomText(event.target.value)} />
          <button type="button" className={css.btn} disabled={!customText.trim() || rewriteBusy}
            onClick={() => void requestRewrite(customText)}>改写选段</button>
        </div>
      )}
      {review && (
        <ResultDiffView
          review={review}
          accepted={accepted}
          rejected={rejected}
          onAccept={id => decideHunk(id, true)}
          onReject={id => decideHunk(id, false)}
          onAcceptAll={acceptAllHunks}
          onRejectAll={rejectAllHunks}
          onUndo={undoVersion}
          canUndo={history.length > 0}
          onClose={resetReview}
        />
      )}
      <p className={css.muted}>「{roleName}」可检索另存的课件。请先移除敏感信息。原件保留。</p>
      <div className={styles.editorExport} role="group" aria-label="导出与版本">
        <button type="button" className={css.btn} disabled={body === null} onClick={() => downloadText(exportFilename(name, 'md'), exportBody, 'text/markdown;charset=utf-8')}>导出 .md</button>
        <button type="button" className={css.btn} disabled={body === null} onClick={() => downloadText(exportFilename(name, 'html'), markdownAsHtml(name, exportBody), 'text/html;charset=utf-8')}>导出 .html</button>
        <button type="button" className={css.btn} disabled={body === null} onClick={() => printHtml(markdownAsHtml(name, exportBody))}>打印 / PDF</button>
        <button type="button" className={css.btn} disabled={history.length === 0} onClick={undoVersion}>撤销到上一版本</button>
      </div>
      {note && <p role="status">{note}</p>}
    </div>
    <footer className={styles.editorFoot}>
      {discard ? <div className={css.row}>
        <button className={css.btn} onClick={() => setDiscard(false)}>继续编辑</button>
        <button className={css.btn} onClick={props.close}>放弃修改</button>
      </div> : <div className={css.row}>
        {wideWorkbench() && <button type="button" className={css.btn} disabled={busy || body === null}
          onClick={() => {
            if (body === null) return
            pinWorkbench({ kind: 'result', key: `result:${documentId || name}`, title: name.trim() || '编辑副本', roleId, text: body })
            props.close()
          }}>固定到右侧</button>}
        <button className={css.btn} disabled={busy} onClick={close}>关闭</button>
        <button className={css.btn} disabled={busy || saved || !body?.trim() || !name.trim()} onClick={() => void save()}>
          {busy ? '保存中…' : '另存为课件'}
        </button>
      </div>}
    </footer>
  </dialog>
}
