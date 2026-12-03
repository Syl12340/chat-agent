import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps, type RoleDraftProps } from './useSectionRequest.ts'

export function RoleDetailDrilldown({ roleId, roleDrafts, setRoleDrafts }: SectionProps & RoleDraftProps) {
  const [roleDoc, setRoleDoc] = useState<{ identity: string; rules: string; profile: string } | null>(null)
  const [roleFile, setRoleFile] = useState<'IDENTITY.md' | 'RULES.md' | 'PROFILE.md'>('IDENTITY.md')
  const [savingRole, setSavingRole] = useState(false)
  const draftKey = `${roleId}:${roleFile}`
  const roleText = roleDrafts[draftKey] ?? (roleFile === 'IDENTITY.md' ? roleDoc?.identity : roleFile === 'RULES.md' ? roleDoc?.rules : roleDoc?.profile) ?? ''
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const doc = await read<{ identity: string; rules: string; profile: string }>(
      `/api/roles/${encodeURIComponent(roleId)}`,
    )
    if (signal.aborted) return
    setRoleDoc(doc)
  }, roleId)

  const saveRoleDoc = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!roleDoc || savingRole) return
    setSavingRole(true)
    try {
      const updated = await chatStore.client.json<{ identity: string; rules: string; profile: string }>(
        `/api/roles/${encodeURIComponent(roleId)}`,
        {
          method: 'PATCH',
          body: JSON.stringify({ file: roleFile, content: roleText }),
        },
      )
      setRoleDoc(updated)
      setRoleDrafts(current => {
        if (current[draftKey] !== roleText) return current
        const next = { ...current }
        delete next[draftKey]
        return next
      })
      reload()
      setMsg('角色文档已保存，新请求将使用更新后的设定。')
    } catch (err) {
      setMsg((err as Error).message || '保存失败')
    } finally {
      setSavingRole(false)
    }
  }

  return (
    <>
      <form onSubmit={e => void saveRoleDoc(e)} className={css.section}>
        <label className={css.field}>
          <span>编辑文档</span>
          <select
            value={roleFile}
            onChange={e => setRoleFile(e.target.value as typeof roleFile)}
          >
            <option value="IDENTITY.md">人格 · IDENTITY.md</option>
            <option value="RULES.md">规则 · RULES.md</option>
            <option value="PROFILE.md">风格 · PROFILE.md</option>
          </select>
        </label>
        <label className={css.field}>
          <span>文档内容</span>
          <textarea rows={9} value={roleText} disabled={!roleDoc} onChange={e => {
            const value = e.target.value
            setRoleDrafts(current => ({ ...current, [draftKey]: value }))
          }} />
        </label>
        <button type="submit" disabled={!roleDoc || savingRole} className={clsx(css.btn, css.btnPrimary)}>保存当前文档</button>
        {roleDrafts[draftKey] !== undefined && <p data-unsaved="true" className={css.hint} role="status">有未保存的修改，切换页面会保留草稿；关闭设置前请保存。</p>}
      </form>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
