import { useEffect, useState } from 'react'
import { chatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

interface Job {
  id: string
  kind: 'workspace_shell' | 'web_script'
  status: string
}

interface Detail {
  status: string
  stdout?: string
  stderr?: string
  detail?: string
}

const labels: Record<string, string> = {
  running: '运行中', cancel_requested: '正在取消', canceled: '已取消',
  succeeded: '已完成', failed: '失败', timed_out: '已超时',
  outcome_unknown: '结果未知', SANDBOX_UNAVAILABLE: '执行环境不可用',
}

export function WorkspaceJobs({ session }: { session: string }) {
  const url = `/api/sessions/${encodeURIComponent(session)}/operations`
  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [selected, setSelected] = useState<Job | null>(null)
  const [detail, setDetail] = useState<Detail | null>(null)
  const [message, setMessage] = useState('')
  const [canceling, setCanceling] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const selectedURL = selected ? `${url}/${selected.kind}/${encodeURIComponent(selected.id)}` : ''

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

  useEffect(() => {
    if (!selectedURL) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const next = await chatStore.client.json<Detail>(selectedURL, { signal: controller.signal })
        if (controller.signal.aborted) return
        setDetail(next)
        if (next.status === 'running' || next.status === 'cancel_requested') timer = setTimeout(poll, 2000)
      } catch {
        if (!controller.signal.aborted) setDetail({ status: 'unavailable', detail: '无法读取此作业的回执' })
      }
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [selectedURL, refresh])

  async function cancel() {
    setCanceling(true)
    try {
      const next = await chatStore.client.json<Detail>(`${selectedURL}/cancel`, { method: 'POST' })
      setDetail(next)
      setRefresh(value => value + 1)
    } catch {
      setDetail({ status: 'unavailable', detail: '取消请求未确认，请刷新查询原作业' })
    } finally {
      setCanceling(false)
    }
  }

  return <>
    <h3>工作区作业</h3>
    {message && <p className={css.hint} role="status">{message}</p>}
    {jobs?.length === 0 && <p className={css.hint}>当前会话没有近期作业</p>}
    {jobs?.map(job => <div key={`${job.kind}/${job.id}`} className={css.row}>
      <button type="button" className={css.btn} disabled={canceling} onClick={() => {
        setDetail(null)
        setSelected(job)
        setRefresh(value => value + 1)
      }}>{job.kind === 'workspace_shell' ? '服务器命令' : '网页脚本'} · {job.id.slice(0, 8)}</button>
      <span>{labels[job.status] || job.status}</span>
    </div>)}
    {selected && detail && <div>
      <p role="status">{labels[detail.status] || detail.status} {detail.detail}</p>
      {detail.status === 'running' && <button type="button" className={css.btn} disabled={canceling} onClick={() => void cancel()}>取消此作业</button>}
      {(detail.stdout || detail.stderr) && <pre style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', maxHeight: '16rem', overflow: 'auto' }}>{[detail.stdout, detail.stderr].filter(Boolean).join('\n')}</pre>}
    </div>}
  </>
}
