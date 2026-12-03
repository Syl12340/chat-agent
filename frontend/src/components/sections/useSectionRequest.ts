import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import { chatStore } from '../../store/chatStore.ts'

export type SectionProps = { roleId: string }
export type RoleDraftProps = {
  roleDrafts: Record<string, string>
  setRoleDrafts: Dispatch<SetStateAction<Record<string, string>>>
}

type Read = <T>(url: string) => Promise<T>

export function useSectionRequest(load: (read: Read, signal: AbortSignal) => Promise<void>, scope?: string) {
  const loader = useRef(load)
  loader.current = load
  const [revision, setRevision] = useState(0)
  const [msg, setMsg] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    void loader.current(url => chatStore.client.json(url, { signal }), signal).catch((error: Error) => {
      if (!signal.aborted) setMsg(error.message || '读取失败')
    })
    return () => controller.abort()
  }, [scope, revision])
  return { msg, setMsg, reload: () => setRevision(value => value + 1) }
}
