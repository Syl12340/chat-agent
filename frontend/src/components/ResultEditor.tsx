import { useEffect, useRef, useState } from 'react'
import { chatStore } from '../store/chatStore.ts'
import { useEditTransaction } from '../store/editing.ts'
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

type Props = { title: string; roleId: string; label: string } & (
  { text: string } | { documentId: string; onSaved: () => void }
)

// Keep unsaved command output in memory. A copy only enters role search on explicit save.
export function ResultEditor(props: Props) {
  const [open, setOpen] = useState(false)
  return <>
    <button type="button" className={css.btn} onClick={() => setOpen(true)}>{props.label}</button>
    {open && <Editor {...props} close={() => setOpen(false)} />}
  </>
}

function Editor(props: Props & { close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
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
  // Dirty, saving and a failed save all keep reloads (including a new service
  // worker taking over another tab) from throwing this copy away.
  useEditTransaction(dirty || busy)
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
          <textarea value={body} disabled={busy} onChange={event => { setBody(event.target.value); change() }} />
        </label>}
      <p className={css.muted}>「{roleName}」可检索另存的课件。请先移除敏感信息。原件保留。</p>
      {note && <p role="status">{note}</p>}
    </div>
    <footer className={styles.editorFoot}>
      {discard ? <div className={css.row}>
        <button className={css.btn} onClick={() => setDiscard(false)}>继续编辑</button>
        <button className={css.btn} onClick={props.close}>放弃修改</button>
      </div> : <div className={css.row}>
        <button className={css.btn} disabled={busy} onClick={close}>关闭</button>
        <button className={css.btn} disabled={busy || saved || !body?.trim() || !name.trim()} onClick={() => void save()}>
          {busy ? '保存中…' : '另存为课件'}
        </button>
      </div>}
    </footer>
  </dialog>
}
