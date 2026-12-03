import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface RoleProposalItem {
  id: string
  file: string
  content: string
  reason: string
  status: string
  revision: number
  created_at: string
}

export function RoleProposalsSection({ roleId }: SectionProps) {
  const [proposals, setProposals] = useState<RoleProposalItem[]>([])
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const list = await read<RoleProposalItem[]>(`/api/roles/${encodeURIComponent(roleId)}/proposals`)
    if (signal.aborted) return
    setProposals(Array.isArray(list) ? list : [])
  }, roleId)

  const reviewProposal = async (item: RoleProposalItem, action: 'approve' | 'reject') => {
    try {
      await chatStore.client.json(
        `/api/roles/${encodeURIComponent(roleId)}/proposals/${encodeURIComponent(item.id)}`,
        {
          method: 'PATCH',
          body: JSON.stringify({ action, revision: item.revision }),
        },
      )
      setMsg(action === 'approve' ? '提案已应用到角色设定。' : '已拒绝该设定提案。')
      reload()
    } catch (err) {
      setMsg((err as Error).message || '处理提案失败')
    }
  }

  return (
    <>
      <div className={css.section}>
        {proposals.length === 0 ? (
          <p className={css.muted}>暂无待审核的角色设定修改提案。</p>
        ) : (
          proposals.map(item => (
            <div key={item.id} className={css.itemCard}>
              <div className={css.row}>
                <strong>{item.file}</strong>
                <span className={css.muted}>{item.status}</span>
              </div>
              {item.reason && <p className={css.muted}>{item.reason}</p>}
              <pre className={css.codeBox}>{item.content}</pre>
              {item.status === 'pending' && (
                <div className={css.row}>
                  <button type="button" className={clsx(css.btn, css.btnPrimary)} onClick={() => void reviewProposal(item, 'approve')}>批准应用</button>
                  <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void reviewProposal(item, 'reject')}>拒绝</button>
                </div>
              )}
            </div>
          ))
        )}
      </div>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
