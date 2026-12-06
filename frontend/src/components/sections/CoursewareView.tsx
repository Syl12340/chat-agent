import { useEffect, useState } from 'react'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface CoursewareItem {
  id: string
  name: string
  text_bytes?: number
  media_type?: string
}

interface Excerpt {
  excerpt: string
  source_ref: { start: number; end: number; start_page?: number }
}

export function CoursewareView({ roleId, initialDocument, initialOffset = 0 }: SectionProps & { initialDocument?: string | undefined; initialOffset?: number | undefined }) {
  const [courseware, setCourseware] = useState<CoursewareItem[]>([])
  const [selected, setSelected] = useState<CoursewareItem | null>(null)
  const [offsets, setOffsets] = useState([initialOffset])
  const [excerpt, setExcerpt] = useState<Excerpt | null>(null)
  const [pdfURL, setPDFURL] = useState('')
  const [original, setOriginal] = useState(false)
  const [readError, setReadError] = useState('')
  const embeddedPDF = navigator.pdfViewerEnabled === true && !/ChatAgentAndroid\//.test(navigator.userAgent)
  const offset = offsets.at(-1) || 0
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const list = await read<CoursewareItem[]>(`/api/courseware?role_id=${encodeURIComponent(roleId)}`)
    if (signal.aborted) return
    setCourseware(Array.isArray(list) ? list : [])
    if (initialDocument) setSelected(list.find(document => document.id === initialDocument) || null)
  }, roleId)

  useEffect(() => {
    if (!selected || original) return
    const controller = new AbortController()
    const query = new URLSearchParams({ role_id: roleId, offset: String(offset) })
    setExcerpt(null)
    setReadError('')
    void chatStore.client.json<Excerpt>(`/api/courseware/${encodeURIComponent(selected.id)}/source?${query}`,
      { signal: controller.signal }).then(value => {
      if (!controller.signal.aborted) setExcerpt(value)
    }).catch((error: Error) => {
      if (!controller.signal.aborted) setReadError(error.message || '无法读取课件')
    })
    return () => controller.abort()
  }, [selected, roleId, offset, original])

  useEffect(() => {
    if (selected?.media_type !== 'application/pdf' || !original) return
    const controller = new AbortController()
    const query = new URLSearchParams({ role_id: roleId })
    let objectURL = ''
    setReadError('')
    void chatStore.client.request(`/api/courseware/${encodeURIComponent(selected.id)}/file?${query}`, { signal: controller.signal })
      .then(async response => {
        if (response.headers.get('Content-Type') !== 'application/pdf') throw new Error('服务器未返回 PDF 原件')
        const blob = await response.blob()
        if (controller.signal.aborted) return
        objectURL = URL.createObjectURL(blob)
        setPDFURL(objectURL)
      }).catch((error: Error) => {
        if (!controller.signal.aborted) setReadError(error.message || '无法加载 PDF 原件')
      })
    return () => {
      controller.abort()
      if (objectURL) URL.revokeObjectURL(objectURL)
      setPDFURL('')
    }
  }, [selected, roleId, original])

  if (selected) {
    const hasNext = excerpt && excerpt.source_ref.end > offset && excerpt.source_ref.end < (selected.text_bytes || 0)
    return <section className={css.section}>
      <button type="button" className={css.sectionBack} onClick={() => {
        const id = selected.id
        setSelected(null)
        setOffsets([0])
        setOriginal(false)
        requestAnimationFrame(() => document.getElementById(`courseware-${id}`)?.focus())
      }}>← 课件</button>
      <h3>{selected.name}</h3>
      {selected.media_type === 'application/pdf' && <button className={css.btn} type="button"
        onClick={() => setOriginal(value => !value)}>{original ? '查看提取文本' : '查看 PDF 原页'}</button>}
      {readError && <p className={css.error} role="alert">{readError}</p>}
      {original && pdfURL && <>
        {embeddedPDF && <iframe className={css.coursewarePDF} title={selected.name} src={pdfURL + '#page=' + (excerpt?.source_ref.start_page || 1)} />}
        <a className={css.btn} href={pdfURL} download={selected.name}>{embeddedPDF ? '下载 PDF 原件' : '下载 PDF 原件后打开'}</a>
      </>}
      {!original && excerpt && <>
        <pre className={css.coursewareText}>{excerpt.excerpt}</pre>
        <div className={css.row}>
          <button type="button" className={css.btn} disabled={offsets.length === 1} onClick={() => setOffsets(history => history.slice(0, -1))}>上一段</button>
          <button type="button" className={css.btn} disabled={!hasNext} onClick={() => setOffsets(history => [...history, excerpt.source_ref.end])}>下一段</button>
        </div>
      </>}
      {!readError && (original ? !pdfURL : !excerpt) && <p className={css.muted} role="status">正在读取课件…</p>}
    </section>
  }

  const uploadCourseware = async (files: FileList | null) => {
    const file = files?.[0]
    if (!file) return
    try {
      if (file.size > 16 * 1024 * 1024) throw new Error('课件不能超过 16 MiB')
      const dataURL = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader()
        reader.onload = () => resolve(String(reader.result ?? ''))
        reader.onerror = () => reject(new Error('无法读取课件'))
        reader.readAsDataURL(file)
      })
      const base64 = dataURL.slice(dataURL.indexOf(',') + 1)
      await chatStore.client.json(`/api/courseware?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ name: file.name, media_type: file.type || 'application/octet-stream', data_base64: base64 }),
      })
      setMsg('课件已上传并完成提取。')
      reload()
    } catch (err) {
      setMsg((err as Error).message || '上传失败')
    }
  }

  return (
    <>
      <div className={css.section}>
        <label className={css.field}>
          <span>上传课件（PDF、Markdown、TXT、HTML、DOCX、PPTX）</span>
          <input type="file" onChange={e => void uploadCourseware(e.target.files)} />
        </label>
        {courseware.length === 0 ? (
          <p className={css.muted}>暂无已上传课件。</p>
        ) : (
          courseware.map(doc => (
            <div key={doc.id} className={css.itemCard}>
              <button id={`courseware-${doc.id}`} type="button" className={css.btn} onClick={() => setSelected(doc)}>{doc.name}</button>
              <span className={css.muted}>{Math.max(1, Math.ceil((doc.text_bytes || 0) / 1024))} KB 文本</span>
            </div>
          ))
        )}
      </div>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
