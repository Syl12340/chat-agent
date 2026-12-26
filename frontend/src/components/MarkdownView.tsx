import { memo, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import css from './MarkdownView.module.css'

interface KatexModule {
  render: (
    tex: string,
    element: HTMLElement,
    options: Record<string, unknown>,
  ) => void
}

let katexLoader: Promise<KatexModule> | null = null
function loadKatex(): Promise<KatexModule> {
  if (!katexLoader) {
    const url: string = '/vendor/katex/katex.mjs'
    katexLoader = (import(url) as Promise<{ default?: KatexModule } & KatexModule>).then(
      mod => (mod.default || mod) as KatexModule,
    )
  }
  return katexLoader
}

const encoder = new TextEncoder()

interface MathBudget {
  count: number
  bytes: number
}

function escaped(text: string, index: number): boolean {
  let n = 0
  let i = index
  while (i > 0 && text[--i] === '\\') n++
  return n % 2 === 1
}

function findClosing(text: string, marker: string, start: number): number {
  for (let i = start; i < text.length; i++) {
    if (text.startsWith(marker, i) && !escaped(text, i)) return i
  }
  return -1
}

function tableCells(line: string): string[] {
  let value = line.trim()
  if (value.startsWith('|')) value = value.slice(1)
  if (value.endsWith('|') && !escaped(value, value.length - 1)) value = value.slice(0, -1)
  const cells: string[] = []
  let start = 0
  let inCode = false
  for (let i = 0; i < value.length; i++) {
    if (value[i] === '`' && !escaped(value, i)) inCode = !inCode
    if (value[i] === '|' && !inCode && !escaped(value, i)) {
      cells.push(value.slice(start, i).trim())
      start = i + 1
    }
  }
  cells.push(value.slice(start).trim())
  return cells
}

const fenceStart = (line: string) => /^( {0,3})(`{3,}|~{3,})([^\n]*)$/.exec(line)
const listStart = (line: string) => /^( *)([-+*]|\d{1,9}[.)])\s+(.+)$/.exec(line)
const isRule = (line: string) => /^(?: {0,3})(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:_\s*){3,})$/.test(line)

function MathNode({
  source,
  display,
  allowed,
  onCopy,
}: {
  source: string
  display: boolean
  allowed: boolean
  onCopy?: ((text: string) => void) | undefined
}) {
  const hostRef = useRef<HTMLSpanElement>(null)
  const [error, setError] = useState<string>(allowed ? '' : '公式超过展示限制')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    if (!allowed) {
      setError('公式超过展示限制')
      return
    }
    if (typeof window === 'undefined' || typeof (window as unknown as { MathMLElement?: unknown }).MathMLElement === 'undefined') {
      setError('当前浏览器不支持数学排版')
      return
    }
    let cancelled = false
    loadKatex()
      .then(katex => {
        if (cancelled || !hostRef.current) return
        try {
          const staging = document.createElement('span')
          katex.render(source, staging, {
            displayMode: display,
            output: 'mathml',
            trust: false,
            throwOnError: true,
            strict: 'error',
            maxExpand: 100,
            maxSize: 20,
            macros: {},
            globalGroup: false,
          })
          const math = staging.querySelector('math')
          if (!math) throw new Error('MathML unavailable')
          for (const node of [math, ...math.querySelectorAll('*')]) {
            for (const attr of [...node.attributes]) {
              if (/^(?:style|href|src|on.*)$/i.test(attr.name)) node.removeAttribute(attr.name)
            }
          }
          math.setAttribute('display', display ? 'block' : 'inline')
          hostRef.current.replaceChildren(math)
          setError('')
        } catch {
          setError('公式暂时无法排版')
        }
      })
      .catch(() => {
        if (!cancelled) setError('公式渲染资源不可用')
      })
    return () => {
      cancelled = true
    }
  }, [source, display, allowed])

  const content = error ? (
    <span className={css.mathFallback} title={`${error}，已保留源码`}>
      <code>{source}</code>
    </span>
  ) : (
    <span ref={hostRef} aria-label={source} />
  )

  if (!display) {
    return <span className={css.mathInline}>{content}</span>
  }

  return (
    <figure className={css.mathBlock}>
      {content}
      <figcaption className={css.mathCaption}>
        <span>{error ? `${error} · 原始公式` : '公式'}</span>
        <button
          type="button"
          className={css.codeBtn}
          onClick={() => {
            onCopy?.(source)
            setCopied(true)
            setTimeout(() => setCopied(false), 1500)
          }}
        >
          {copied ? '已复制' : '复制公式'}
        </button>
      </figcaption>
    </figure>
  )
}

function JsonBranch({ data, label, level }: { data: unknown; label: string; level: number }) {
  if (data && typeof data === 'object') {
    const entries = Object.entries(data as Record<string, unknown>)
    return (
      <details className={css.jsonBranch} open={level === 0}>
        <summary>
          <span className={css.jsonKey}>{label}</span>
          {`${Array.isArray(data) ? ' […]' : ' {…}'} · ${entries.length}`}
        </summary>
        {entries.map(([k, v]) => (
          <JsonBranch key={k} data={v} label={k} level={level + 1} />
        ))}
      </details>
    )
  }
  return (
    <div className={css.jsonLeaf}>
      <span className={css.jsonKey}>{label}: </span>
      <span>{JSON.stringify(data)}</span>
    </div>
  )
}

interface ChatUIDef {
  schema_version: number
  id: string
  type: string
  props: Record<string, unknown>
}

import { InteractiveChart } from './InteractiveCharts.tsx'

const CHAT_UI_NAMES: Record<string, string> = {
  'quiz.single_choice': '单选练习',
  'quiz.fill_blank': '简短填空',
  'table.data': '数据表',
  'chart.bar': '柱状图',
  'chart.line': '折线图',
  'diagram.flow': '流程与关系',
  'diagram.vector': '向量图',
}

function parseChatUIDef(source: string): ChatUIDef | null {
  if (encoder.encode(source).length > 32768) return null
  try {
    const val = JSON.parse(source, (key, item) => {
      if (key === '__proto__' || key === 'prototype' || key === 'constructor') {
        throw new Error('unsafe')
      }
      return item
    }) as Partial<ChatUIDef> | null
    if (
      !val ||
      typeof val !== 'object' ||
      val.schema_version !== 1 ||
      typeof val.id !== 'string' ||
      typeof val.type !== 'string' ||
      !val.props ||
      typeof val.props !== 'object' ||
      !Object.prototype.hasOwnProperty.call(CHAT_UI_NAMES, val.type)
    ) {
      return null
    }
    return val as ChatUIDef
  } catch {
    return null
  }
}

function ChatUIBlockView({
  def,
  rawSource,
  onCopy,
  onFillDraft,
  onGrade,
  onSubmit,
}: {
  def: ChatUIDef
  rawSource: string
  onCopy?: ((text: string) => void) | undefined
  onFillDraft?: ((text: string) => void) | undefined
  onGrade?: ((choice: string) => Promise<string>) | undefined
  onSubmit?: ((payload: Record<string, unknown>) => Promise<boolean>) | undefined
}) {
  const [choice, setChoice] = useState('')
  const radioGroup = useId()
  const [fields, setFields] = useState<Record<string, string>>({})
  const [copied, setCopied] = useState(false)
  const [grade, setGrade] = useState('')
  const [grading, setGrading] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  // One attempt is one submitted option. Changing the choice invalidates the
  // answer already shown and any response still on its way.
  const attempt = useRef(0)
  const props = def.props
  const title = (typeof props.title === 'string' && props.title) || CHAT_UI_NAMES[def.type] || '互动内容'

  if (def.type === 'quiz.single_choice') {
    const question = typeof props.question === 'string' ? props.question : ''
    const options = Array.isArray(props.options)
      ? (props.options as Array<{ id?: string; label?: string }>).filter(o => o && typeof o.id === 'string' && typeof o.label === 'string')
      : []
    const selectedLabel = options.find(o => o.id === choice)?.label || ''
    return (
      <section className={css.chatUiCard}>
        <div className={css.chatUiHeader}>
          <span className={css.chatUiTitle}>{title}</span>
          <span className={css.chatUiBadge}>单选</span>
        </div>
        {question && <p className={css.chatUiQuestion}>{question}</p>}
        <div className={css.chatUiOptions}>
          {options.map(opt => (
            <label
              key={opt.id}
              className={`${css.chatUiOption}${choice === opt.id ? ` ${css.chatUiOptionSelected}` : ''}`}
            >
              <input
                type="radio"
                name={radioGroup}
                checked={choice === opt.id}
                disabled={grading}
                onChange={() => {
                  attempt.current += 1
                  setChoice(opt.id || '')
                  setGrade('')
                  setGrading(false)
                }}
              />
              <span>{opt.label}</span>
            </label>
          ))}
        </div>
        {onGrade && <div className={css.chatUiActions}>
          <button type="button" className={css.codeBtn} disabled={!choice || grading} onClick={() => {
            const seq = ++attempt.current
            const submitted = choice
            setGrading(true)
            setGrade('')
            void onGrade(submitted)
              .then(text => { if (attempt.current === seq) setGrade(text) })
              .catch((error: Error) => { if (attempt.current === seq) setGrade(error.message) })
              .finally(() => { if (attempt.current === seq) setGrading(false) })
          }}>检查答案</button>
          <span role="status">{grade || '答错会加入次日复习。'}</span>
        </div>}
        {!onGrade && onFillDraft && (
          <div className={css.chatUiActions}>
            <button
              type="button"
              className={css.codeBtn}
              disabled={!choice}
              onClick={() => onFillDraft(`【作答 · ${title}】我选择：${selectedLabel || choice}`)}
            >
              填入回答
            </button>
          </div>
        )}
      </section>
    )
  }

  if (def.type === 'quiz.fill_blank') {
    const question = typeof props.question === 'string' ? props.question : ''
    const formFields = Array.isArray(props.fields)
      ? (props.fields as Array<{ id?: string; label?: string; placeholder?: string }>).filter(
          f => f && typeof f.id === 'string' && typeof f.label === 'string',
        )
      : []
    const allFilled = formFields.length > 0 && formFields.every(f => (fields[f.id || ''] || '').trim().length > 0)
    return (
      <section className={css.chatUiCard}>
        <div className={css.chatUiHeader}>
          <span className={css.chatUiTitle}>{title}</span>
          <span className={css.chatUiBadge}>填空</span>
        </div>
        {question && <p className={css.chatUiQuestion}>{question}</p>}
        {formFields.map(f => (
          <label key={f.id} className={css.chatUiField}>
            <span>{f.label}</span>
            <input
              type="text"
              placeholder={f.placeholder || ''}
              value={fields[f.id || ''] || ''}
              onChange={e => setFields(prev => ({ ...prev, [f.id || '']: e.target.value }))}
            />
          </label>
        ))}
        {onFillDraft && (
          <div className={css.chatUiActions}>
            <button
              type="button"
              className={css.codeBtn}
              disabled={!allFilled}
              onClick={() => {
                const summary = formFields.map(f => `${f.label}: ${(fields[f.id || ''] || '').trim()}`).join('；')
                onFillDraft(`【作答 · ${title}】${summary}`)
              }}
            >
              填入回答
            </button>
          </div>
        )}
        {onSubmit && (
          <div className={css.chatUiActions}>
            <button
              type="button"
              className={css.codeBtn}
              disabled={!allFilled || submitting}
              onClick={() => {
                if (submitting) return
                setSubmitting(true)
                setSubmitted(false)
                const answer: Record<string, string> = {}
                for (const f of formFields) answer[f.id || ''] = (fields[f.id || ''] || '').trim()
                void onSubmit({ component: def.id, fields: answer })
                  .then(ok => setSubmitted(Boolean(ok)))
                  .finally(() => setSubmitting(false))
              }}
            >
              {submitting ? '提交中…' : submitted ? '已提交' : '提交答案'}
            </button>
            {submitted && <span role="status">已收到你的作答，继续推演中。</span>}
          </div>
        )}
      </section>
    )
  }

  if (def.type === 'table.data') {
    const columns = Array.isArray(props.columns)
      ? (props.columns as Array<{ id?: string; label?: string }>).filter(c => c && typeof c.label === 'string')
      : []
    const rows = Array.isArray(props.rows) ? (props.rows as Array<Array<string | number>>) : []
    return (
      <section className={css.chatUiCard}>
        <div className={css.chatUiHeader}>
          <span className={css.chatUiTitle}>{title}</span>
          <span className={css.chatUiBadge}>数据表</span>
        </div>
        <div className={css.tableWrap}>
          <table>
            <thead>
              <tr>
                {columns.map((c, idx) => (
                  <th key={c.id || idx}>{c.label}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, rIdx) => (
                <tr key={rIdx}>
                  {columns.map((_, cIdx) => (
                    <td key={cIdx}>{String(row[cIdx] ?? '')}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    )
  }

  return (
    <section className={css.chatUiCard}>
      <div className={css.chatUiHeader}>
        <span className={css.chatUiTitle}>{title}</span>
        {onCopy && <button type="button" className={css.codeBtn} onClick={async () => {
          const ok: unknown = await onCopy(rawSource)
          if (ok === false) return
          setCopied(true)
          setTimeout(() => setCopied(false), 1500)
        }}>{copied ? '已复制' : '复制数据'}</button>}
      </div>
      <InteractiveChart key={rawSource} type={def.type} title={title} props={props} source={rawSource} />
    </section>
  )
}

export function EmbeddedInteractive({ component, onFillDraft, grade, onSubmit }: {
  component: unknown; onFillDraft: (text: string) => void
  grade?: { componentID: string; submit: (choice: string) => Promise<string> } | undefined
  onSubmit?: ((payload: Record<string, unknown>) => Promise<boolean>) | undefined
}) {
  const raw = useMemo(() => JSON.stringify(component) || '', [component])
  const def = useMemo(() => parseChatUIDef(raw), [raw])
  return def ? <ChatUIBlockView def={def} rawSource={raw} onFillDraft={onFillDraft}
    onGrade={grade?.componentID === def.id ? grade.submit : undefined}
    {...(onSubmit ? { onSubmit } : {})} /> : <p>这张互动卡片暂时无法显示。</p>
}

function CodeBlockView({
  source,
  language,
  closed,
  onCopy,
  onFillDraft,
}: {
  source: string
  language: string
  closed: boolean
  onCopy?: ((text: string) => void) | undefined
  onFillDraft?: ((text: string) => void) | undefined
}) {
  const [copied, setCopied] = useState(false)
  const [collapsed, setCollapsed] = useState(false)
  const [treeMode, setTreeMode] = useState(false)

  const chatUiDef = useMemo(() => {
    if (!closed || language.toLowerCase() !== 'chat-ui') return null
    return parseChatUIDef(source)
  }, [source, language, closed])

  const parsedJson = useMemo(() => {
    if (!closed || language.toLowerCase() !== 'json' || encoder.encode(source).length > 32768) {
      return null
    }
    try {
      const value = JSON.parse(source) as unknown
      if (!value || typeof value !== 'object') return null
      let count = 0
      const check = (item: unknown, depth: number): boolean => {
        if (++count > 500 || depth > 8) return false
        return !item || typeof item !== 'object' || Object.values(item).every(child => check(child, depth + 1))
      }
      return check(value, 0) ? value : null
    } catch {
      return null
    }
  }, [source, language, closed])

  if (chatUiDef) {
    return <ChatUIBlockView def={chatUiDef} rawSource={source} onCopy={onCopy} onFillDraft={onFillDraft} />
  }

  const displaySource =
    source.length > 32768 ? `${source.slice(0, 32768)}\n…展示已截断，可复制完整源码` : source

  return (
    <section className={css.codeBlock}>
      <div className={css.codeToolbar}>
        <span>{`${language || '代码'}${closed ? '' : ' · 正在生成'}`}</span>
        <div className={css.codeActions}>
          {parsedJson !== null && (
            <button
              type="button"
              className={css.codeBtn}
              onClick={() => setTreeMode(prev => !prev)}
            >
              {treeMode ? '源码' : '树视图'}
            </button>
          )}
          <button
            type="button"
            className={css.codeBtn}
            onClick={() => {
              onCopy?.(source)
              setCopied(true)
              setTimeout(() => setCopied(false), 1500)
            }}
          >
            {copied ? '已复制' : '复制代码'}
          </button>
          <button
            type="button"
            className={css.codeBtn}
            onClick={() => setCollapsed(prev => !prev)}
          >
            {collapsed ? '展开' : '收起'}
          </button>
        </div>
      </div>
      {!collapsed && (
        treeMode && parsedJson !== null ? (
          <div className={css.jsonTree}>
            <JsonBranch data={parsedJson} label={Array.isArray(parsedJson) ? '数组' : '对象'} level={0} />
          </div>
        ) : (
          <pre className={css.codePre}>
            <code>{displaySource}</code>
          </pre>
        )
      )}
    </section>
  )
}

function renderInlineNodes(
  text: string,
  budget: MathBudget,
  onCopy: ((text: string) => void) | undefined,
  onOpenUrl: ((url: string) => void) | undefined,
  keyPrefix: string,
  depth = 0,
): ReactNode[] {
  if (depth > 8) return [text]
  const out: ReactNode[] = []
  let plain = ''
  let seq = 0
  const flush = () => {
    if (plain) {
      out.push(plain)
      plain = ''
    }
  }
  const consumeMath = (src: string, display: boolean) => {
    const bytes = encoder.encode(src).length
    const allowed = bytes <= 4096 && budget.count < 16 && budget.bytes + bytes <= 32768
    if (allowed) {
      budget.count += 1
      budget.bytes += bytes
    }
    flush()
    out.push(
      <MathNode
        key={`${keyPrefix}:m:${seq++}`}
        source={src}
        display={display}
        allowed={allowed}
        onCopy={onCopy}
      />,
    )
  }

  for (let i = 0; i < text.length; ) {
    if (text[i] === '`') {
      const markerMatch = /^`+/.exec(text.slice(i))
      if (markerMatch) {
        const marker = markerMatch[0]
        const end = text.indexOf(marker, i + marker.length)
        if (end >= 0 && text[end + marker.length] !== '`') {
          flush()
          out.push(
            <code key={`${keyPrefix}:c:${seq++}`}>
              {text.slice(i + marker.length, end).replace(/\n/g, ' ')}
            </code>,
          )
          i = end + marker.length
          continue
        }
      }
    }
    if (text.startsWith('\\(', i) || text.startsWith('\\[', i)) {
      const display = text[i + 1] === '['
      const closing = display ? '\\]' : '\\)'
      const end = findClosing(text, closing, i + 2)
      if (end >= 0) {
        consumeMath(text.slice(i + 2, end), display)
        i = end + 2
        continue
      }
      plain += text.slice(i)
      break
    }
    if (text.startsWith('$$', i) && !escaped(text, i)) {
      const end = findClosing(text, '$$', i + 2)
      if (end >= 0) {
        consumeMath(text.slice(i + 2, end), true)
        i = end + 2
        continue
      }
      plain += text.slice(i)
      break
    }
    if (text[i] === '$' && !escaped(text, i) && text[i + 1] !== '$') {
      const end = findClosing(text, '$', i + 1)
      const candidate = end >= 0 ? text.slice(i + 1, end) : ''
      if (
        candidate &&
        !/^\s|\s$/.test(candidate) &&
        !candidate.includes('\n') &&
        /[\\^_=]/.test(candidate) &&
        !/\d/.test(text[i - 1] || '') &&
        !/\d/.test(text[end + 1] || '')
      ) {
        consumeMath(candidate, false)
        i = end + 1
        continue
      }
    }
    if (text[i] === '\\' && /[!"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~]/.test(text[i + 1] || '')) {
      plain += text[i + 1]
      i += 2
      continue
    }
    if (text.startsWith('![', i)) {
      const end = text.indexOf(')', i + 2)
      if (end >= 0) {
        plain += text.slice(i, end + 1)
        i = end + 1
        continue
      }
    }
    if (text[i] === '[') {
      const endLabel = text.indexOf('](', i + 1)
      if (endLabel >= 0) {
        const end = text.indexOf(')', endLabel + 2)
        if (end >= 0) {
          try {
            const url = new URL(text.slice(endLabel + 2, end), typeof location !== 'undefined' ? location.href : 'https://localhost')
            if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password) {
              throw new Error('URL')
            }
            flush()
            out.push(
              <a
                key={`${keyPrefix}:a:${seq++}`}
                href={url.href}
                target="_blank"
                rel="noopener noreferrer"
                onClick={event => {
                  if (onOpenUrl && !event.ctrlKey && !event.metaKey && !event.shiftKey && event.button === 0) {
                    event.preventDefault()
                    onOpenUrl(url.href)
                  }
                }}
              >
                {renderInlineNodes(text.slice(i + 1, endLabel), budget, onCopy, onOpenUrl, `${keyPrefix}:a${seq}`, depth + 1)}
              </a>,
            )
            i = end + 1
            continue
          } catch {
            // Keep literal source if unsupported URL
          }
        }
      }
    }

    let matched = false
    for (const [marker, tag] of [
      ['**', 'strong'],
      ['__', 'strong'],
      ['~~', 'del'],
      ['*', 'em'],
      ['_', 'em'],
    ] as const) {
      if (!text.startsWith(marker, i) || (marker === '_' && /[\p{L}\p{N}]/u.test(text[i - 1] || ''))) {
        continue
      }
      const end = findClosing(text, marker, i + marker.length)
      if (end > i + marker.length) {
        flush()
        const children = renderInlineNodes(
          text.slice(i + marker.length, end),
          budget,
          onCopy,
          onOpenUrl,
          `${keyPrefix}:${tag}${seq}`,
          depth + 1,
        )
        const key = `${keyPrefix}:${tag}:${seq++}`
        if (tag === 'strong') out.push(<strong key={key}>{children}</strong>)
        else if (tag === 'del') out.push(<del key={key}>{children}</del>)
        else out.push(<em key={key}>{children}</em>)
        i = end + marker.length
        matched = true
        break
      }
    }
    if (matched) continue

    if (text[i] === '\n') {
      if (plain.endsWith('  ')) {
        plain = plain.slice(0, -2)
        flush()
        out.push(<br key={`${keyPrefix}:br:${seq++}`} />)
      } else {
        plain += '\n'
      }
      i += 1
      continue
    }
    plain += text[i++]
  }
  flush()
  return out
}

function renderBlocks(
  lines: string[],
  budget: MathBudget,
  onCopy: ((text: string) => void) | undefined,
  onOpenUrl: ((url: string) => void) | undefined,
  prefix: string,
  depth = 0,
  onFillDraft?: ((text: string) => void) | undefined,
): ReactNode[] {
  if (depth > 8) {
    return [<pre key={`${prefix}:pre`} className={css.codePre}>{lines.join('\n')}</pre>]
  }
  const nodes: ReactNode[] = []
  let i = 0
  const isSpecial = (n: number) => {
    const ln = lines[n]
    if (ln === undefined || !ln.trim()) return true
    return (
      Boolean(fenceStart(ln)) ||
      /^ {0,3}(?:#{1,6}\s|>)/.test(ln) ||
      Boolean(listStart(ln)) ||
      isRule(ln) ||
      /^(?: {0,3})(?:\\\[|\$\$)/.test(ln)
    )
  }

  while (i < lines.length) {
    const line = lines[i] ?? ''
    if (!line.trim()) {
      i++
      continue
    }
    const fence = fenceStart(line)
    if (fence && !(fence[2]?.[0] === '`' && fence[3]?.includes('`'))) {
      const marker = fence[2]![0]!
      const length = fence[2]!.length
      const closing = new RegExp(`^ {0,3}${marker}{${length},}\\s*$`)
      let end = i + 1
      while (end < lines.length && !closing.test(lines[end] ?? '')) end++
      nodes.push(
        <CodeBlockView
          key={`${prefix}:code:${i}`}
          source={lines.slice(i + 1, end).join('\n')}
          language={(fence[3] || '').trim().slice(0, 32)}
          closed={end < lines.length}
          onCopy={onCopy}
          onFillDraft={onFillDraft}
        />,
      )
      i = Math.min(end + 1, lines.length)
      continue
    }

    const mathStart = /^ {0,3}(\\\[|\$\$)(.*)$/.exec(line)
    if (mathStart) {
      const close = mathStart[1] === '\\[' ? '\\]' : '$$'
      let source = mathStart[2] || ''
      let end = i
      let pos = findClosing(source, close, 0)
      while (pos < 0 && end + 1 < lines.length) {
        source += `\n${lines[++end]}`
        pos = findClosing(source, close, 0)
      }
      if (pos >= 0) {
        const mathSrc = source.slice(0, pos)
        const bytes = encoder.encode(mathSrc).length
        const allowed = bytes <= 4096 && budget.count < 16 && budget.bytes + bytes <= 32768
        if (allowed) {
          budget.count += 1
          budget.bytes += bytes
        }
        nodes.push(
          <MathNode
            key={`${prefix}:mb:${i}`}
            source={mathSrc}
            display
            allowed={allowed}
            onCopy={onCopy}
          />,
        )
        const rest = source.slice(pos + close.length)
        if (rest.trim()) {
          nodes.push(
            <p key={`${prefix}:mr:${i}`}>
              {renderInlineNodes(rest, budget, onCopy, onOpenUrl, `${prefix}:mr:${i}`)}
            </p>,
          )
        }
      } else {
        nodes.push(
          <pre key={`${prefix}:mu:${i}`} className={css.codePre}>
            {lines.slice(i, end + 1).join('\n')}
          </pre>,
        )
      }
      i = end + 1
      continue
    }

    const heading = /^ {0,3}(#{1,6})\s+(.+?)(?:\s+#+\s*)?$/.exec(line)
    if (heading) {
      const level = heading[1]!.length
      const content = renderInlineNodes(heading[2] || '', budget, onCopy, onOpenUrl, `${prefix}:h:${i}`)
      const key = `${prefix}:h:${i}`
      if (level === 1) nodes.push(<h1 key={key}>{content}</h1>)
      else if (level === 2) nodes.push(<h2 key={key}>{content}</h2>)
      else if (level === 3) nodes.push(<h3 key={key}>{content}</h3>)
      else if (level === 4) nodes.push(<h4 key={key}>{content}</h4>)
      else if (level === 5) nodes.push(<h5 key={key}>{content}</h5>)
      else nodes.push(<h6 key={key}>{content}</h6>)
      i++
      continue
    }

    if (i + 1 < lines.length && /^ {0,3}(?:={3,}|-{3,})\s*$/.test(lines[i + 1] ?? '') && !listStart(line)) {
      const isH1 = (lines[i + 1] ?? '').trim()[0] === '='
      const content = renderInlineNodes(line, budget, onCopy, onOpenUrl, `${prefix}:sh:${i}`)
      nodes.push(isH1 ? <h1 key={`${prefix}:sh:${i}`}>{content}</h1> : <h2 key={`${prefix}:sh:${i}`}>{content}</h2>)
      i += 2
      continue
    }

    if (isRule(line)) {
      nodes.push(<hr key={`${prefix}:hr:${i}`} />)
      i++
      continue
    }

    if (/^ {0,3}>/.test(line)) {
      const quoted: string[] = []
      const start = i
      while (i < lines.length && /^ {0,3}>/.test(lines[i] ?? '')) {
        quoted.push((lines[i++] ?? '').replace(/^ {0,3}> ?/, ''))
      }
      nodes.push(
        <blockquote key={`${prefix}:q:${start}`}>
          {renderBlocks(quoted, budget, onCopy, onOpenUrl, `${prefix}:q:${start}`, depth + 1)}
        </blockquote>,
      )
      continue
    }

    const list = listStart(line)
    if (list) {
      const ordered = /^\d/.test(list[2]!)
      const indent = list[1]!.length
      const startNum = ordered ? parseInt(list[2]!, 10) : 1
      const items: ReactNode[] = []
      const listStartIndex = i
      while (i < lines.length) {
        const item = listStart(lines[i] ?? '')
        if (!item || item[1]!.length !== indent || /^\d/.test(item[2]!) !== ordered) break
        const content = [item[3]!]
        const contentIndent = indent + item[2]!.length + 1
        const itemIndex = i
        i++
        while (i < lines.length) {
          const cur = lines[i] ?? ''
          const next = listStart(cur)
          if (next && next[1]!.length <= indent) break
          if (!cur.trim()) {
            const lookahead = lines[i + 1] ?? ''
            if (i + 1 < lines.length && /\S/.test(lookahead) && lookahead.search(/\S/) > indent) {
              content.push('')
              i++
              continue
            }
            break
          }
          const spaces = cur.search(/\S/)
          if (spaces <= indent) break
          content.push(cur.slice(Math.min(contentIndent, spaces)))
          i++
        }
        const task = /^\[([ xX])\]\s+(.*)$/.exec(content[0] || '')
        if (task) {
          content[0] = task[2] || ''
        }
        items.push(
          <li key={`${prefix}:li:${itemIndex}`} className={task ? css.taskItem : undefined}>
            {task && <input type="checkbox" disabled checked={task[1]!.toLowerCase() === 'x'} aria-label="原文任务状态，只读" />}
            <div>{renderBlocks(content, budget, onCopy, onOpenUrl, `${prefix}:li:${itemIndex}`, depth + 1)}</div>
          </li>,
        )
      }
      nodes.push(
        ordered ? (
          <ol key={`${prefix}:ol:${listStartIndex}`} start={startNum !== 1 ? startNum : undefined}>
            {items}
          </ol>
        ) : (
          <ul key={`${prefix}:ul:${listStartIndex}`}>{items}</ul>
        ),
      )
      continue
    }

    if (i + 1 < lines.length && line.includes('|')) {
      const header = tableCells(line)
      const separators = tableCells(lines[i + 1] ?? '')
      if (header.length <= 12 && header.length === separators.length && separators.every(cell => /^:?-{3,}:?$/.test(cell))) {
        const tableIndex = i
        const aligns = separators.map(sep => (sep.endsWith(':') ? (sep.startsWith(':') ? 'center' : 'right') : 'left'))
        i += 2
        const bodyRows: string[][] = []
        while (i < lines.length && (lines[i] ?? '').includes('|') && (lines[i] ?? '').trim() && bodyRows.length < 100) {
          bodyRows.push(tableCells(lines[i++] ?? ''))
        }
        nodes.push(
          <div key={`${prefix}:tbl:${tableIndex}`} className={css.tableWrap} tabIndex={0} role="region" aria-label="表格，可横向滚动">
            <table>
              <thead>
                <tr>
                  {header.map((cell, col) => (
                    <th key={col} scope="col" style={{ textAlign: aligns[col] as 'left' | 'center' | 'right' }}>
                      {renderInlineNodes(cell, budget, onCopy, onOpenUrl, `${prefix}:th:${tableIndex}:${col}`)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {bodyRows.map((cells, rIdx) => (
                  <tr key={rIdx}>
                    {header.map((_, col) => (
                      <td key={col} style={{ textAlign: aligns[col] as 'left' | 'center' | 'right' }}>
                        {renderInlineNodes(cells[col] || '', budget, onCopy, onOpenUrl, `${prefix}:td:${tableIndex}:${rIdx}:${col}`)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>,
        )
        continue
      }
    }

    if (/^ {4}/.test(line)) {
      const start = i
      const src: string[] = []
      while (i < lines.length && (/^ {4}/.test(lines[i] ?? '') || !(lines[i] ?? '').trim())) {
        src.push((lines[i++] ?? '').slice(4))
      }
      nodes.push(<CodeBlockView key={`${prefix}:ic:${start}`} source={src.join('\n')} language="" closed onCopy={onCopy} />)
      continue
    }

    const start = i
    const paragraph: string[] = [lines[i++] ?? '']
    while (i < lines.length && !isSpecial(i)) {
      if (
        i + 1 < lines.length &&
        (lines[i] ?? '').includes('|') &&
        tableCells(lines[i + 1] ?? '').every(cell => /^:?-{3,}:?$/.test(cell))
      ) {
        break
      }
      paragraph.push(lines[i++] ?? '')
    }
    nodes.push(
      <p key={`${prefix}:p:${start}`}>
        {renderInlineNodes(paragraph.join('\n'), budget, onCopy, onOpenUrl, `${prefix}:p:${start}`)}
      </p>,
    )
  }

  return nodes
}

export interface MarkdownViewProps {
  content: string
  onCopy?: (text: string) => void
  onOpenUrl?: (url: string) => void
  onFillDraft?: (text: string) => void
}

/**
 * Streaming-friendly Markdown + code block copy + local KaTeX MathML renderer.
 */
export const MarkdownView = memo(function MarkdownView({ content, onCopy, onOpenUrl, onFillDraft }: MarkdownViewProps) {
  const rendered = useMemo(() => {
    const normalized = String(content ?? '').replace(/\r\n?/g, '\n')
    const lines = normalized.split('\n')
    const budget: MathBudget = { count: 0, bytes: 0 }
    return renderBlocks(lines, budget, onCopy, onOpenUrl, 'md', 0, onFillDraft)
  }, [content, onCopy, onOpenUrl, onFillDraft])

  return <div className={css.markdown}>{rendered}</div>
})
