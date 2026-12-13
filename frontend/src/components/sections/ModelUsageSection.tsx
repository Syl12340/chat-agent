import { useState } from 'react'
import { useSectionRequest } from './useSectionRequest.ts'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'

interface Measurement {
  model: string
  calls: number
  ttft_ms: number
  decode_ms: number
  usage: { input_tokens: number; output_tokens: number; cache_read_tokens?: number; cache_write_tokens?: number }
}

export function ModelUsageSection() {
  const [days, setDays] = useState('7')
  const [rows, setRows] = useState<Measurement[] | null>(null)
  const [skipped, setSkipped] = useState(0)
  const { msg, setMsg } = useSectionRequest(async (_read, signal) => {
    const response = await chatStore.client.request(`/api/models/usage?days=${days}`, { signal })
    const data: Measurement[] = await response.json()
    if (!signal.aborted) {
      setMsg('')
      setRows(data)
      setSkipped(Number(response.headers.get('X-Chat-Agent-Usage-Skipped')) || 0)
    }
  }, days)
  const number = (value: number) => value.toLocaleString('zh-CN')
  return <div className={css.section}>
    <label className={css.field}>
      <span>统计范围</span>
      <select value={days} onChange={event => { setRows(null); setSkipped(0); setMsg(''); setDays(event.target.value) }}>
        <option value="1">最近 24 小时</option>
        <option value="7">最近 7 天</option>
      </select>
    </label>
    {msg && <p role="alert" className={css.error}>{msg}</p>}
    {skipped > 0 && <p role="status" className={css.muted}>有 {skipped} 个会话的用量暂时不可读。下方只统计可读取的记录。</p>}
    {!msg && !rows && <p className={css.muted}>正在读取用量…</p>}
    {rows?.length === 0 && <p className={css.muted}>这段时间没有已记录的对话模型用量。</p>}
    {rows?.map(row => <section key={row.model} className={css.itemCard}>
      <h3>{row.model}</h3>
      <dl className={css.kvGrid}>
        <dt>模型调用</dt><dd>{number(row.calls)} 次</dd>
        <dt>非缓存输入</dt><dd>{number(row.usage.input_tokens)} tokens</dd>
        <dt>缓存读写</dt><dd>{number(row.usage.cache_read_tokens || 0)} / {number(row.usage.cache_write_tokens || 0)} tokens</dd>
        <dt>输出</dt><dd>{number(row.usage.output_tokens)} tokens</dd>
        <dt>首字等待合计</dt><dd>{(row.ttft_ms / 1000).toFixed(2)} 秒</dd>
        <dt>生成耗时合计</dt><dd>{(row.decode_ms / 1000).toFixed(2)} 秒</dd>
      </dl>
    </section>)}
  </div>
}
