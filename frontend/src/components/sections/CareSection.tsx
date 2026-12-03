import { useState } from 'react'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface CareItem {
  id: string
  message: string
  status: string
  created_at: string
}

export function CareSection({ roleId }: SectionProps) {
  const [careItems, setCareItems] = useState<CareItem[]>([])
  const { msg } = useSectionRequest(async (read, signal) => {
    const list = await read<CareItem[]>(`/api/care?role_id=${encodeURIComponent(roleId)}`)
    if (signal.aborted) return
    setCareItems(Array.isArray(list) ? list : [])
  }, roleId)

  return (
    <>
      <div className={css.section}>
        {careItems.length === 0 ? (
          <p className={css.muted}>暂无关怀收件箱消息。</p>
        ) : (
          careItems.map(item => (
            <div key={item.id} className={css.itemCard}>
              <p style={{ margin: 0 }}>{item.message}</p>
              <span className={css.muted}>{item.status} · {new Date(item.created_at).toLocaleString('zh-CN')}</span>
            </div>
          ))
        )}
      </div>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
