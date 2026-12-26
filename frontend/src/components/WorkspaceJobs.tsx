import { useEffect, useRef, useState } from 'react'
import { appendJobPage, inFlight, jobBoardUrl, type BoardJob, type JobBoardPage, type Job } from './jobBoard.ts'
import { ResultEditor } from './ResultEditor.tsx'
import { MenuIcon } from './MenuIcon.tsx'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import { pinWorkbench, wideWorkbench } from '../store/workbench.ts'
import type { WorkspaceFileLink } from './toolMeta.ts'
import { shellErrorText } from './shellErrors.ts'
import css from './Modals.module.css'
import jobCSS from './WorkspaceJobs.module.css'

// A text or code artifact goes straight from the job detail into the live
// ResultEditor: fetch its scoped content, then mount an already-open editor.
function EditFileButton({ file, onError }: {
  file: { name: string; download_url: string; bytes: number }
  onError: (message: string) => void
}) {
  const [text, setText] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const textLike = /\.(md|markdown|txt|json|csv|tsv|log|ya?ml|go|ts|tsx|js|jsx|html?|css|py|sh|sql)$/i.test(file.name) || file.bytes <= 200_000
  if (!textLike) return null
  if (text !== null) return <ResultEditor roleId={chatStore.getSnapshot().roleID} autoOpen
    label="在编辑器中打开" title={file.name.replace(/\.[^.]+$/, '')} text={text} />
  return <button type="button" className={css.btn} disabled={loading} onClick={() => {
    if (loading) return
    setLoading(true)
    void chatStore.client.request(file.download_url).then(async response => {
      const blob = await response.blob()
      if (blob.size > 1024 * 1024) throw new Error('编辑仅支持 1 MiB 以内的文本')
      setText(await blob.text())
    }).catch(error => {
      onError((error as Error).message || '读取产物失败')
    }).finally(() => setLoading(false))
  }}>{loading ? '读取产物…' : '在编辑器中打开'}</button>
}

interface Detail {
  status: string
  operation_id?: string
  artifacts?: number
  artifacts_pending?: number
  files?: WorkspaceFileLink[]
  device_id?: string
  output?: string
  error?: string
  exit_code?: number
  network?: string
  stdout?: string
  stderr?: string
  stdout_tail?: string
  stderr_tail?: string
  stdout_bytes?: number
  stderr_bytes?: number
  next_stdout_offset?: number
  next_stderr_offset?: number
  more?: boolean
  capture_truncated?: boolean
  detail?: string
}

const labels: Record<string, string> = {
  queued: '排队中', completed: '已完成', unavailable: '暂不可用',
  running: '运行中', cancel_requested: '正在取消', canceled: '已取消', pending: '等待中',
  interrupted: '已中断', rejected: '已拒绝',
  succeeded: '已完成', failed: '失败', timed_out: '已超时',
  outcome_unknown: '结果未知', SANDBOX_UNAVAILABLE: '执行环境不可用',
}

const networkNames: Record<string, string> = {
  none: '无网络', isolated_loopback: '仅内部回环', approved_package_https_proxy: '依赖站点代理',
  public_web_broker: '公开网页代理', approved_https_download: '已授权下载',
}

type Cursor = { out: number; err: number }
const start: Cursor = { out: 0, err: 0 }

const kinds = { workspace_shell: '工作区命令', local_job: '本地设备', web_script: '网页脚本' }

export function JobBoard() {
  const snap = useChatStore()
  const [refresh, setRefresh] = useState(0)
  const [activeOnly, setActiveOnly] = useState(false)
  const [items, setItems] = useState<BoardJob[]>([])
  const [next, setNext] = useState('')
  const [unavailable, setUnavailable] = useState(0)
  const [loaded, setLoaded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [opening, setOpening] = useState(false)
  const [error, setError] = useState('')
  const mounted = useRef(false)
  const itemCount = useRef(0)
  itemCount.current = items.length
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    async function load() {
      setLoading(true)
      try {
        const limit = Math.min(50, Math.max(20, itemCount.current))
        const page = await chatStore.client.json<JobBoardPage>(jobBoardUrl(activeOnly, '', limit), { signal })
        if (signal.aborted) return
        setItems(page.items || [])
        setNext(page.next || '')
        setUnavailable(page.unavailable || 0)
        setError('')
        setLoaded(true)
      } catch (err) {
        if (!signal.aborted) setError((err as Error).message || '无法读取作业列表')
      } finally {
        if (!signal.aborted) setLoading(false)
      }
    }
    void load()
    // Poll even when nothing is in flight so a job started later is discovered
    // without reopening this page. Hidden tabs stay quiet and refresh on focus.
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') setRefresh(i => i + 1)
    }, 10000)
    const reload = () => setRefresh(i => i + 1)
    const visible = () => { if (document.visibilityState === 'visible') reload() }
    window.addEventListener('focus', reload)
    document.addEventListener('visibilitychange', visible)
    return () => {
      controller.abort()
      clearInterval(timer)
      window.removeEventListener('focus', reload)
      document.removeEventListener('visibilitychange', visible)
    }
  }, [activeOnly, refresh])

  async function loadMore() {
    if (!next || loadingMore) return
    setLoadingMore(true)
    try {
      const page = await chatStore.client.json<JobBoardPage>(jobBoardUrl(activeOnly, next), {})
      if (!mounted.current) return
      setItems(current => appendJobPage(current, page))
      setNext(page.next || '')
      setUnavailable(page.unavailable || 0)
    } catch (err) {
      if (mounted.current) setError((err as Error).message || '无法读取更多作业')
    } finally {
      if (mounted.current) setLoadingMore(false)
    }
  }

  async function open(job: BoardJob) {
    setError('')
    setOpening(true)
    try {
      if (snap.currentSessionId !== job.session) await chatStore.selectSession(job.session)
      if (!mounted.current) return
      const now = chatStore.getSnapshot()
      if (now.currentSessionId !== job.session || now.isLoading || !now.authenticated) {
        setError('未能打开原会话，请稍后重试。')
        return
      }
      await chatStore.lookupOperationInDrawer(job.kind, job.id)
    } finally {
      if (mounted.current) setOpening(false)
    }
  }

  const titleOf = (job: BoardJob) => job.session_title || snap.sessions.find(item => item.id === job.session)?.title || '未命名对话'
  return <section className={css.section} aria-label="跨会话作业">
    <div className={jobCSS.filters}>
      <div role="group" aria-label="作业状态">
        <button type="button" aria-pressed={!activeOnly} onClick={() => setActiveOnly(false)}>全部</button>
        <button type="button" aria-pressed={activeOnly} onClick={() => setActiveOnly(true)}>进行中</button>
      </div>
      <button type="button" aria-label="刷新作业" disabled={loading} onClick={() => setRefresh(i => i + 1)}><MenuIcon name="reset" size={18} /></button>
      {wideWorkbench() && <button type="button" className={css.btn}
        onClick={() => pinWorkbench({ kind: 'jobs', key: 'jobs', title: '跨会话作业' })}>固定到右侧</button>}
    </div>
    {error && <p className={css.error} role="alert">{shellErrorText(error)}</p>}
    {unavailable > 0 && <p role="status" className={css.muted}>{unavailable} 个执行端的作业列表不完整</p>}
    {!loaded ? <p role="status">正在汇总作业…</p> : !items.length && <p className={css.muted}>
      {activeOnly ? '当前没有进行中的作业' : '当前没有可见的近期作业'}
    </p>}
    {items.map(job => <button type="button" className={jobCSS.job} key={`${job.session}/${job.kind}/${job.id}`}
      disabled={opening || snap.isLoading || snap.isSubmitting || snap.isCompacting || snap.imageBusy}
      title="在原会话打开作业" onClick={() => void open(job)}>
      <span><b>{titleOf(job)}</b><small>{kinds[job.kind]} · {job.id.slice(0, 8)}</small></span>
      <span data-live={inFlight(job.status)}>{labels[job.status] || job.status}
        <small>{job.updated && new Date(job.updated).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</small>
      </span>
      <MenuIcon name="next" size={15} />
    </button>)}
    {next && <div className={css.row}>
      <button type="button" className={css.btn} disabled={loadingMore} onClick={() => void loadMore()}>
        {loadingMore ? '正在加载…' : '加载更多作业'}
      </button>
    </div>}
  </section>
}

export function WorkspaceJobDetail({ session, kind, id, onChange }: {
  session: string; kind: Job['kind']; id: string; onChange?: () => void
}) {
  // Older gateways only offer the local_job_status read alias (GET) for local jobs.
  const [legacyKind, setLegacyKind] = useState(false)
  const effectiveKind = kind === 'local_job' && legacyKind ? 'local_job_status' : kind
  const url = `/api/sessions/${encodeURIComponent(session)}/operations/${effectiveKind}/${encodeURIComponent(id)}`
  const [pages, setPages] = useState<Cursor[]>([start])
  const cursor = pages[pages.length - 1] || start
  const selectedURL = pages.length === 1 ? url : `${url}?stdout_offset=${cursor.out}&stderr_offset=${cursor.err}`
  const [detail, setDetail] = useState<Detail | null>(null)
  const [refresh, setRefresh] = useState(0)
  const [canceling, setCanceling] = useState(false)
  const [notice, setNotice] = useState('')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    if (canceling) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const next = await chatStore.client.json<Detail>(selectedURL, { signal: controller.signal })
        if (controller.signal.aborted) return
        if (!next || typeof next.status !== 'string' || (next.operation_id && next.operation_id !== id)) {
          // Not a job view: an old gateway answers the canonical kind with []/404.
          if (kind === 'local_job' && !legacyKind) { setLegacyKind(true); return }
          setDetail({ status: 'unavailable', detail: '无法读取此作业的回执' })
          return
        }
        setDetail(next)
        if (inFlight(next.status)) timer = setTimeout(poll, 2000)
      } catch {
        if (controller.signal.aborted) return
        if (kind === 'local_job' && !legacyKind) { setLegacyKind(true); return }
        setDetail({ status: 'unavailable', detail: '无法读取此作业的回执' })
      }
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [selectedURL, refresh, canceling, legacyKind, kind, id])

  async function cancel() {
    if (canceling) return
    setCanceling(true)
    setNotice('')
    try {
      const next = await chatStore.client.json<Detail>(`${url}/cancel`, { method: 'POST' })
      if (next.status === 'outcome_unknown') setNotice('取消尚未确认，请核对原作业。')
      setDetail(previous => previous ? { ...previous, status: next.status } : next)
      onChange?.()
    } catch {
      setNotice('取消请求未确认，请刷新查询原作业。')
    } finally {
      setCanceling(false)
    }
  }

  function browse(next: Cursor[]) {
    setCopied(false)
    setPages(next)
    setDetail(null)
  }

  if (!detail) return <p role="status">正在读取作业…</p>
  const next = { out: detail.next_stdout_offset ?? 0, err: detail.next_stderr_offset ?? 0 }
  const hasNext = kind === 'workspace_shell' && detail.more && (next.out > cursor.out || next.err > cursor.err)
  const output = [detail.output, detail.stdout, detail.stderr].filter(Boolean).join('\n')
  const tail = detail.capture_truncated && [detail.stdout_tail, detail.stderr_tail].filter(Boolean).join('\n')
  const local = kind === 'local_job'
  const files = local && Array.isArray(detail.files) ? detail.files.filter(f =>
    f && typeof f.name === 'string' && f.name && typeof f.sha256 === 'string' && /^[a-f0-9]{64}$/.test(f.sha256) &&
    Number.isSafeInteger(f.bytes) && f.bytes >= 0 && f.download_url === `/api/local-agent/artifacts/${encodeURIComponent(id)}/${f.sha256}`
  ) : []
  const missing = local && Math.max(detail.artifacts || 0, detail.files?.length || 0) > files.length
  return <section className={jobCSS.detail} aria-label="作业详情">
    <div className={css.row}>
      <strong role="status">{labels[detail.status] || detail.status}</strong>
      <button type="button" className={css.btn} disabled={canceling} onClick={() => { setNotice(''); setRefresh(i => i + 1) }}>刷新</button>
      {['running', 'queued'].includes(detail.status) && <button type="button" className={css.btn} disabled={canceling}
        onClick={() => void cancel()}>{canceling ? '正在取消…' : '取消此作业'}</button>}
    </div>
    {(notice || detail.detail || detail.error) && <div role="status">{notice || shellErrorText(detail.detail) || shellErrorText(detail.error)}</div>}
    {files.map((file, i) => <div key={file.sha256 + ':' + i} className={css.row}>
      <button type="button" className={jobCSS.file}
        onClick={() => {
          if (chatStore.getSnapshot().currentSessionId === session) {
            void chatStore.openArtifact({ name: file.name, download: file.download_url })
          }
        }}>
        <span><b>{file.name}</b><small>{file.bytes.toLocaleString()} 字节</small></span>
        <span>打开</span>
      </button>
      <EditFileButton file={file} onError={setNotice} />
    </div>)}
    {missing && <div role="status">部分文件暂时无法取回，请刷新原作业。</div>}
    {local && (detail.artifacts_pending || 0) > 0 && <div role="status">
      {detail.artifacts_pending} 个附件待补交：命令已经结束，恢复原文件后只补传附件，不会重跑命令。
    </div>}
    <div className={jobCSS.meta}>{[detail.device_id, `作业 ${id}`,
      detail.exit_code !== undefined ? '退出码 ' + detail.exit_code : '', detail.network ? networkNames[detail.network] || detail.network : '',
    ].filter(Boolean).join(' · ')}</div>
    {detail.status === 'outcome_unknown' && <div>尚未收到最终回执，请核对原作业后再决定是否重试。</div>}
    {kind === 'workspace_shell' && detail.stdout_bytes !== undefined && <div className={jobCSS.meta}>
      标准输出 {detail.stdout_bytes.toLocaleString()} B · 错误输出 {(detail.stderr_bytes || 0).toLocaleString()} B
    </div>}
    {detail.capture_truncated && <div className={jobCSS.meta}>{tail ? '超出保留上限，部分内容已省略。' : '部分输出已过期或超出保留上限。'}</div>}
    {output && <pre key={selectedURL}>{output}</pre>}
    {(hasNext || pages.length > 1 || output) && <div className={css.row}>
      {pages.length > 1 && <button className={css.btn} type="button" disabled={canceling} onClick={() => browse(pages.slice(0, -1))}>上一页</button>}
      {(hasNext || pages.length > 1) && <span>第 {pages.length} 页</span>}
      {hasNext && <button className={css.btn} type="button" disabled={canceling} onClick={() => browse([...pages, next])}>下一页</button>}
      {output && navigator.clipboard && <button type="button" className={css.btn}
        onClick={() => void navigator.clipboard.writeText(output).then(() => setCopied(true), () => setNotice('请长按选中输出后复制'))}>{copied ? '已复制' : '复制本页'}</button>}
    </div>}
    {output && !inFlight(detail.status) && <ResultEditor roleId={chatStore.getSnapshot().roleID}
      label="在编辑器中打开" title={`作业-${id.slice(0, 8)}-第${pages.length}页`} text={output} />}
    {tail && <details><summary>查看输出末尾</summary><pre>{tail}</pre></details>}
  </section>
}

export function WorkspaceJobs({ session, desktop }: { session: string; desktop: boolean }) {
  const url = `/api/sessions/${encodeURIComponent(session)}/operations`
  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [selected, setSelected] = useState<Job | null>(null)
  const [message, setMessage] = useState('')
  const [refresh, setRefresh] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const result = await chatStore.client.json<Job[] | null>(url, { signal: controller.signal })
        if (!controller.signal.aborted) {
          setJobs(result || [])
          setMessage('')
        }
      } catch {
        if (!controller.signal.aborted) setMessage('暂时无法读取工作区作业')
      }
      if (!controller.signal.aborted) timer = setTimeout(poll, 5000)
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [url, refresh])

  return <>
    <h3>工作区作业</h3>
    {message && <p className={css.hint} role="status">{message}</p>}
    {jobs?.length === 0 && <p className={css.hint}>当前会话没有近期作业</p>}
    {jobs?.map(job => !job.id ? <p className={css.hint} key={job.kind}>工作区执行端暂时不可用</p> : <div key={`${job.kind}/${job.id}`} className={css.row}>
      <button type="button" className={css.btn} aria-pressed={selected?.kind === job.kind && selected.id === job.id} onClick={() => setSelected(job)}>{job.kind === 'local_job' ? '本地设备' : job.kind === 'web_script' ? '网页脚本' : desktop ? '桌面命令' : '服务器命令'} · {job.id.slice(0, 8)}</button>
      <span>{labels[job.status] || job.status}</span>
    </div>)}
    {selected && <WorkspaceJobDetail key={`${session}/${selected.kind}/${selected.id}`} session={session}
      id={selected.id} kind={selected.kind} onChange={() => setRefresh(i => i + 1)} />}
  </>
}
