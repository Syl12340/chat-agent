import { useEffect, useState } from 'react'
import { useModalFocus } from '../hooks/useModalFocus.ts'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

export interface LibraryMatch {
  kind: 'session' | 'memory' | 'courseware'
  id: string
  role_id: string
  title: string
  excerpt?: string
  anchor?: string
  offset?: number
}

export function CommandPalette({open, onClose, onSettings, onResult}: {
  open:boolean;onClose:()=>void;onSettings:()=>void;onResult:(result: LibraryMatch)=>void
}) {
  const snap = useChatStore()
  const [query,setQuery] = useState('')
  const [results, setResults] = useState<LibraryMatch[]>([])
  const [searchState, setSearchState] = useState('')
  const ref = useModalFocus(open,onClose)
  useEffect(() => {
    setResults([])
    setSearchState('')
    if (!open || !snap.authenticated || !query.trim()) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      setSearchState('正在搜索…')
      const params = new URLSearchParams({ q: query.trim() })
      void chatStore.client.json<LibraryMatch[]>(`/api/library/search?${params}`, { signal: controller.signal }).then(items => {
        if (controller.signal.aborted) return
        setResults(items)
        setSearchState(items.length ? '' : '历史消息、记忆和课件里没有匹配项')
      }).catch((error: Error) => {
        if (!controller.signal.aborted) setSearchState(error.message || '暂时无法搜索')
      })
    }, 250)
    return () => { clearTimeout(timer); controller.abort() }
  }, [open, query, snap.authenticated])
  if (!open) return null
  const q = query.trim().toLocaleLowerCase()
  return <div ref={ref} tabIndex={-1} className={css.backdrop} role="dialog" aria-modal="true" aria-label="快捷跳转"
    onClick={e=>{if(e.target===e.currentTarget)onClose()}}
    onKeyDown={e=>{
      if(!['ArrowDown','ArrowUp'].includes(e.key))return
      const items=Array.from(e.currentTarget.querySelectorAll<HTMLElement>('input,button:not(:disabled)'))
      const i=items.indexOf(document.activeElement as HTMLElement)
      e.preventDefault();items[(i+(e.key==='ArrowDown'?1:-1)+items.length)%items.length]?.focus()
    }}>
    <div className={css.modal}>
      <header className={css.modalHeader}><input aria-label="全局搜索" placeholder="搜索会话、记忆和课件…" value={query} onChange={e=>setQuery(e.target.value)}/><button type="button" className={css.closeBtn} onClick={onClose} aria-label="关闭快捷跳转">×</button></header>
      <div className={css.modalBody}>
        <button type="button" className={css.btn} onClick={()=>{onClose();onSettings()}}>打开设置</button>
        {snap.sessions.filter(s=>!s.unavailable && (s.title||'新会话').toLocaleLowerCase().includes(q)).slice(0,20).map(s=><button key={s.id} type="button" className={css.btn} disabled={snap.isStreaming || snap.isSubmitting} onClick={()=>{onClose();void chatStore.selectSession(s.id)}}>{s.title||'新会话'}</button>)}
        {searchState && <p className={css.muted} role="status">{searchState}</p>}
        {results.map(result => <button key={`${result.kind}:${result.id}`} className={css.searchResult} type="button"
          disabled={result.kind === 'session' && (snap.isStreaming || snap.isSubmitting)}
          onClick={() => { onClose(); onResult(result) }}>
          <strong>{result.title}</strong>
          {result.excerpt && <span>{result.excerpt}</span>}
        </button>)}
        {snap.modelState.models.filter(m=>m.label.toLocaleLowerCase().includes(q)).map(m=><button key={m.id} type="button" className={css.btn} onClick={()=>{chatStore.selectModelThinking(m.id,m.thinking.includes(snap.modelState.thinking)?snap.modelState.thinking:m.thinking[0]||'off');onClose()}}>模型 · {m.label}</button>)}
      </div>
    </div>
  </div>
}
