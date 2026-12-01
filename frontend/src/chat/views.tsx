import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'

// React owns the frame and chrome. Existing Markdown/GenUI, attachments and
// authorization controllers exclusively own the empty adapter slots below.
// A refresh changes props, never remounts these slots or their focused children.
type TurnProps = { role: string; label: string; processLabel: string; expanded: boolean; hasProcess: boolean; onToggle: () => void; info?: string; infoTitle?: string; sourceCount?: number; onSources?: () => void; onCare?: (() => void) | undefined }
type TurnSlots = { flow: HTMLDivElement; status: HTMLDivElement; attachments: HTMLDivElement; actions: HTMLDivElement; artifacts: HTMLDivElement }
export function mountTurn(host: HTMLElement, initial: TurnProps) {
  const root = createRoot(host)
  const slots = {} as TurnSlots
  const refs = Object.fromEntries(['flow','status','attachments','actions','artifacts'].map(key => [key, (node: HTMLDivElement | null) => { if (node) slots[key as keyof TurnSlots] = node }]))
  function Frame(p: TurnProps) {
    return <><div className="message-avatar" aria-hidden="true">P</div><div className="message-content">
      <span className="message-role">{p.label}</span>
      {p.hasProcess && <button type="button" className="turn-process-toggle" aria-expanded={p.expanded} onClick={p.onToggle}>{p.processLabel}</button>}
      <div className="message-flow message-body" ref={refs.flow}/>
      <div className="message-attachments" ref={refs.attachments}/>
      <div className="message-status" ref={refs.status}/>
      <div className="message-artifacts" ref={refs.artifacts}/>
      <div className="message-actions" hidden={p.role !== 'assistant'}>
        <div className="turn-action-slot" ref={refs.actions}/>
        {!!p.sourceCount && <button type="button" className="turn-sources" onClick={p.onSources}>来源 {p.sourceCount}</button>}
        {p.onCare && <button type="button" className="turn-sources" onClick={p.onCare}>为什么发来</button>}
        {!!p.info && <details className="turn-details"><summary>详情</summary><p title={p.infoTitle}>{p.info}</p></details>}
      </div>
    </div></>
  }
  let last = initial
  const update = (props: TurnProps) => { last = props; flushSync(() => root.render(<Frame {...props}/>)) }
  update(initial)
  return { ...slots, update: (patch: Partial<TurnProps>) => update({...last,...patch}), destroy: () => root.unmount() }
}

type ToolProps = { title: string; state: string; context: string; args: string; output: string; hideOutput: boolean }
type ToolSlots = { heading: HTMLSpanElement; presentation: HTMLDivElement; resultsHost: HTMLDivElement; jobHost: HTMLDivElement; output: HTMLPreElement }
export function mountTool(host: HTMLElement) {
  const root = createRoot(host)
  const slots = {} as ToolSlots
  const refs = Object.fromEntries(['heading','presentation','resultsHost','jobHost','output'].map(key => [key, (node: HTMLElement | null) => { if (node) (slots as unknown as Record<string, HTMLElement>)[key] = node }]))
  function Tool(p: ToolProps) {
    return <><summary><span className="tool-title" ref={refs.heading}>{p.title}</span><span className="tool-state" hidden={!p.state}>{p.state}</span><span className="tool-chevron" aria-hidden="true"/></summary>
      <div className="tool-body"><p className="tool-context">{p.context}</p>
        <div className="tool-args" hidden={!p.args}><span className="tool-args-label">参数</span><code>{p.args}</code></div>
        <div className="tool-presentation" ref={refs.presentation}/>
        <pre className="tool-output" ref={refs.output} hidden={p.hideOutput}>{p.output}</pre>
        <div className="tool-result-host" ref={refs.resultsHost}/><div className="tool-job-host" ref={refs.jobHost}/>
      </div></>
  }
  const update = (props: ToolProps) => flushSync(() => root.render(<Tool {...props}/>))
  update({title:'工具',state:'',context:'',args:'',output:'',hideOutput:true})
  return {...slots, update, destroy: () => root.unmount()}
}

export function mountReasoning(host: HTMLElement) {
  const root = createRoot(host)
  const update = (props: {title: string; hint: string; text: string}) => flushSync(() => root.render(<>
    <summary title={props.hint}><span className="reasoning-label">{props.title}</span></summary>
    <div className="reasoning-body">{props.text}</div>
  </>))
  return {update, destroy: () => root.unmount()}
}
